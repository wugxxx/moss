package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	profileDatabaseName     = "workspace.sqlite3"
	profileAttachmentsName  = "attachments"
	profileManifestName     = ".moss-profile.json"
	profileJournalName      = ".moss-profile.publish.json"
	profileLockName         = ".moss-profile.lock"
	profileBackupsName      = "profile-backups"
	profileStagePrefix      = ".moss-profile-stage-"
	profilePublishBackup    = ".moss-profile-backup-"
	profileManifestVersion  = 1
	profileOwnerMyGo        = "mygo"
	profileOwnerElectron    = "electron"
	profileFingerprintLabel = "moss-profile-fingerprint-v1"

	// ProfileLivenessLimitation documents the portable boundary of the offline check.
	ProfileLivenessLimitation = "Live Electron detection relies on the Electron/Chromium SingletonLock and OS process liveness; if no lock is present, the operator must still confirm that Electron is closed before upgrade or rollback."
)

var (
	// ErrProfileInUse means another MyGo process owns the profile lock.
	ErrProfileInUse = errors.New("Moss profile is already in use")
	// ErrProfileChanged means data changed in a directory that is no longer the active writer.
	ErrProfileChanged = errors.New("Moss profile data changed outside the active owner")
	// ErrElectronRunning means best-effort host checks found a live Electron process.
	ErrElectronRunning = errors.New("Electron appears to be running")
)

// ProfileOptions identifies the Electron and MyGo user-data directories.
// ElectronUserData is optional, but migrations and rollbacks require it.
type ProfileOptions struct {
	ElectronUserData string
	MyGoUserData     string
}

// ProfileLease owns the MyGo profile lock and reports the active data paths.
type ProfileLease struct {
	databasePath    string
	attachmentsPath string
	mygoRoot        string
	electronRoot    string
	manifest        profileManifest
	lock            *profileLock
	electronGuard   *sql.DB
	operatorNotes   []string

	closeMu sync.Mutex
	closed  bool
}

// ProfileRollbackResult describes the data returned to the Electron owner.
type ProfileRollbackResult struct {
	DatabasePath    string
	AttachmentsPath string
	BackupPath      string
	AlreadyCurrent  bool
	OperatorNotes   []string
}

// DatabasePath returns the SQLite database leased for this session.
func (p *ProfileLease) DatabasePath() string {
	if p == nil {
		return ""
	}
	return p.databasePath
}

// AttachmentsPath returns the attachment root leased for this session.
func (p *ProfileLease) AttachmentsPath() string {
	if p == nil {
		return ""
	}
	return p.attachmentsPath
}

// OperatorNotes reports environment limitations that could not be checked.
func (p *ProfileLease) OperatorNotes() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.operatorNotes...)
}

// Close records the latest local fingerprint and releases the process lock.
// It is safe to call more than once.
func (p *ProfileLease) Close() error {
	if p == nil {
		return nil
	}
	p.closeMu.Lock()
	defer p.closeMu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true

	var closeErr error
	if p.mygoRoot != "" {
		fingerprint, err := fingerprintProfile(p.mygoRoot)
		if err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("fingerprint MyGo profile: %w", err))
		} else {
			p.manifest.Version = profileManifestVersion
			p.manifest.Owner = profileOwnerMyGo
			p.manifest.MyGoRoot = p.mygoRoot
			p.manifest.ElectronRoot = p.electronRoot
			p.manifest.TargetFingerprint = fingerprint
			p.manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			if err := writeProfileManifest(p.mygoRoot, p.manifest); err != nil {
				closeErr = errors.Join(closeErr, fmt.Errorf("save MyGo profile manifest: %w", err))
			}
		}
	}
	if p.lock != nil {
		if p.electronGuard != nil {
			_, err := p.electronGuard.Exec("ROLLBACK")
			closeErr = errors.Join(closeErr, err, p.electronGuard.Close())
		}
		if err := p.lock.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("release MyGo profile lock: %w", err))
		}
	}
	return closeErr
}

// OpenMyGoProfile acquires the MyGo profile lock and prepares the local
// database and attachment paths. A first launch imports Electron data into a
// verified staging copy before publishing it atomically.
func OpenMyGoProfile(ctx context.Context, options ProfileOptions) (*ProfileLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mygoRoot, optionElectronRoot, err := normalizeProfileOptions(options)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(mygoRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create MyGo user data directory: %w", err)
	}

	lock, err := acquireProfileLock(filepath.Join(mygoRoot, profileLockName))
	if err != nil {
		return nil, err
	}
	keepLock := false
	defer func() {
		if !keepLock {
			_ = lock.Close()
		}
	}()

	if err := recoverProfilePublish(ctx, mygoRoot); err != nil {
		return nil, err
	}
	cleanupStaleProfileStages(mygoRoot)

	manifest, found, err := readProfileManifest(mygoRoot)
	if err != nil {
		return nil, err
	}
	if !found {
		manifest = newProfileManifest(mygoRoot)
	}
	electronRoot, err := resolveElectronRoot(optionElectronRoot, manifest)
	if err != nil {
		return nil, err
	}
	manifest.MyGoRoot = mygoRoot
	manifest.ElectronRoot = electronRoot
	livenessChecked, err := ensureElectronOffline(electronRoot)
	if err != nil {
		return nil, err
	}
	var operatorNotes []string
	if electronRoot != "" && !livenessChecked {
		operatorNotes = append(operatorNotes, ProfileLivenessLimitation)
	}

	sourceHasData := false
	if electronRoot != "" {
		sourceHasData, err = profileHasData(electronRoot)
		if err != nil {
			return nil, fmt.Errorf("inspect Electron user data: %w", err)
		}
	}
	var electronGuard *sql.DB
	if sourceHasData {
		electronGuard, err = holdElectronDatabase(ctx, profileDatabasePath(electronRoot))
		if err != nil {
			return nil, err
		}
		defer func() {
			if !keepLock {
				_ = electronGuard.Close()
			}
		}()
	}
	targetDatabase := filepath.Join(mygoRoot, profileDatabaseName)
	targetExists, err := regularFileExists(targetDatabase)
	if err != nil {
		return nil, fmt.Errorf("inspect MyGo database: %w", err)
	}

	sourceFingerprint := ""
	if sourceHasData {
		sourceFingerprint, err = fingerprintProfile(electronRoot)
		if err != nil {
			return nil, fmt.Errorf("fingerprint Electron profile: %w", err)
		}
	}
	if targetExists && sourceHasData && manifest.SourceFingerprint == "" {
		return nil, fmt.Errorf("%w: both MyGo and Electron profiles contain data but no migration baseline exists; move one profile aside before opening MyGo", ErrProfileChanged)
	}

	if targetExists {
		if manifest.SourceFingerprint != "" && sourceHasData && sourceFingerprint != manifest.SourceFingerprint {
			if manifest.Owner == profileOwnerElectron {
				if err := upgradeMyGoProfile(ctx, electronRoot, mygoRoot, &manifest); err != nil {
					return nil, err
				}
			} else {
				return nil, fmt.Errorf("%w: Electron data changed after the MyGo migration; roll back or remove the Electron changes", ErrProfileChanged)
			}
		} else if manifest.SourceFingerprint == "" && manifest.Owner == profileOwnerElectron {
			manifest.SourceFingerprint = sourceFingerprint
		}
		if err := validateProfileDatabase(ctx, targetDatabase); err != nil {
			return nil, fmt.Errorf("validate MyGo database: %w", err)
		}
	} else if sourceHasData {
		if err := upgradeMyGoProfile(ctx, electronRoot, mygoRoot, &manifest); err != nil {
			return nil, err
		}
	}

	manifest.Version = profileManifestVersion
	manifest.Owner = profileOwnerMyGo
	manifest.MyGoRoot = mygoRoot
	manifest.ElectronRoot = electronRoot
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := writeProfileManifest(mygoRoot, manifest); err != nil {
		return nil, fmt.Errorf("save MyGo profile manifest: %w", err)
	}

	keepLock = true
	return &ProfileLease{
		databasePath:    targetDatabase,
		attachmentsPath: filepath.Join(mygoRoot, profileAttachmentsName),
		mygoRoot:        mygoRoot,
		electronRoot:    electronRoot,
		manifest:        manifest,
		lock:            lock,
		electronGuard:   electronGuard,
		operatorNotes:   operatorNotes,
	}, nil
}

func holdElectronDatabase(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("lock Electron workspace for MyGo session: %w", err)
	}
	return db, nil
}

// RollbackMyGoProfile closes the MyGo ownership window and publishes the
// current MyGo database and attachments back to Electron. Newer Electron data
// is never overwritten.
func RollbackMyGoProfile(ctx context.Context, options ProfileOptions) (ProfileRollbackResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ProfileRollbackResult{}, err
	}
	mygoRoot, optionElectronRoot, err := normalizeProfileOptions(options)
	if err != nil {
		return ProfileRollbackResult{}, err
	}
	if err := os.MkdirAll(mygoRoot, 0o700); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("create MyGo user data directory: %w", err)
	}

	lock, err := acquireProfileLock(filepath.Join(mygoRoot, profileLockName))
	if err != nil {
		return ProfileRollbackResult{}, err
	}
	defer lock.Close()

	if err := recoverProfilePublish(ctx, mygoRoot); err != nil {
		return ProfileRollbackResult{}, err
	}
	manifest, found, err := readProfileManifest(mygoRoot)
	if err != nil {
		return ProfileRollbackResult{}, err
	}
	if !found {
		manifest = newProfileManifest(mygoRoot)
	}
	electronRoot, err := resolveElectronRoot(optionElectronRoot, manifest)
	if err != nil {
		return ProfileRollbackResult{}, err
	}
	if electronRoot == "" {
		return ProfileRollbackResult{}, errors.New("Electron user data path is required for rollback")
	}
	livenessChecked, err := ensureElectronOffline(electronRoot)
	if err != nil {
		return ProfileRollbackResult{}, err
	}
	var operatorNotes []string
	if !livenessChecked {
		operatorNotes = append(operatorNotes, ProfileLivenessLimitation)
	}
	cleanupStaleProfileStages(electronRoot)

	targetDatabase := filepath.Join(mygoRoot, profileDatabaseName)
	targetExists, err := regularFileExists(targetDatabase)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("inspect MyGo database: %w", err)
	}
	if !targetExists {
		return ProfileRollbackResult{}, errors.New("MyGo profile has no database to roll back")
	}
	if err := validateProfileDatabase(ctx, targetDatabase); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("validate MyGo database: %w", err)
	}

	sourceHasData, err := profileHasData(electronRoot)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("inspect Electron user data: %w", err)
	}
	currentSourceFingerprint := ""
	if sourceHasData {
		currentSourceFingerprint, err = fingerprintProfile(electronRoot)
		if err != nil {
			return ProfileRollbackResult{}, fmt.Errorf("fingerprint Electron profile: %w", err)
		}
	}
	if sourceHasData && manifest.SourceFingerprint == "" {
		return ProfileRollbackResult{}, fmt.Errorf("%w: Electron profile has no migration baseline", ErrProfileChanged)
	}
	if sourceHasData && currentSourceFingerprint != "" && currentSourceFingerprint != manifest.SourceFingerprint {
		return ProfileRollbackResult{}, fmt.Errorf("%w: Electron data changed after the MyGo migration", ErrProfileChanged)
	}
	result := ProfileRollbackResult{
		DatabasePath:    filepath.Join(electronRoot, profileDatabaseName),
		AttachmentsPath: filepath.Join(electronRoot, profileAttachmentsName),
		OperatorNotes:   operatorNotes,
	}
	if manifest.Owner == profileOwnerElectron && sourceHasData && currentSourceFingerprint == manifest.SourceFingerprint {
		result.AlreadyCurrent = true
		return result, nil
	}

	targetBefore, err := fingerprintProfile(mygoRoot)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("fingerprint MyGo profile: %w", err)
	}
	backupDir := newProfileBackupDir(mygoRoot, "mygo-before-rollback")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("create rollback backup directory: %w", err)
	}
	backupDatabase := filepath.Join(backupDir, profileDatabaseName)
	if err := vacuumProfileDatabase(ctx, targetDatabase, backupDatabase); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("back up MyGo database: %w", err)
	}
	if err := validateProfileDatabase(ctx, backupDatabase); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("validate MyGo database backup: %w", err)
	}

	if err := os.MkdirAll(electronRoot, 0o700); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("create Electron user data directory: %w", err)
	}
	stageDir, err := os.MkdirTemp(electronRoot, profileStagePrefix)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("create rollback staging directory: %w", err)
	}
	defer os.RemoveAll(stageDir)
	stageDatabase := filepath.Join(stageDir, profileDatabaseName)
	stageAttachments := filepath.Join(stageDir, profileAttachmentsName)
	if err := vacuumProfileDatabase(ctx, targetDatabase, stageDatabase); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("stage MyGo database: %w", err)
	}
	if err := validateProfileDatabase(ctx, stageDatabase); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("validate staged MyGo database: %w", err)
	}
	copied, err := copyProfileAttachments(filepath.Join(mygoRoot, profileAttachmentsName), stageAttachments)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("stage MyGo attachments: %w", err)
	}
	if err := validateAttachmentReferences(ctx, stageDatabase, copied); err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("validate staged MyGo attachments: %w", err)
	}
	targetAfter, err := fingerprintProfile(mygoRoot)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("fingerprint MyGo profile: %w", err)
	}
	if targetAfter != targetBefore {
		return ProfileRollbackResult{}, fmt.Errorf("%w: MyGo data changed during rollback", ErrProfileChanged)
	}

	desired := manifest
	desired.Version = profileManifestVersion
	desired.Owner = profileOwnerElectron
	desired.MyGoRoot = mygoRoot
	desired.ElectronRoot = electronRoot
	desired.SourceFingerprint, err = fingerprintProfile(stageDir)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("fingerprint staged Electron profile: %w", err)
	}
	desired.TargetFingerprint = targetAfter
	desired.LastBackup = backupDir
	desired.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := ensureElectronOffline(electronRoot); err != nil {
		return ProfileRollbackResult{}, err
	}
	stillHasData, err := profileHasData(electronRoot)
	if err != nil {
		return ProfileRollbackResult{}, fmt.Errorf("recheck Electron profile before publishing: %w", err)
	}
	if stillHasData != sourceHasData {
		return ProfileRollbackResult{}, fmt.Errorf("%w: Electron data changed during rollback", ErrProfileChanged)
	}
	if stillHasData {
		latestFingerprint, err := fingerprintProfile(electronRoot)
		if err != nil {
			return ProfileRollbackResult{}, fmt.Errorf("recheck Electron data fingerprint: %w", err)
		}
		if latestFingerprint != currentSourceFingerprint {
			return ProfileRollbackResult{}, fmt.Errorf("%w: Electron data changed during rollback", ErrProfileChanged)
		}
	}
	if err := publishProfileData(ctx, mygoRoot, electronRoot, stageDir, desired); err != nil {
		return ProfileRollbackResult{}, err
	}

	result.BackupPath = backupDir
	result.AlreadyCurrent = false
	return result, nil
}

func normalizeProfileOptions(options ProfileOptions) (string, string, error) {
	mygoRoot := strings.TrimSpace(options.MyGoUserData)
	if mygoRoot == "" {
		return "", "", errors.New("MyGo user data path is required")
	}
	if !filepath.IsAbs(mygoRoot) {
		return "", "", errors.New("MyGo user data path must be absolute")
	}
	mygoRoot = filepath.Clean(mygoRoot)

	electronRoot := strings.TrimSpace(options.ElectronUserData)
	if electronRoot != "" {
		if !filepath.IsAbs(electronRoot) {
			return "", "", errors.New("Electron user data path must be absolute")
		}
		electronRoot = filepath.Clean(electronRoot)
		if sameProfilePath(mygoRoot, electronRoot) {
			electronRoot = ""
		}
	}
	return mygoRoot, electronRoot, nil
}

func resolveElectronRoot(optionValue string, manifest profileManifest) (string, error) {
	if optionValue == "" {
		if manifest.ElectronRoot == "" {
			return "", nil
		}
		if !filepath.IsAbs(manifest.ElectronRoot) {
			return "", errors.New("saved Electron user data path is not absolute")
		}
		return filepath.Clean(manifest.ElectronRoot), nil
	}
	optionValue = filepath.Clean(optionValue)
	if manifest.ElectronRoot != "" && !sameProfilePath(optionValue, manifest.ElectronRoot) {
		return "", fmt.Errorf("%w: Electron user data path no longer matches the migrated profile", ErrProfileChanged)
	}
	return optionValue, nil
}

func sameProfilePath(first, second string) bool {
	first = filepath.Clean(first)
	second = filepath.Clean(second)
	if os.PathSeparator == '\\' {
		return strings.EqualFold(first, second)
	}
	return first == second
}

func newProfileManifest(mygoRoot string) profileManifest {
	return profileManifest{
		Version:   profileManifestVersion,
		Owner:     profileOwnerMyGo,
		MyGoRoot:  mygoRoot,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func profileDatabasePath(root string) string {
	return filepath.Join(root, profileDatabaseName)
}

func profileAttachmentsPath(root string) string {
	return filepath.Join(root, profileAttachmentsName)
}
