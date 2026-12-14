package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type profileManifest struct {
	Version           int    `json:"version"`
	Owner             string `json:"owner"`
	MyGoRoot          string `json:"mygoRoot,omitempty"`
	ElectronRoot      string `json:"electronRoot,omitempty"`
	SourceFingerprint string `json:"sourceFingerprint,omitempty"`
	TargetFingerprint string `json:"targetFingerprint,omitempty"`
	LastBackup        string `json:"lastBackup,omitempty"`
	UpdatedAt         string `json:"updatedAt"`
}

type profilePublishJournal struct {
	Version                int             `json:"version"`
	MyGoRoot               string          `json:"mygoRoot"`
	Destination            string          `json:"destination"`
	Stage                  string          `json:"stage"`
	Backup                 string          `json:"backup,omitempty"`
	DestinationFingerprint string          `json:"destinationFingerprint,omitempty"`
	StageFingerprint       string          `json:"stageFingerprint,omitempty"`
	Manifest               profileManifest `json:"manifest"`
}

type copiedAttachment struct {
	Size   int64
	SHA256 string
}

func upgradeMyGoProfile(ctx context.Context, electronRoot, mygoRoot string, manifest *profileManifest) error {
	if electronRoot == "" {
		return errors.New("Electron user data path is required for migration")
	}
	sourceDatabase := profileDatabasePath(electronRoot)
	sourceExists, err := regularFileExists(sourceDatabase)
	if err != nil {
		return fmt.Errorf("inspect Electron database: %w", err)
	}
	if !sourceExists {
		return errors.New("Electron database is unavailable")
	}
	if err := validateProfileDatabase(ctx, sourceDatabase); err != nil {
		return fmt.Errorf("validate Electron database: %w", err)
	}

	sourceBefore, err := fingerprintProfile(electronRoot)
	if err != nil {
		return fmt.Errorf("fingerprint Electron profile: %w", err)
	}
	backupDir := newProfileBackupDir(mygoRoot, "electron-before-upgrade")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("create migration backup directory: %w", err)
	}
	backupDatabase := filepath.Join(backupDir, profileDatabaseName)
	if err := vacuumProfileDatabase(ctx, sourceDatabase, backupDatabase); err != nil {
		return fmt.Errorf("back up Electron database: %w", err)
	}
	if err := validateProfileDatabase(ctx, backupDatabase); err != nil {
		return fmt.Errorf("validate Electron database backup: %w", err)
	}

	stageDir, err := os.MkdirTemp(mygoRoot, profileStagePrefix)
	if err != nil {
		return fmt.Errorf("create migration staging directory: %w", err)
	}
	defer os.RemoveAll(stageDir)
	stageDatabase := filepath.Join(stageDir, profileDatabaseName)
	stageAttachments := filepath.Join(stageDir, profileAttachmentsName)
	if err := vacuumProfileDatabase(ctx, sourceDatabase, stageDatabase); err != nil {
		return fmt.Errorf("stage Electron database: %w", err)
	}
	if err := validateProfileDatabase(ctx, stageDatabase); err != nil {
		return fmt.Errorf("validate staged Electron database: %w", err)
	}
	copied, err := copyProfileAttachments(profileAttachmentsPath(electronRoot), stageAttachments)
	if err != nil {
		return fmt.Errorf("stage Electron attachments: %w", err)
	}
	if err := validateAttachmentReferences(ctx, stageDatabase, copied); err != nil {
		return fmt.Errorf("validate staged Electron attachments: %w", err)
	}

	sourceAfter, err := fingerprintProfile(electronRoot)
	if err != nil {
		return fmt.Errorf("fingerprint Electron profile after staging: %w", err)
	}
	if sourceBefore != sourceAfter {
		return fmt.Errorf("%w: Electron data changed during migration; quit Electron and retry", ErrProfileChanged)
	}
	backupHash, err := fileSHA256(backupDatabase)
	if err != nil {
		return fmt.Errorf("fingerprint Electron database backup: %w", err)
	}
	stageHash, err := fileSHA256(stageDatabase)
	if err != nil {
		return fmt.Errorf("fingerprint staged Electron database: %w", err)
	}
	if backupHash != stageHash {
		return fmt.Errorf("%w: SQLite backup changed while Electron data was being copied", ErrProfileChanged)
	}

	desired := *manifest
	desired.Version = profileManifestVersion
	desired.Owner = profileOwnerMyGo
	desired.MyGoRoot = mygoRoot
	desired.ElectronRoot = electronRoot
	desired.SourceFingerprint = sourceAfter
	desired.TargetFingerprint = ""
	desired.LastBackup = backupDir
	desired.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := publishProfileData(ctx, mygoRoot, mygoRoot, stageDir, desired); err != nil {
		return err
	}
	*manifest = desired
	return nil
}

func publishProfileData(ctx context.Context, mygoRoot, destinationRoot, stageDir string, desired profileManifest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stageDatabase := filepath.Join(stageDir, profileDatabaseName)
	stageAttachments := filepath.Join(stageDir, profileAttachmentsName)
	if exists, err := regularFileExists(stageDatabase); err != nil {
		return err
	} else if !exists {
		return errors.New("staged profile database is missing")
	}
	if info, err := os.Lstat(stageAttachments); err != nil || !info.IsDir() {
		return errors.Join(errors.New("staged profile attachments are missing"), err)
	}

	journalPath := filepath.Join(mygoRoot, profileJournalName)
	if _, err := os.Lstat(journalPath); err == nil {
		return errors.New("a previous profile publication is still pending")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	backup := ""
	hasDestination, err := profileHasDestination(destinationRoot)
	if err != nil {
		return err
	}
	if hasDestination {
		backup = filepath.Join(destinationRoot, profilePublishBackup+profileID())
	}
	destinationFingerprint := ""
	if hasDestination {
		destinationFingerprint, err = fingerprintProfileSnapshot(destinationRoot)
		if err != nil {
			return fmt.Errorf("fingerprint profile publication destination: %w", err)
		}
	}
	stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
	if err != nil {
		return fmt.Errorf("fingerprint profile publication stage: %w", err)
	}
	journal := profilePublishJournal{
		Version:                profileManifestVersion,
		MyGoRoot:               mygoRoot,
		Destination:            destinationRoot,
		Stage:                  stageDir,
		Backup:                 backup,
		DestinationFingerprint: destinationFingerprint,
		StageFingerprint:       stageFingerprint,
		Manifest:               desired,
	}
	if err := writeJSONAtomic(journalPath, journal); err != nil {
		return fmt.Errorf("write profile publication journal: %w", err)
	}
	if err := applyProfilePublish(ctx, journal); err != nil {
		if recoverErr := recoverProfilePublish(ctx, mygoRoot); recoverErr != nil {
			return errors.Join(err, fmt.Errorf("recover failed profile publication: %w", recoverErr))
		}
		return err
	}
	return nil
}

func applyProfilePublish(ctx context.Context, journal profilePublishJournal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(journal.MyGoRoot) || !filepath.IsAbs(journal.Destination) || !filepath.IsAbs(journal.Stage) {
		return errors.New("profile publication paths must be absolute")
	}
	if journal.Backup != "" && !filepath.IsAbs(journal.Backup) {
		return errors.New("profile publication backup path must be absolute")
	}
	stageComplete, err := profileSnapshotComplete(journal.Stage)
	if err != nil {
		return fmt.Errorf("inspect profile staging snapshot: %w", err)
	}
	if !stageComplete {
		return errors.New("staged profile snapshot is incomplete")
	}
	if journal.StageFingerprint != "" {
		fingerprint, fingerprintErr := fingerprintProfileSnapshot(journal.Stage)
		if fingerprintErr != nil {
			return fmt.Errorf("fingerprint staged profile snapshot: %w", fingerprintErr)
		}
		if fingerprint != journal.StageFingerprint {
			return errors.New("staged profile snapshot changed before publication")
		}
	}

	if journal.Backup != "" {
		if journal.DestinationFingerprint != "" {
			fingerprint, fingerprintErr := fingerprintProfileSnapshot(journal.Destination)
			if fingerprintErr != nil {
				return fmt.Errorf("fingerprint profile publication destination: %w", fingerprintErr)
			}
			if fingerprint != journal.DestinationFingerprint {
				return errors.New("profile publication destination changed after planning")
			}
		}
		if err := backupProfileDestination(journal.Destination, journal.Backup, journal.DestinationFingerprint); err != nil {
			return fmt.Errorf("back up previous profile snapshot: %w", err)
		}
		if err := removeProfileDatabase(filepath.Join(journal.Destination, profileDatabaseName)); err != nil {
			return fmt.Errorf("remove previous profile database: %w", err)
		}
		if err := os.RemoveAll(filepath.Join(journal.Destination, profileAttachmentsName)); err != nil {
			return fmt.Errorf("remove previous profile attachments: %w", err)
		}
		if err := syncProfileDirectory(journal.Destination); err != nil {
			return fmt.Errorf("sync cleared publication destination: %w", err)
		}
	}
	if err := os.MkdirAll(journal.Destination, 0o700); err != nil {
		return fmt.Errorf("create publication destination: %w", err)
	}
	if err := installProfileSnapshot(journal.Stage, journal.Destination); err != nil {
		return fmt.Errorf("publish profile snapshot: %w", err)
	}
	return finishProfilePublication(journal, true)
}

func recoverProfilePublish(ctx context.Context, mygoRoot string) error {
	journalPath := filepath.Join(mygoRoot, profileJournalName)
	var journal profilePublishJournal
	found, err := readJSONFile(journalPath, &journal)
	if err != nil {
		return fmt.Errorf("read profile publication journal: %w", err)
	}
	if !found {
		return nil
	}
	if journal.Version != profileManifestVersion || !filepath.IsAbs(journal.MyGoRoot) || !filepath.IsAbs(journal.Destination) || !filepath.IsAbs(journal.Stage) {
		return errors.New("profile publication journal is invalid")
	}
	if !sameProfilePath(journal.MyGoRoot, mygoRoot) {
		return errors.New("profile publication journal belongs to another MyGo profile")
	}
	if journal.Backup != "" && !filepath.IsAbs(journal.Backup) {
		return errors.New("profile publication journal backup path is invalid")
	}

	stageDatabaseExists, stageAttachmentsExists, err := inspectProfileSnapshot(journal.Stage)
	if err != nil {
		return fmt.Errorf("inspect staged profile snapshot: %w", err)
	}
	stageComplete := stageDatabaseExists && stageAttachmentsExists
	if stageComplete && journal.StageFingerprint != "" {
		fingerprint, fingerprintErr := fingerprintProfileSnapshot(journal.Stage)
		if fingerprintErr != nil {
			return fmt.Errorf("fingerprint staged profile snapshot: %w", fingerprintErr)
		}
		stageComplete = fingerprint == journal.StageFingerprint
	}

	destinationDatabaseExists, destinationAttachmentsExists, err := inspectProfileSnapshot(journal.Destination)
	if err != nil {
		return fmt.Errorf("inspect published profile snapshot: %w", err)
	}
	destinationComplete := destinationDatabaseExists && destinationAttachmentsExists
	stageEmpty := !stageDatabaseExists && !stageAttachmentsExists

	if destinationComplete && stageEmpty {
		published := true
		if journal.StageFingerprint != "" {
			fingerprint, fingerprintErr := fingerprintProfileSnapshot(journal.Destination)
			if fingerprintErr != nil {
				return fmt.Errorf("fingerprint published profile snapshot: %w", fingerprintErr)
			}
			published = fingerprint == journal.StageFingerprint
		}
		if published {
			return finishProfilePublication(journal, true)
		}
	}

	var backupDatabaseExists, backupAttachmentsExists bool
	if journal.Backup != "" {
		backupDatabaseExists, backupAttachmentsExists, err = inspectProfileSnapshot(journal.Backup)
		if err != nil {
			return fmt.Errorf("inspect profile publication backup: %w", err)
		}
	}
	backupComplete := backupDatabaseExists && backupAttachmentsExists
	backupMatchesDestination := backupComplete && journal.DestinationFingerprint == ""
	if backupComplete && journal.DestinationFingerprint != "" {
		fingerprint, fingerprintErr := fingerprintProfileSnapshot(journal.Backup)
		if fingerprintErr != nil {
			return fmt.Errorf("fingerprint profile publication backup: %w", fingerprintErr)
		}
		backupMatchesDestination = fingerprint == journal.DestinationFingerprint
		backupComplete = backupMatchesDestination
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if stageComplete {
		if journal.Backup != "" && !backupComplete {
			return fmt.Errorf(
				"cannot recover profile publication: previous profile backup is incomplete or does not match the recorded destination (backup database=%t attachments=%t, matches destination fingerprint=%t); preserving journal, backup, stage, and destination",
				backupDatabaseExists,
				backupAttachmentsExists,
				backupMatchesDestination,
			)
		}
		if err := installProfileSnapshot(journal.Stage, journal.Destination); err != nil {
			return fmt.Errorf("complete interrupted profile publication: %w", err)
		}
		return finishProfilePublication(journal, true)
	}
	if backupComplete {
		if err := installProfileSnapshot(journal.Backup, journal.Destination); err != nil {
			return fmt.Errorf("restore previous profile snapshot: %w", err)
		}
		return finishProfilePublication(journal, false)
	}
	return fmt.Errorf(
		"cannot recover profile publication: no complete stage or backup is available (stage database=%t attachments=%t, backup database=%t attachments=%t, destination database=%t attachments=%t); preserving all files",
		stageDatabaseExists,
		stageAttachmentsExists,
		backupDatabaseExists,
		backupAttachmentsExists,
		destinationDatabaseExists,
		destinationAttachmentsExists,
	)
}

func profileHasDestination(root string) (bool, error) {
	databaseExists, err := regularFileExists(profileDatabasePath(root))
	if err != nil {
		return false, err
	}
	if databaseExists {
		return true, nil
	}
	info, err := os.Lstat(profileAttachmentsPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

func profileHasData(root string) (bool, error) {
	if root == "" {
		return false, nil
	}
	databaseExists, err := regularFileExists(profileDatabasePath(root))
	if err != nil {
		return false, err
	}
	if databaseExists {
		return true, nil
	}
	attachmentsRoot := profileAttachmentsPath(root)
	info, err := os.Lstat(attachmentsRoot)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, errors.New("attachment root is not a directory")
	}
	directories, err := os.ReadDir(attachmentsRoot)
	if err != nil {
		return false, err
	}
	for _, directory := range directories {
		name := directory.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !directory.IsDir() || !attachmentDirectory.MatchString(name) {
			return false, fmt.Errorf("invalid attachment directory %q", name)
		}
		entries, err := os.ReadDir(filepath.Join(attachmentsRoot, name))
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return false, errors.New("attachment tree contains a symbolic link")
			}
			if entry.IsDir() {
				return false, fmt.Errorf("invalid attachment entry %q", entry.Name())
			}
			return true, nil
		}
	}
	return false, nil
}

func ensureElectronOffline(root string) (bool, error) {
	if root == "" {
		return true, nil
	}
	running, evidence, checked, err := detectLiveElectron(root)
	if err != nil {
		return checked, fmt.Errorf("check whether Electron is running: %w", err)
	}
	if running {
		return checked, fmt.Errorf("%w: %s; quit Electron before upgrading or rolling back Moss data", ErrElectronRunning, evidence)
	}
	return checked, nil
}

func detectLiveElectron(root string) (bool, string, bool, error) {
	lockPath := filepath.Join(root, "SingletonLock")
	info, err := os.Lstat(lockPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, "", false, nil
	}
	if err != nil {
		return false, "", true, err
	}
	target := ""
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err = os.Readlink(lockPath)
		if err != nil {
			return false, "", true, err
		}
	case info.Mode().IsRegular():
		data, err := os.ReadFile(lockPath)
		if err != nil {
			return false, "", true, err
		}
		if len(data) > 4096 {
			data = data[:4096]
		}
		target = strings.TrimSpace(string(data))
	default:
		return false, "", true, errors.New("SingletonLock is not a regular file or symbolic link")
	}
	host, pid, ok := parseElectronSingletonTarget(target)
	if !ok {
		return false, "", true, fmt.Errorf("cannot parse Electron SingletonLock target %q", target)
	}
	localHost, err := os.Hostname()
	if err != nil {
		return false, "", true, err
	}
	if host != "" && !sameHost(host, localHost) {
		return false, "", true, nil
	}
	alive, err := profileProcessAlive(pid)
	if err != nil {
		return false, "", true, err
	}
	if !alive {
		return false, "", true, nil
	}
	return true, fmt.Sprintf("SingletonLock points to pid %d on %s", pid, host), true, nil
}

func parseElectronSingletonTarget(target string) (string, int, bool) {
	target = strings.TrimSpace(target)
	if pid, err := strconv.Atoi(target); err == nil && pid > 0 {
		return "", pid, true
	}
	index := strings.LastIndex(target, "-")
	if index <= 0 || index == len(target)-1 {
		return "", 0, false
	}
	pid, err := strconv.Atoi(target[index+1:])
	if err != nil || pid <= 0 {
		return "", 0, false
	}
	return target[:index], pid, true
}

func sameHost(first, second string) bool {
	if strings.EqualFold(first, second) {
		return true
	}
	first = strings.SplitN(first, ".", 2)[0]
	second = strings.SplitN(second, ".", 2)[0]
	return strings.EqualFold(first, second)
}

func fingerprintProfile(root string) (string, error) {
	if root == "" {
		return "", errors.New("profile root is required")
	}
	hash := sha256.New()
	_, _ = io.WriteString(hash, profileFingerprintLabel+"\n")
	for _, suffix := range []string{"", "-wal"} {
		name := profileDatabaseName + suffix
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintf(hash, "database%s:absent\n", suffix)
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s is not a regular file", name)
		}
		if suffix == "-wal" && info.Size() == 0 {
			_, _ = fmt.Fprintf(hash, "database%s:absent\n", suffix)
			continue
		}
		_, _ = fmt.Fprintf(hash, "database%s:%d\n", suffix, info.Size())
		if err := hashFileInto(hash, path); err != nil {
			return "", err
		}
	}

	attachmentsRoot := profileAttachmentsPath(root)
	info, err := os.Lstat(attachmentsRoot)
	if errors.Is(err, os.ErrNotExist) {
		_, _ = io.WriteString(hash, "attachments:absent\n")
	} else if err != nil {
		return "", err
	} else {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", errors.New("attachment root is not a directory")
		}
		_, _ = io.WriteString(hash, "attachments:present\n")
		err := filepath.WalkDir(attachmentsRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == attachmentsRoot {
				return nil
			}
			relative, err := filepath.Rel(attachmentsRoot, path)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			entryInfo, err := entry.Info()
			if err != nil {
				return err
			}
			if entryInfo.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("attachment tree contains a symbolic link: %s", relative)
			}
			if entry.IsDir() {
				_, _ = fmt.Fprintf(hash, "d:%s:%o\n", relative, entryInfo.Mode().Perm())
				return nil
			}
			if !entryInfo.Mode().IsRegular() {
				return fmt.Errorf("attachment is not a regular file: %s", relative)
			}
			_, _ = fmt.Fprintf(hash, "f:%s:%d:%o\n", relative, entryInfo.Size(), entryInfo.Mode().Perm())
			return hashFileInto(hash, path)
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func copyProfileAttachments(sourceRoot, destinationRoot string) (map[string]copiedAttachment, error) {
	if err := os.MkdirAll(destinationRoot, 0o700); err != nil {
		return nil, err
	}
	sourceInfo, err := os.Lstat(sourceRoot)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]copiedAttachment{}, nil
	}
	if err != nil {
		return nil, err
	}
	if sourceInfo.Mode()&os.ModeSymlink != 0 || !sourceInfo.IsDir() {
		return nil, errors.New("attachment root is not a directory")
	}

	directories, err := os.ReadDir(sourceRoot)
	if err != nil {
		return nil, err
	}
	copied := make(map[string]copiedAttachment)
	for _, directory := range directories {
		name := directory.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if directory.IsDir() == false || !attachmentDirectory.MatchString(name) {
			return nil, fmt.Errorf("invalid attachment directory %q", name)
		}
		sourceDirectory := filepath.Join(sourceRoot, name)
		directoryInfo, err := os.Lstat(sourceDirectory)
		if err != nil {
			return nil, err
		}
		if directoryInfo.Mode()&os.ModeSymlink != 0 || !directoryInfo.IsDir() {
			return nil, fmt.Errorf("attachment directory %q is not a directory", name)
		}
		destinationDirectory := filepath.Join(destinationRoot, name)
		if err := os.Mkdir(destinationDirectory, 0o700); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(sourceDirectory)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			fileName := entry.Name()
			if strings.HasPrefix(fileName, ".") {
				continue
			}
			storageKey := "attachments/" + name + "/" + fileName
			if !attachmentKey.MatchString(storageKey) {
				return nil, fmt.Errorf("invalid attachment file %q", storageKey)
			}
			sourcePath := filepath.Join(sourceDirectory, fileName)
			fileInfo, err := os.Lstat(sourcePath)
			if err != nil {
				return nil, err
			}
			if fileInfo.Mode()&os.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() {
				return nil, fmt.Errorf("attachment %q is not a regular file", storageKey)
			}
			if fileInfo.Size() == 0 || fileInfo.Size() > maxAttachmentBytes {
				return nil, fmt.Errorf("attachment %q is outside the allowed size", storageKey)
			}
			copiedInfo, err := copyProfileFile(sourcePath, filepath.Join(destinationDirectory, fileName))
			if err != nil {
				return nil, fmt.Errorf("copy attachment %q: %w", storageKey, err)
			}
			copied[storageKey] = copiedInfo
		}
	}
	return copied, nil
}

func validateAttachmentReferences(ctx context.Context, databasePath string, copied map[string]copiedAttachment) error {
	db, err := sql.Open("sqlite", databasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var tableName string
	err = db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'files'").Scan(&tableName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	columns, err := tableColumns(ctx, db, "files")
	if err != nil {
		return err
	}
	query := "SELECT data FROM files"
	if _, ok := columns["deleted_at"]; ok {
		query += " WHERE deleted_at IS NULL"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return err
		}
		var record struct {
			StorageKey string `json:"storageKey"`
			ByteSize   *int64 `json:"byteSize"`
			SHA256     string `json:"sha256"`
		}
		if err := json.Unmarshal([]byte(data), &record); err != nil {
			return fmt.Errorf("parse attachment record: %w", err)
		}
		if record.StorageKey == "" {
			continue
		}
		if !attachmentKey.MatchString(record.StorageKey) {
			return fmt.Errorf("invalid attachment storage key %q", record.StorageKey)
		}
		file, ok := copied[record.StorageKey]
		if !ok {
			return fmt.Errorf("attachment file is missing: %s", record.StorageKey)
		}
		if record.ByteSize != nil && *record.ByteSize != file.Size {
			return fmt.Errorf("attachment size does not match its record: %s", record.StorageKey)
		}
		if record.SHA256 != "" && !strings.EqualFold(record.SHA256, file.SHA256) {
			return fmt.Errorf("attachment checksum does not match its record: %s", record.StorageKey)
		}
	}
	return rows.Err()
}

func tableColumns(ctx context.Context, db *sql.DB, table string) (map[string]struct{}, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := make(map[string]struct{})
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull, primaryKey int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, err
		}
		columns[name] = struct{}{}
	}
	return columns, rows.Err()
}

func validateProfileDatabase(ctx context.Context, path string) error {
	exists, err := regularFileExists(path)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("database file is missing")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return err
	}
	integrityOK := false
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			rows.Close()
			return err
		}
		if result != "ok" {
			rows.Close()
			return fmt.Errorf("SQLite integrity check failed: %s", result)
		}
		integrityOK = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !integrityOK {
		return errors.New("SQLite integrity check returned no result")
	}

	foreignKeys, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer foreignKeys.Close()
	if foreignKeys.Next() {
		return errors.New("SQLite foreign key check failed")
	}
	return foreignKeys.Err()
}

func vacuumProfileDatabase(ctx context.Context, source, destination string) error {
	if source == destination {
		return errors.New("database backup destination matches its source")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return err
	}
	if info, err := os.Lstat(destination); err == nil {
		if info.IsDir() {
			return errors.New("database backup destination is a directory")
		}
		if err := os.Remove(destination); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	db, err := sql.Open("sqlite", source)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO "+sqliteString(destination)); err != nil {
		return err
	}
	if err := syncProfileFile(destination); err != nil {
		return err
	}
	return syncProfileDirectory(filepath.Dir(destination))
}

func sqliteString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func readProfileManifest(root string) (profileManifest, bool, error) {
	var manifest profileManifest
	found, err := readJSONFile(filepath.Join(root, profileManifestName), &manifest)
	if err != nil || !found {
		return manifest, found, err
	}
	if manifest.Version != profileManifestVersion {
		return profileManifest{}, false, fmt.Errorf("unsupported profile manifest version %d", manifest.Version)
	}
	if manifest.Owner != "" && manifest.Owner != profileOwnerMyGo && manifest.Owner != profileOwnerElectron {
		return profileManifest{}, false, fmt.Errorf("invalid profile owner %q", manifest.Owner)
	}
	return manifest, true, nil
}

func writeProfileManifest(root string, manifest profileManifest) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	manifest.Version = profileManifestVersion
	if manifest.Owner == "" {
		manifest.Owner = profileOwnerMyGo
	}
	if manifest.UpdatedAt == "" {
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return writeJSONAtomic(filepath.Join(root, profileManifestName), manifest)
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	tempPath := filepath.Join(directory, "."+filepath.Base(path)+".tmp-"+profileID())
	file, err := os.OpenFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return syncProfileDirectory(directory)
}

func readJSONFile(path string, destination any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, destination); err != nil {
		return false, err
	}
	return true, nil
}

func copyProfileFile(source, destination string) (copiedAttachment, error) {
	input, err := os.Open(source)
	if err != nil {
		return copiedAttachment{}, err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return copiedAttachment{}, err
	}
	if !info.Mode().IsRegular() {
		return copiedAttachment{}, errors.New("source is not a regular file")
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return copiedAttachment{}, err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(output, hash), io.LimitReader(input, maxAttachmentBytes+1))
	if copyErr == nil && written != info.Size() {
		copyErr = errors.New("attachment changed while it was copied")
	}
	syncErr := output.Sync()
	closeErr := output.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return copiedAttachment{}, err
	}
	return copiedAttachment{Size: written, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func hashFileInto(destination io.Writer, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(destination, file)
	return err
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func regularFileExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%s is a symbolic link", path)
	}
	return info.Mode().IsRegular(), nil
}

func removeProfileDatabase(path string) error {
	for _, candidate := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(candidate); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func inspectProfileSnapshot(root string) (databaseExists, attachmentsExists bool, err error) {
	databaseExists, err = regularFileExists(profileDatabasePath(root))
	if err != nil {
		return false, false, err
	}
	attachmentsExists, err = regularDirectoryExists(profileAttachmentsPath(root))
	if err != nil {
		return false, false, err
	}
	return databaseExists, attachmentsExists, nil
}

func profileSnapshotComplete(root string) (bool, error) {
	databaseExists, attachmentsExists, err := inspectProfileSnapshot(root)
	if err != nil {
		return false, err
	}
	return databaseExists && attachmentsExists, nil
}

func regularDirectoryExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%s is a symbolic link", path)
	}
	return info.IsDir(), nil
}

func fingerprintProfileSnapshot(root string) (string, error) {
	hash := sha256.New()
	_, _ = io.WriteString(hash, profileFingerprintLabel+"-snapshot\n")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		state, err := profileFileState(filepath.Join(root, profileDatabaseName+suffix), suffix == "-wal")
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(hash, "database%s:%s\n", suffix, state)
	}
	attachments, err := fingerprintAttachmentTree(profileAttachmentsPath(root))
	if err != nil {
		return "", err
	}
	_, _ = fmt.Fprintf(hash, "attachments:%s\n", attachments)
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func profileFileState(path string, ignoreZeroLength bool) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "absent", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s is a symbolic link", path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if ignoreZeroLength && info.Size() == 0 {
		return "absent", nil
	}
	hash, err := fileSHA256(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%s", info.Size(), hash), nil
}

func fingerprintAttachmentTree(root string) (string, error) {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return "absent", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("attachment root is not a directory")
	}
	hash := sha256.New()
	_, _ = io.WriteString(hash, "attachments:present\n")
	directories, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, directory := range directories {
		name := directory.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !directory.IsDir() || !attachmentDirectory.MatchString(name) {
			return "", fmt.Errorf("invalid attachment directory %q", name)
		}
		_, _ = fmt.Fprintf(hash, "d:%s\n", name)
		directoryPath := filepath.Join(root, name)
		entries, err := os.ReadDir(directoryPath)
		if err != nil {
			return "", err
		}
		for _, entry := range entries {
			fileName := entry.Name()
			if strings.HasPrefix(fileName, ".") {
				continue
			}
			filePath := filepath.Join(directoryPath, fileName)
			fileInfo, err := os.Lstat(filePath)
			if err != nil {
				return "", err
			}
			if fileInfo.Mode()&os.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() {
				return "", fmt.Errorf("attachment %q is not a regular file", fileName)
			}
			_, _ = fmt.Fprintf(hash, "f:%s/%s:%d\n", name, fileName, fileInfo.Size())
			if err := hashFileInto(hash, filePath); err != nil {
				return "", err
			}
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func profileSnapshotsMatch(firstRoot, secondRoot string) (bool, error) {
	databaseMatches, err := profileDatabaseSetMatches(firstRoot, secondRoot)
	if err != nil || !databaseMatches {
		return false, err
	}
	return profileAttachmentTreesMatch(firstRoot, secondRoot)
}

func profileDatabaseSetMatches(firstRoot, secondRoot string) (bool, error) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		first, err := profileFileState(filepath.Join(firstRoot, profileDatabaseName+suffix), suffix == "-wal")
		if err != nil {
			return false, err
		}
		second, err := profileFileState(filepath.Join(secondRoot, profileDatabaseName+suffix), suffix == "-wal")
		if err != nil {
			return false, err
		}
		if first != second {
			return false, nil
		}
	}
	return true, nil
}

func profileAttachmentTreesMatch(firstRoot, secondRoot string) (bool, error) {
	first, err := fingerprintAttachmentTree(profileAttachmentsPath(firstRoot))
	if err != nil {
		return false, err
	}
	second, err := fingerprintAttachmentTree(profileAttachmentsPath(secondRoot))
	if err != nil {
		return false, err
	}
	return first == second, nil
}

func backupProfileDestination(destinationRoot, backupPath, expectedFingerprint string) error {
	if info, err := os.Lstat(backupPath); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("profile publication backup is not a directory: %s", backupPath)
		}
		if expectedFingerprint != "" {
			fingerprint, fingerprintErr := fingerprintProfileSnapshot(backupPath)
			if fingerprintErr != nil {
				return fingerprintErr
			}
			if fingerprint == expectedFingerprint {
				return nil
			}
		}
		matches, matchErr := profileSnapshotsMatch(destinationRoot, backupPath)
		if matchErr != nil {
			return matchErr
		}
		if matches {
			return nil
		}
		return fmt.Errorf("profile publication backup is incomplete: %s", backupPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	parent := filepath.Dir(backupPath)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tempPath, err := os.MkdirTemp(parent, "."+filepath.Base(backupPath)+".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempPath)
	if err := copyProfileSnapshot(destinationRoot, tempPath); err != nil {
		return err
	}
	if err := syncProfileTree(tempPath); err != nil {
		return err
	}
	matches, err := profileSnapshotsMatch(destinationRoot, tempPath)
	if err != nil {
		return err
	}
	if !matches {
		return errors.New("profile backup copy does not match its source")
	}
	if expectedFingerprint != "" {
		fingerprint, fingerprintErr := fingerprintProfileSnapshot(tempPath)
		if fingerprintErr != nil {
			return fingerprintErr
		}
		if fingerprint != expectedFingerprint {
			return errors.New("profile backup does not match the recorded destination")
		}
	}
	if err := os.Rename(tempPath, backupPath); err != nil {
		return err
	}
	return syncProfileDirectory(parent)
}

func copyProfileSnapshot(sourceRoot, destinationRoot string) error {
	if err := os.MkdirAll(destinationRoot, 0o700); err != nil {
		return err
	}
	databaseExists, err := regularFileExists(profileDatabasePath(sourceRoot))
	if err != nil {
		return err
	}
	if databaseExists {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			source := filepath.Join(sourceRoot, profileDatabaseName+suffix)
			exists, err := regularFileExists(source)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			if _, err := copyProfileFileVerified(source, filepath.Join(destinationRoot, profileDatabaseName+suffix)); err != nil {
				return err
			}
		}
	}
	attachmentsExists, err := regularDirectoryExists(profileAttachmentsPath(sourceRoot))
	if err != nil {
		return err
	}
	if attachmentsExists {
		if _, err := copyProfileAttachments(profileAttachmentsPath(sourceRoot), profileAttachmentsPath(destinationRoot)); err != nil {
			return err
		}
	}
	return nil
}

func installProfileSnapshot(sourceRoot, destinationRoot string) error {
	if err := os.MkdirAll(destinationRoot, 0o700); err != nil {
		return err
	}
	if err := installProfileAttachments(sourceRoot, destinationRoot); err != nil {
		return err
	}
	if err := installProfileDatabaseSet(sourceRoot, destinationRoot); err != nil {
		return err
	}
	return syncProfileDirectory(destinationRoot)
}

func installProfileAttachments(sourceRoot, destinationRoot string) error {
	matches, err := profileAttachmentTreesMatch(sourceRoot, destinationRoot)
	if err != nil {
		return err
	}
	if matches {
		return nil
	}
	tempRoot, err := os.MkdirTemp(destinationRoot, "."+profileAttachmentsName+".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempRoot)
	if _, err := copyProfileAttachments(profileAttachmentsPath(sourceRoot), profileAttachmentsPath(tempRoot)); err != nil {
		return err
	}
	if err := syncProfileTree(tempRoot); err != nil {
		return err
	}
	matches, err = profileAttachmentTreesMatch(sourceRoot, tempRoot)
	if err != nil {
		return err
	}
	if !matches {
		return errors.New("profile attachments did not copy faithfully")
	}
	tempAttachments := profileAttachmentsPath(tempRoot)
	if err := os.RemoveAll(profileAttachmentsPath(destinationRoot)); err != nil {
		return err
	}
	if err := os.Rename(tempAttachments, profileAttachmentsPath(destinationRoot)); err != nil {
		return err
	}
	return syncProfileDirectory(destinationRoot)
}

func installProfileDatabaseSet(sourceRoot, destinationRoot string) error {
	matches, err := profileDatabaseSetMatches(sourceRoot, destinationRoot)
	if err != nil {
		return err
	}
	if matches {
		return nil
	}
	sourceDatabase := profileDatabasePath(sourceRoot)
	exists, err := regularFileExists(sourceDatabase)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("profile database snapshot is missing its database")
	}
	if err := os.MkdirAll(destinationRoot, 0o700); err != nil {
		return err
	}
	destinationDatabase := profileDatabasePath(destinationRoot)
	if err := removeProfileDatabase(destinationDatabase); err != nil {
		return err
	}
	if err := syncProfileDirectory(destinationRoot); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		source := sourceDatabase + suffix
		exists, err := regularFileExists(source)
		if err != nil {
			return err
		}
		if exists {
			if err := atomicCopyProfileFile(source, destinationDatabase+suffix); err != nil {
				return err
			}
		}
		if err := syncProfileDirectory(destinationRoot); err != nil {
			return err
		}
	}
	if err := atomicCopyProfileFile(sourceDatabase, destinationDatabase); err != nil {
		return err
	}
	return syncProfileDirectory(destinationRoot)
}

func atomicCopyProfileFile(source, destination string) error {
	directory := filepath.Dir(destination)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	tempPath := filepath.Join(directory, "."+filepath.Base(destination)+".tmp-"+profileID())
	if _, err := copyProfileFileVerified(source, tempPath); err != nil {
		return err
	}
	if err := os.Rename(tempPath, destination); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return syncProfileDirectory(directory)
}

func copyProfileFileVerified(source, destination string) (copiedAttachment, error) {
	input, err := os.Open(source)
	if err != nil {
		return copiedAttachment{}, err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return copiedAttachment{}, err
	}
	if !info.Mode().IsRegular() {
		return copiedAttachment{}, errors.New("source is not a regular file")
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return copiedAttachment{}, err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(output, hash), input)
	if copyErr == nil && written != info.Size() {
		copyErr = errors.New("file changed while it was copied")
	}
	syncErr := output.Sync()
	closeErr := output.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(destination)
		return copiedAttachment{}, err
	}
	copiedHash, err := fileSHA256(destination)
	if err != nil {
		_ = os.Remove(destination)
		return copiedAttachment{}, err
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if copiedHash != digest {
		_ = os.Remove(destination)
		return copiedAttachment{}, errors.New("file copy does not match its source")
	}
	return copiedAttachment{Size: written, SHA256: digest}, nil
}

func syncProfileTree(root string) error {
	var directories []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			directories = append(directories, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for index := len(directories) - 1; index >= 0; index-- {
		if err := syncProfileDirectory(directories[index]); err != nil {
			return err
		}
	}
	return nil
}

func finishProfilePublication(journal profilePublishJournal, recordManifest bool) error {
	if recordManifest {
		manifest := journal.Manifest
		manifest.Version = profileManifestVersion
		if manifest.Owner == profileOwnerElectron {
			fingerprint, err := fingerprintProfile(journal.Destination)
			if err != nil {
				return fmt.Errorf("fingerprint recovered Electron profile: %w", err)
			}
			manifest.SourceFingerprint = fingerprint
		}
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := writeProfileManifest(journal.MyGoRoot, manifest); err != nil {
			return fmt.Errorf("save recovered profile manifest: %w", err)
		}
	}
	journalPath := filepath.Join(journal.MyGoRoot, profileJournalName)
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove profile publication journal: %w", err)
	}
	if err := syncProfileDirectory(journal.MyGoRoot); err != nil {
		return fmt.Errorf("sync profile journal directory: %w", err)
	}
	if err := os.RemoveAll(journal.Stage); err != nil {
		return fmt.Errorf("remove profile staging directory: %w", err)
	}
	if err := syncProfileDirectory(filepath.Dir(journal.Stage)); err != nil {
		return fmt.Errorf("sync profile staging directory: %w", err)
	}
	if journal.Backup != "" {
		if err := os.RemoveAll(journal.Backup); err != nil {
			return fmt.Errorf("remove profile publication backup: %w", err)
		}
		if err := syncProfileDirectory(filepath.Dir(journal.Backup)); err != nil {
			return fmt.Errorf("sync profile publication backup directory: %w", err)
		}
	}
	return syncProfileDirectory(journal.MyGoRoot)
}

func syncProfileFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func syncProfileDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil && !errors.Is(err, os.ErrInvalid) {
		return err
	}
	return nil
}

func cleanupStaleProfileStages(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), profileStagePrefix) {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}

func newProfileBackupDir(root, label string) string {
	stamp := time.Now().UTC().Format("20060102T150405Z")
	return filepath.Join(root, profileBackupsName, stamp+"-"+label+"-"+profileID())
}

func profileID() string {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(value[:])
}
