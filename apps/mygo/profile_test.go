package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	profileTestDirectory = "11111111-1111-4111-8111-111111111111"
	profileTestFileName  = "22222222-2222-4222-8222-222222222222.txt"
)

type profileTestFile struct {
	name       string
	content    []byte
	storageKey string
	sha256     string
}

func TestProfileMigratesElectronDataAndReopens(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	attachment := writeProfileTestAttachment(t, electronRoot)
	createProfileTestDatabase(t, filepath.Join(electronRoot, profileDatabaseName), []string{"electron"}, []profileTestFile{attachment})

	lease, err := OpenMyGoProfile(context.Background(), ProfileOptions{
		ElectronUserData: electronRoot,
		MyGoUserData:     mygoRoot,
	})
	if err != nil {
		t.Fatalf("open MyGo profile: %v", err)
	}
	if lease.DatabasePath() != filepath.Join(mygoRoot, profileDatabaseName) {
		t.Fatalf("database path = %q", lease.DatabasePath())
	}
	if lease.AttachmentsPath() != filepath.Join(mygoRoot, profileAttachmentsName) {
		t.Fatalf("attachments path = %q", lease.AttachmentsPath())
	}
	assertProfileTestValues(t, lease.DatabasePath(), []string{"electron"})
	assertProfileTestAttachment(t, filepath.Join(lease.AttachmentsPath(), filepath.FromSlash(attachment.storageKey[len("attachments/"):])), attachment.content)
	assertProfileTestValues(t, filepath.Join(electronRoot, profileDatabaseName), []string{"electron"})

	manifest, found, err := readProfileManifest(mygoRoot)
	if err != nil || !found {
		t.Fatalf("read profile manifest: found=%v err=%v", found, err)
	}
	if manifest.Owner != profileOwnerMyGo || manifest.SourceFingerprint == "" {
		t.Fatalf("unexpected manifest: %#v", manifest)
	}
	if manifest.LastBackup == "" {
		t.Fatal("migration did not record a backup")
	}
	assertProfileTestValues(t, filepath.Join(manifest.LastBackup, profileDatabaseName), []string{"electron"})
	if err := lease.Close(); err != nil {
		t.Fatalf("close MyGo profile: %v", err)
	}

	reopened, err := OpenMyGoProfile(context.Background(), ProfileOptions{
		ElectronUserData: electronRoot,
		MyGoUserData:     mygoRoot,
	})
	if err != nil {
		t.Fatalf("reopen MyGo profile: %v", err)
	}
	assertProfileTestValues(t, reopened.DatabasePath(), []string{"electron"})
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened profile: %v", err)
	}
}

func TestProfileLockRejectsConcurrentOwner(t *testing.T) {
	mygoRoot := filepath.Join(t.TempDir(), "mygo")
	lease, err := OpenMyGoProfile(context.Background(), ProfileOptions{MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("open profile: %v", err)
	}
	if _, err := OpenMyGoProfile(context.Background(), ProfileOptions{MyGoUserData: mygoRoot}); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("second open error = %v, want ErrProfileInUse", err)
	}
	if _, err := RollbackMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: filepath.Join(t.TempDir(), "electron"), MyGoUserData: mygoRoot}); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("rollback while leased error = %v, want ErrProfileInUse", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("close profile: %v", err)
	}
	second, err := OpenMyGoProfile(context.Background(), ProfileOptions{MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("open after release: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second profile: %v", err)
	}
}

func TestProfileLeaseExcludesElectronWritesUntilClose(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	electronDatabase := filepath.Join(electronRoot, profileDatabaseName)
	createProfileTestDatabase(t, electronDatabase, []string{"electron"}, nil)

	lease, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("open profile: %v", err)
	}

	err = insertProfileTestValue(electronDatabase, "while-leased")
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_BUSY {
		t.Fatalf("Electron write while leased error = %v, want SQLITE_BUSY", err)
	}
	assertProfileTestValues(t, electronDatabase, []string{"electron"})

	if err := lease.Close(); err != nil {
		t.Fatalf("close profile: %v", err)
	}
	if err := insertProfileTestValue(electronDatabase, "after-close"); err != nil {
		t.Fatalf("Electron write after close: %v", err)
	}
	assertProfileTestValues(t, electronDatabase, []string{"electron", "after-close"})
}

func TestProfileRollbackPublishesLatestMyGoData(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	electronDatabase := filepath.Join(electronRoot, profileDatabaseName)
	createProfileTestDatabase(t, electronDatabase, []string{"electron"}, nil)

	lease, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("open profile: %v", err)
	}
	appendProfileTestValue(t, lease.DatabasePath(), "mygo")
	if err := lease.Close(); err != nil {
		t.Fatalf("close profile: %v", err)
	}

	result, err := RollbackMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("rollback profile: %v", err)
	}
	if result.AlreadyCurrent || result.DatabasePath != electronDatabase {
		t.Fatalf("unexpected rollback result: %#v", result)
	}
	assertProfileTestValues(t, electronDatabase, []string{"electron", "mygo"})
	assertProfileTestValues(t, filepath.Join(mygoRoot, profileDatabaseName), []string{"electron", "mygo"})
	if result.BackupPath == "" {
		t.Fatal("rollback did not record a backup")
	}
	assertProfileTestValues(t, filepath.Join(result.BackupPath, profileDatabaseName), []string{"electron", "mygo"})

	appendProfileTestValue(t, electronDatabase, "electron-again")
	reopened, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("reopen after rollback: %v", err)
	}
	assertProfileTestValues(t, reopened.DatabasePath(), []string{"electron", "mygo", "electron-again"})
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened profile: %v", err)
	}
}

func TestProfileRollbackDoesNotOverwriteNewerElectronData(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	electronDatabase := filepath.Join(electronRoot, profileDatabaseName)
	createProfileTestDatabase(t, electronDatabase, []string{"electron"}, nil)

	lease, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot})
	if err != nil {
		t.Fatalf("open profile: %v", err)
	}
	appendProfileTestValue(t, lease.DatabasePath(), "mygo")
	if err := lease.Close(); err != nil {
		t.Fatalf("close profile: %v", err)
	}
	appendProfileTestValue(t, electronDatabase, "electron-newer")

	if _, err := RollbackMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot}); !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("rollback error = %v, want ErrProfileChanged", err)
	}
	assertProfileTestValues(t, electronDatabase, []string{"electron", "electron-newer"})
	assertProfileTestValues(t, filepath.Join(mygoRoot, profileDatabaseName), []string{"electron", "mygo"})
}

func TestProfileValidationRejectsAttachmentChecksumMismatch(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	attachment := writeProfileTestAttachment(t, electronRoot)
	attachment.sha256 = "0000000000000000000000000000000000000000000000000000000000000000"
	createProfileTestDatabase(t, filepath.Join(electronRoot, profileDatabaseName), []string{"electron"}, []profileTestFile{attachment})

	if _, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot}); err == nil {
		t.Fatal("migration accepted an attachment with a mismatched checksum")
	}
	if _, err := os.Lstat(filepath.Join(mygoRoot, profileDatabaseName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid migration published a database: %v", err)
	}
}

func TestProfileRejectsLiveElectron(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	createProfileTestDatabase(t, filepath.Join(electronRoot, profileDatabaseName), []string{"electron"}, nil)
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hostname+"-"+strconv.Itoa(os.Getpid()), filepath.Join(electronRoot, "SingletonLock")); err != nil {
		t.Skipf("cannot create Electron singleton lock: %v", err)
	}
	if _, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot}); !errors.Is(err, ErrElectronRunning) {
		t.Fatalf("open with live Electron error = %v, want ErrElectronRunning", err)
	}
	if _, err := os.Lstat(filepath.Join(mygoRoot, profileDatabaseName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("live Electron migration published a database: %v", err)
	}
}

func TestProfileRejectsIndependentTargetAndSourceWithoutBaseline(t *testing.T) {
	root := t.TempDir()
	electronRoot := filepath.Join(root, "electron")
	mygoRoot := filepath.Join(root, "mygo")
	createProfileTestDatabase(t, filepath.Join(electronRoot, profileDatabaseName), []string{"electron"}, nil)
	createProfileTestDatabase(t, filepath.Join(mygoRoot, profileDatabaseName), []string{"mygo"}, nil)

	if _, err := OpenMyGoProfile(context.Background(), ProfileOptions{ElectronUserData: electronRoot, MyGoUserData: mygoRoot}); !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("independent profiles error = %v, want ErrProfileChanged", err)
	}
	assertProfileTestValues(t, filepath.Join(electronRoot, profileDatabaseName), []string{"electron"})
	assertProfileTestValues(t, filepath.Join(mygoRoot, profileDatabaseName), []string{"mygo"})
}

func TestProfileRecoveryCompletesPublishedJournal(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	createProfileTestDatabase(t, filepath.Join(destination, profileDatabaseName), []string{"published"}, nil)
	if err := os.MkdirAll(filepath.Join(destination, profileAttachmentsName), 0o700); err != nil {
		t.Fatal(err)
	}
	stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	journal := profilePublishJournal{
		Version:     profileManifestVersion,
		MyGoRoot:    mygoRoot,
		Destination: destination,
		Stage:       stageDir,
		Manifest: profileManifest{
			Version:      profileManifestVersion,
			Owner:        profileOwnerMyGo,
			MyGoRoot:     mygoRoot,
			UpdatedAt:    "2026-12-11T00:00:00Z",
			ElectronRoot: filepath.Join(root, "electron"),
		},
	}
	if err := writeJSONAtomic(filepath.Join(mygoRoot, profileJournalName), journal); err != nil {
		t.Fatal(err)
	}
	if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
		t.Fatalf("recover published profile: %v", err)
	}
	manifest, found, err := readProfileManifest(mygoRoot)
	if err != nil || !found || manifest.Owner != profileOwnerMyGo {
		t.Fatalf("recovered manifest = %#v, found=%v, err=%v", manifest, found, err)
	}
	if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left journal behind: %v", err)
	}
	if _, err := os.Lstat(stageDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left stage behind: %v", err)
	}
}

func TestProfileRecoveryRestoresBackupAfterPartialPublish(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	backup := filepath.Join(destination, profilePublishBackup+"fixture")
	attachment := writeProfileTestAttachment(t, backup)
	createProfileTestDatabase(t, filepath.Join(backup, profileDatabaseName), []string{"previous"}, nil)
	createProfileTestDatabase(t, filepath.Join(destination, profileDatabaseName), []string{"partial-new"}, nil)
	stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageDir, profileAttachmentsName), 0o700); err != nil {
		t.Fatal(err)
	}
	journal := profilePublishJournal{
		Version:     profileManifestVersion,
		MyGoRoot:    mygoRoot,
		Destination: destination,
		Stage:       stageDir,
		Backup:      backup,
		Manifest: profileManifest{
			Version:   profileManifestVersion,
			Owner:     profileOwnerMyGo,
			MyGoRoot:  mygoRoot,
			UpdatedAt: "2026-12-11T00:00:00Z",
		},
	}
	if err := writeJSONAtomic(filepath.Join(mygoRoot, profileJournalName), journal); err != nil {
		t.Fatal(err)
	}
	if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
		t.Fatalf("recover partial profile: %v", err)
	}
	assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"previous"})
	assertProfileTestAttachment(t, filepath.Join(destination, filepath.FromSlash(attachment.storageKey)), attachment.content)
	if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left journal behind: %v", err)
	}
	if _, err := os.Lstat(stageDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left stage behind: %v", err)
	}
	if _, err := os.Lstat(backup); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left backup behind: %v", err)
	}
}

func TestProfileRecoveryRestoresDatabaseSetWhenSidecarsAreMissing(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	backup := filepath.Join(destination, profilePublishBackup+"fixture")
	createProfileTestWALSnapshot(t, backup, []string{"previous"})

	expected := make(map[string][]byte)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		expected[suffix] = readProfileTestFile(t, filepath.Join(backup, profileDatabaseName+suffix))
	}
	if err := os.MkdirAll(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, profileDatabaseName), expected[""], 0o600); err != nil {
		t.Fatal(err)
	}
	stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := fingerprintProfileSnapshot(backup)
	if err != nil {
		t.Fatal(err)
	}
	journal := profilePublishJournal{
		Version:                profileManifestVersion,
		MyGoRoot:               mygoRoot,
		Destination:            destination,
		Stage:                  stageDir,
		Backup:                 backup,
		DestinationFingerprint: fingerprint,
		Manifest: profileManifest{
			Version:   profileManifestVersion,
			Owner:     profileOwnerMyGo,
			MyGoRoot:  mygoRoot,
			UpdatedAt: "2026-12-11T00:00:00Z",
		},
	}
	writeProfileTestJournal(t, mygoRoot, journal)

	if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
		t.Fatalf("recover profile with restored database and missing sidecars: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		actual := readProfileTestFile(t, filepath.Join(destination, profileDatabaseName+suffix))
		if !reflect.DeepEqual(actual, expected[suffix]) {
			t.Fatalf("destination database%s does not match the backup", suffix)
		}
	}
	if _, err := os.Lstat(filepath.Join(destination, profileAttachmentsName)); err != nil {
		t.Fatalf("recovery did not restore the attachments root: %v", err)
	}
	assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"previous"})
	assertProfileTestPublicationRemoved(t, mygoRoot, journal)
}

func TestProfileRecoveryKeepsRestoredAttachmentsBeforeJournalRemoval(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	backup := filepath.Join(destination, profilePublishBackup+"fixture")
	attachment := createProfileTestSnapshot(t, backup, []string{"previous"})
	createProfileTestDatabase(t, filepath.Join(destination, profileDatabaseName), []string{"partial-new"}, nil)
	if _, err := copyProfileAttachments(profileAttachmentsPath(backup), profileAttachmentsPath(destination)); err != nil {
		t.Fatalf("restore fixture attachments: %v", err)
	}
	stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageDir, profileAttachmentsName), 0o700); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := fingerprintProfileSnapshot(backup)
	if err != nil {
		t.Fatal(err)
	}
	journal := profilePublishJournal{
		Version:                profileManifestVersion,
		MyGoRoot:               mygoRoot,
		Destination:            destination,
		Stage:                  stageDir,
		Backup:                 backup,
		DestinationFingerprint: fingerprint,
		Manifest: profileManifest{
			Version:   profileManifestVersion,
			Owner:     profileOwnerMyGo,
			MyGoRoot:  mygoRoot,
			UpdatedAt: "2026-12-11T00:00:00Z",
		},
	}
	writeProfileTestJournal(t, mygoRoot, journal)

	attachmentPath := filepath.Join(destination, filepath.FromSlash(attachment.storageKey))
	before, err := os.Stat(attachmentPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
		t.Fatalf("recover profile with restored attachments: %v", err)
	}
	after, err := os.Stat(attachmentPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("recovery replaced attachments that were already restored")
	}
	assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"previous"})
	assertProfileTestAttachment(t, attachmentPath, attachment.content)
	assertProfileTestPublicationRemoved(t, mygoRoot, journal)
}

func TestProfileRecoveryIsIdempotent(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	backup := filepath.Join(destination, profilePublishBackup+"fixture")
	createProfileTestSnapshot(t, destination, []string{"destination"})
	createProfileTestSnapshot(t, backup, []string{"destination"})
	stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	attachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
	destinationFingerprint, err := fingerprintProfileSnapshot(backup)
	if err != nil {
		t.Fatal(err)
	}
	stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	journal := profilePublishJournal{
		Version:                profileManifestVersion,
		MyGoRoot:               mygoRoot,
		Destination:            destination,
		Stage:                  stageDir,
		Backup:                 backup,
		DestinationFingerprint: destinationFingerprint,
		StageFingerprint:       stageFingerprint,
		Manifest: profileManifest{
			Version:   profileManifestVersion,
			Owner:     profileOwnerMyGo,
			MyGoRoot:  mygoRoot,
			UpdatedAt: "2026-12-11T00:00:00Z",
		},
	}
	writeProfileTestJournal(t, mygoRoot, journal)

	for attempt := 0; attempt < 3; attempt++ {
		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover profile attempt %d: %v", attempt+1, err)
		}
	}
	if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
		t.Fatalf("recover profile after completion: %v", err)
	}
	assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"staged"})
	assertProfileTestAttachment(t, filepath.Join(destination, filepath.FromSlash(attachment.storageKey)), attachment.content)
	assertProfileTestPublicationRemoved(t, mygoRoot, journal)
}

func TestProfileRecoveryPreservesDestinationWithoutCompleteReplacement(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	backup := filepath.Join(destination, profilePublishBackup+"fixture")
	attachment := createProfileTestSnapshot(t, destination, []string{"destination"})
	stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	createProfileTestDatabase(t, filepath.Join(stageDir, profileDatabaseName), []string{"staged"}, nil)
	backupAttachment := writeProfileTestAttachment(t, backup)
	journal := profilePublishJournal{
		Version:     profileManifestVersion,
		MyGoRoot:    mygoRoot,
		Destination: destination,
		Stage:       stageDir,
		Backup:      backup,
		Manifest: profileManifest{
			Version:   profileManifestVersion,
			Owner:     profileOwnerMyGo,
			MyGoRoot:  mygoRoot,
			UpdatedAt: "2026-12-11T00:00:00Z",
		},
	}
	writeProfileTestJournal(t, mygoRoot, journal)

	databasePath := filepath.Join(destination, profileDatabaseName)
	attachmentPath := filepath.Join(destination, filepath.FromSlash(attachment.storageKey))
	databaseBefore, err := os.Stat(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	attachmentBefore, err := os.Stat(attachmentPath)
	if err != nil {
		t.Fatal(err)
	}
	err = recoverProfilePublish(context.Background(), mygoRoot)
	if err == nil {
		t.Fatal("recovery succeeded without a complete stage or backup")
	}
	if !strings.Contains(err.Error(), "no complete stage or backup") {
		t.Fatalf("recovery error = %v, want a descriptive incomplete replacement error", err)
	}
	databaseAfter, err := os.Stat(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	attachmentAfter, err := os.Stat(attachmentPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(databaseBefore, databaseAfter) {
		t.Fatal("recovery replaced the destination database")
	}
	if !os.SameFile(attachmentBefore, attachmentAfter) {
		t.Fatal("recovery replaced the destination attachments")
	}
	assertProfileTestValues(t, databasePath, []string{"destination"})
	assertProfileTestAttachment(t, attachmentPath, attachment.content)
	assertProfileTestValues(t, filepath.Join(stageDir, profileDatabaseName), []string{"staged"})
	assertProfileTestAttachment(t, filepath.Join(backup, filepath.FromSlash(backupAttachment.storageKey)), backupAttachment.content)
	if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); err != nil {
		t.Fatalf("recovery removed the journal: %v", err)
	}
}

func TestProfileRecoveryRejectsRollForwardWithIncompleteBackup(t *testing.T) {
	t.Run("missing attachments", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		destinationAttachment := createProfileTestSnapshot(t, destination, []string{"destination"})
		stageDir, err := os.MkdirTemp(root, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		stageAttachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
		backup := filepath.Join(root, profilePublishBackup+"missing-attachments")
		createProfileTestDatabase(t, filepath.Join(backup, profileDatabaseName), []string{"destination"}, nil)
		destinationFingerprint, err := fingerprintProfileSnapshot(destination)
		if err != nil {
			t.Fatal(err)
		}
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:                profileManifestVersion,
			MyGoRoot:               mygoRoot,
			Destination:            destination,
			Stage:                  stageDir,
			Backup:                 backup,
			DestinationFingerprint: destinationFingerprint,
			StageFingerprint:       stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)

		databasePath := filepath.Join(destination, profileDatabaseName)
		attachmentPath := filepath.Join(destination, filepath.FromSlash(destinationAttachment.storageKey))
		databaseBefore, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentBefore, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		err = recoverProfilePublish(context.Background(), mygoRoot)
		if err == nil {
			t.Fatal("recovery rolled forward despite an incomplete backup")
		}
		if !strings.Contains(err.Error(), "profile backup is incomplete") {
			t.Fatalf("recovery error = %v, want a descriptive incomplete backup error", err)
		}
		databaseAfter, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentAfter, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(databaseBefore, databaseAfter) {
			t.Fatal("recovery replaced the destination database")
		}
		if !os.SameFile(attachmentBefore, attachmentAfter) {
			t.Fatal("recovery replaced the destination attachments")
		}
		assertProfileTestValues(t, databasePath, []string{"destination"})
		assertProfileTestAttachment(t, attachmentPath, destinationAttachment.content)
		assertProfileTestValues(t, filepath.Join(stageDir, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(stageDir, filepath.FromSlash(stageAttachment.storageKey)), stageAttachment.content)
		assertProfileTestValues(t, filepath.Join(backup, profileDatabaseName), []string{"destination"})
		if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); err != nil {
			t.Fatalf("recovery removed the journal: %v", err)
		}
		if _, err := os.Lstat(backup); err != nil {
			t.Fatalf("recovery removed the backup: %v", err)
		}
		if _, err := os.Lstat(stageDir); err != nil {
			t.Fatalf("recovery removed the stage: %v", err)
		}
	})

	t.Run("destination fingerprint mismatch", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		destinationAttachment := createProfileTestSnapshot(t, destination, []string{"destination"})
		stageDir, err := os.MkdirTemp(root, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		stageAttachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
		backup := filepath.Join(root, profilePublishBackup+"stale")
		createProfileTestSnapshot(t, backup, []string{"backup"})
		destinationFingerprint, err := fingerprintProfileSnapshot(destination)
		if err != nil {
			t.Fatal(err)
		}
		backupFingerprint, err := fingerprintProfileSnapshot(backup)
		if err != nil {
			t.Fatal(err)
		}
		if backupFingerprint == destinationFingerprint {
			t.Fatal("backup fingerprint unexpectedly matches the destination")
		}
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:                profileManifestVersion,
			MyGoRoot:               mygoRoot,
			Destination:            destination,
			Stage:                  stageDir,
			Backup:                 backup,
			DestinationFingerprint: destinationFingerprint,
			StageFingerprint:       stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)

		databasePath := filepath.Join(destination, profileDatabaseName)
		attachmentPath := filepath.Join(destination, filepath.FromSlash(destinationAttachment.storageKey))
		databaseBefore, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentBefore, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		err = recoverProfilePublish(context.Background(), mygoRoot)
		if err == nil {
			t.Fatal("recovery rolled forward despite a backup fingerprint mismatch")
		}
		if !strings.Contains(err.Error(), "does not match the recorded destination") {
			t.Fatalf("recovery error = %v, want a descriptive fingerprint mismatch error", err)
		}
		databaseAfter, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentAfter, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(databaseBefore, databaseAfter) {
			t.Fatal("recovery replaced the destination database")
		}
		if !os.SameFile(attachmentBefore, attachmentAfter) {
			t.Fatal("recovery replaced the destination attachments")
		}
		assertProfileTestValues(t, databasePath, []string{"destination"})
		assertProfileTestAttachment(t, attachmentPath, destinationAttachment.content)
		assertProfileTestValues(t, filepath.Join(stageDir, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(stageDir, filepath.FromSlash(stageAttachment.storageKey)), stageAttachment.content)
		if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); err != nil {
			t.Fatalf("recovery removed the journal: %v", err)
		}
		if _, err := os.Lstat(backup); err != nil {
			t.Fatalf("recovery removed the backup: %v", err)
		}
		if _, err := os.Lstat(stageDir); err != nil {
			t.Fatalf("recovery removed the stage: %v", err)
		}
	})
}

func TestProfileRecoveryRollsForwardWithoutBackup(t *testing.T) {
	t.Run("destination absent", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		stageDir, err := os.MkdirTemp(root, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		stageAttachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:          profileManifestVersion,
			MyGoRoot:         mygoRoot,
			Destination:      destination,
			Stage:            stageDir,
			StageFingerprint: stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)

		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover profile without a backup: %v", err)
		}
		assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(destination, filepath.FromSlash(stageAttachment.storageKey)), stageAttachment.content)
		assertProfileTestPublicationRemoved(t, mygoRoot, journal)
	})

	t.Run("destination incomplete", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		createProfileTestDatabase(t, filepath.Join(destination, profileDatabaseName), []string{"old"}, nil)
		stageDir, err := os.MkdirTemp(root, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		stageAttachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
		destinationFingerprint, err := fingerprintProfileSnapshot(destination)
		if err != nil {
			t.Fatal(err)
		}
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:                profileManifestVersion,
			MyGoRoot:               mygoRoot,
			Destination:            destination,
			Stage:                  stageDir,
			DestinationFingerprint: destinationFingerprint,
			StageFingerprint:       stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)

		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover profile without a backup and an incomplete destination: %v", err)
		}
		assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(destination, filepath.FromSlash(stageAttachment.storageKey)), stageAttachment.content)
		assertProfileTestPublicationRemoved(t, mygoRoot, journal)
	})
}

func TestProfileRecoveryWithIncompleteBackupIsIdempotent(t *testing.T) {
	root := t.TempDir()
	mygoRoot := filepath.Join(root, "mygo")
	destination := filepath.Join(root, "destination")
	destinationAttachment := createProfileTestSnapshot(t, destination, []string{"destination"})
	stageDir, err := os.MkdirTemp(root, profileStagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	stageAttachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
	backup := filepath.Join(root, profilePublishBackup+"missing-attachments")
	createProfileTestDatabase(t, filepath.Join(backup, profileDatabaseName), []string{"destination"}, nil)
	destinationFingerprint, err := fingerprintProfileSnapshot(destination)
	if err != nil {
		t.Fatal(err)
	}
	stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	journal := profilePublishJournal{
		Version:                profileManifestVersion,
		MyGoRoot:               mygoRoot,
		Destination:            destination,
		Stage:                  stageDir,
		Backup:                 backup,
		DestinationFingerprint: destinationFingerprint,
		StageFingerprint:       stageFingerprint,
		Manifest: profileManifest{
			Version:   profileManifestVersion,
			Owner:     profileOwnerMyGo,
			MyGoRoot:  mygoRoot,
			UpdatedAt: "2026-12-11T00:00:00Z",
		},
	}
	writeProfileTestJournal(t, mygoRoot, journal)

	databasePath := filepath.Join(destination, profileDatabaseName)
	attachmentPath := filepath.Join(destination, filepath.FromSlash(destinationAttachment.storageKey))
	databaseBefore, err := os.Stat(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	attachmentBefore, err := os.Stat(attachmentPath)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		err := recoverProfilePublish(context.Background(), mygoRoot)
		if err == nil {
			t.Fatalf("recovery attempt %d rolled forward despite an incomplete backup", attempt)
		}
		if !strings.Contains(err.Error(), "profile backup is incomplete") {
			t.Fatalf("recovery attempt %d error = %v, want a descriptive incomplete backup error", attempt, err)
		}
		databaseAfter, err := os.Stat(databasePath)
		if err != nil {
			t.Fatalf("stat destination database after attempt %d: %v", attempt, err)
		}
		attachmentAfter, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatalf("stat destination attachment after attempt %d: %v", attempt, err)
		}
		if !os.SameFile(databaseBefore, databaseAfter) {
			t.Fatalf("recovery attempt %d replaced the destination database", attempt)
		}
		if !os.SameFile(attachmentBefore, attachmentAfter) {
			t.Fatalf("recovery attempt %d replaced the destination attachments", attempt)
		}
		assertProfileTestValues(t, databasePath, []string{"destination"})
		assertProfileTestAttachment(t, attachmentPath, destinationAttachment.content)
		assertProfileTestValues(t, filepath.Join(stageDir, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(stageDir, filepath.FromSlash(stageAttachment.storageKey)), stageAttachment.content)
		if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); err != nil {
			t.Fatalf("recovery attempt %d removed the journal: %v", attempt, err)
		}
		if _, err := os.Lstat(backup); err != nil {
			t.Fatalf("recovery attempt %d removed the backup: %v", attempt, err)
		}
		if _, err := os.Lstat(stageDir); err != nil {
			t.Fatalf("recovery attempt %d removed the stage: %v", attempt, err)
		}
	}
}

func TestProfileRecoveryAfterInterruptedPublishSteps(t *testing.T) {
	t.Run("destination backup incomplete", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		backup := filepath.Join(destination, profilePublishBackup+"partial")
		destinationAttachment := createProfileTestSnapshot(t, destination, []string{"destination"})
		stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		stageAttachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
		createProfileTestDatabase(t, filepath.Join(backup, profileDatabaseName), []string{"partial"}, nil)
		destinationFingerprint, err := fingerprintProfileSnapshot(destination)
		if err != nil {
			t.Fatal(err)
		}
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:                profileManifestVersion,
			MyGoRoot:               mygoRoot,
			Destination:            destination,
			Stage:                  stageDir,
			Backup:                 backup,
			DestinationFingerprint: destinationFingerprint,
			StageFingerprint:       stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)
		databasePath := filepath.Join(destination, profileDatabaseName)
		attachmentPath := filepath.Join(destination, filepath.FromSlash(destinationAttachment.storageKey))
		databaseBefore, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentBefore, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		err = recoverProfilePublish(context.Background(), mygoRoot)
		if err == nil {
			t.Fatal("recovery rolled forward despite an incomplete destination backup")
		}
		if !strings.Contains(err.Error(), "profile backup is incomplete") {
			t.Fatalf("recovery error = %v, want a descriptive incomplete backup error", err)
		}
		databaseAfter, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentAfter, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(databaseBefore, databaseAfter) {
			t.Fatal("recovery replaced the destination database")
		}
		if !os.SameFile(attachmentBefore, attachmentAfter) {
			t.Fatal("recovery replaced the destination attachments")
		}
		assertProfileTestValues(t, databasePath, []string{"destination"})
		assertProfileTestAttachment(t, attachmentPath, destinationAttachment.content)
		assertProfileTestValues(t, filepath.Join(stageDir, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(stageDir, filepath.FromSlash(stageAttachment.storageKey)), stageAttachment.content)
		if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); err != nil {
			t.Fatalf("recovery removed the journal: %v", err)
		}
		if _, err := os.Lstat(backup); err != nil {
			t.Fatalf("recovery removed the backup: %v", err)
		}
		if _, err := os.Lstat(stageDir); err != nil {
			t.Fatalf("recovery removed the stage: %v", err)
		}
	})

	t.Run("destination cleared before stage publish", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		if err := os.MkdirAll(destination, 0o700); err != nil {
			t.Fatal(err)
		}
		backup := filepath.Join(destination, profilePublishBackup+"fixture")
		createProfileTestSnapshot(t, backup, []string{"destination"})
		stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		attachment := createProfileTestSnapshot(t, stageDir, []string{"staged"})
		destinationFingerprint, err := fingerprintProfileSnapshot(backup)
		if err != nil {
			t.Fatal(err)
		}
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:                profileManifestVersion,
			MyGoRoot:               mygoRoot,
			Destination:            destination,
			Stage:                  stageDir,
			Backup:                 backup,
			DestinationFingerprint: destinationFingerprint,
			StageFingerprint:       stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)
		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover cleared destination: %v", err)
		}
		assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"staged"})
		assertProfileTestAttachment(t, filepath.Join(destination, filepath.FromSlash(attachment.storageKey)), attachment.content)
		assertProfileTestPublicationRemoved(t, mygoRoot, journal)
		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover cleared destination again: %v", err)
		}
		assertProfileTestValues(t, filepath.Join(destination, profileDatabaseName), []string{"staged"})
	})

	t.Run("stage published before journal removal", func(t *testing.T) {
		root := t.TempDir()
		mygoRoot := filepath.Join(root, "mygo")
		destination := filepath.Join(root, "destination")
		backup := filepath.Join(destination, profilePublishBackup+"fixture")
		attachment := createProfileTestSnapshot(t, destination, []string{"staged"})
		createProfileTestSnapshot(t, backup, []string{"destination"})
		stageDir, err := os.MkdirTemp(destination, profileStagePrefix)
		if err != nil {
			t.Fatal(err)
		}
		if err := copyProfileSnapshot(destination, stageDir); err != nil {
			t.Fatalf("stage published snapshot: %v", err)
		}
		destinationFingerprint, err := fingerprintProfileSnapshot(backup)
		if err != nil {
			t.Fatal(err)
		}
		stageFingerprint, err := fingerprintProfileSnapshot(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		journal := profilePublishJournal{
			Version:                profileManifestVersion,
			MyGoRoot:               mygoRoot,
			Destination:            destination,
			Stage:                  stageDir,
			Backup:                 backup,
			DestinationFingerprint: destinationFingerprint,
			StageFingerprint:       stageFingerprint,
			Manifest: profileManifest{
				Version:   profileManifestVersion,
				Owner:     profileOwnerMyGo,
				MyGoRoot:  mygoRoot,
				UpdatedAt: "2026-12-11T00:00:00Z",
			},
		}
		writeProfileTestJournal(t, mygoRoot, journal)
		databasePath := filepath.Join(destination, profileDatabaseName)
		attachmentPath := filepath.Join(destination, filepath.FromSlash(attachment.storageKey))
		databaseBefore, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentBefore, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover published stage: %v", err)
		}
		databaseAfter, err := os.Stat(databasePath)
		if err != nil {
			t.Fatal(err)
		}
		attachmentAfter, err := os.Stat(attachmentPath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(databaseBefore, databaseAfter) {
			t.Fatal("recovery replaced an already published database")
		}
		if !os.SameFile(attachmentBefore, attachmentAfter) {
			t.Fatal("recovery replaced already published attachments")
		}
		assertProfileTestValues(t, databasePath, []string{"staged"})
		assertProfileTestAttachment(t, attachmentPath, attachment.content)
		assertProfileTestPublicationRemoved(t, mygoRoot, journal)
		if err := recoverProfilePublish(context.Background(), mygoRoot); err != nil {
			t.Fatalf("recover published stage again: %v", err)
		}
		assertProfileTestValues(t, databasePath, []string{"staged"})
	})
}

func createProfileTestDatabase(t *testing.T, path string, values []string, files []profileTestFile) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE fixture (value TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE files (id TEXT PRIMARY KEY, data TEXT NOT NULL, deleted_at TEXT)"); err != nil {
		t.Fatal(err)
	}
	for _, value := range values {
		if _, err := db.Exec("INSERT INTO fixture (value) VALUES (?)", value); err != nil {
			t.Fatal(err)
		}
	}
	for index, file := range files {
		data, err := json.Marshal(map[string]any{
			"storageKey": file.storageKey,
			"byteSize":   len(file.content),
			"sha256":     file.sha256,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO files (id, data, deleted_at) VALUES (?, ?, NULL)", index, string(data)); err != nil {
			t.Fatal(err)
		}
	}
}

func createProfileTestSnapshot(t *testing.T, root string, values []string) profileTestFile {
	t.Helper()
	attachment := writeProfileTestAttachment(t, root)
	createProfileTestDatabase(t, filepath.Join(root, profileDatabaseName), values, []profileTestFile{attachment})
	return attachment
}

func createProfileTestWALSnapshot(t *testing.T, root string, values []string) {
	t.Helper()
	source := filepath.Join(t.TempDir(), profileDatabaseName)
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE fixture (value TEXT NOT NULL)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	for _, value := range values {
		if _, err := db.Exec("INSERT INTO fixture (value) VALUES (?)", value); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(source + suffix)
		if err != nil {
			_ = db.Close()
			t.Fatalf("read WAL snapshot database%s: %v", suffix, err)
		}
		if suffix == "-wal" && len(data) == 0 {
			_ = db.Close()
			t.Fatal("SQLite did not retain a WAL snapshot")
		}
		if err := os.WriteFile(filepath.Join(root, profileDatabaseName+suffix), data, 0o600); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, profileAttachmentsName), 0o700); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeProfileTestJournal(t *testing.T, mygoRoot string, journal profilePublishJournal) {
	t.Helper()
	if err := writeJSONAtomic(filepath.Join(mygoRoot, profileJournalName), journal); err != nil {
		t.Fatal(err)
	}
}

func assertProfileTestPublicationRemoved(t *testing.T, mygoRoot string, journal profilePublishJournal) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(mygoRoot, profileJournalName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left journal behind: %v", err)
	}
	if _, err := os.Lstat(journal.Stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left stage behind: %v", err)
	}
	if journal.Backup != "" {
		if _, err := os.Lstat(journal.Backup); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recovery left backup behind: %v", err)
		}
	}
}

func readProfileTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func writeProfileTestAttachment(t *testing.T, root string) profileTestFile {
	t.Helper()
	content := []byte("profile attachment contents")
	directory := filepath.Join(root, profileAttachmentsName, profileTestDirectory)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, profileTestFileName), content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	return profileTestFile{
		name:       profileTestFileName,
		content:    content,
		storageKey: "attachments/" + profileTestDirectory + "/" + profileTestFileName,
		sha256:     hex.EncodeToString(sum[:]),
	}
}

func appendProfileTestValue(t *testing.T, path, value string) {
	t.Helper()
	if err := insertProfileTestValue(path, value); err != nil {
		t.Fatal(err)
	}
}

func insertProfileTestValue(path, value string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("INSERT INTO fixture (value) VALUES (?)", value)
	return err
}

func assertProfileTestValues(t *testing.T, path string, expected []string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT value FROM fixture ORDER BY rowid")
	if err != nil {
		t.Fatalf("query %s: %v", path, err)
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(values, expected) {
		t.Fatalf("%s values = %#v, want %#v", path, values, expected)
	}
}

func assertProfileTestAttachment(t *testing.T, path string, expected []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read attachment: %v", err)
	}
	if string(data) != string(expected) {
		t.Fatalf("attachment bytes = %q, want %q", data, expected)
	}
}
