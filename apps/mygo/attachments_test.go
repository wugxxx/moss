package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAttachmentRoundTrip(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	id, err := store.beginUpload()
	if err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte{42}, attachmentChunkBytes)
	tail := []byte("end")
	for _, part := range [][]byte{chunk, tail} {
		if err := store.appendUpload(id, base64.StdEncoding.EncodeToString(part)); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := store.finishUpload(id, "notes.TXT", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if stored.SHA256 != fmt.Sprintf("%x", sha256.Sum256(append(chunk, tail...))) ||
		stored.ByteSize != int64(len(chunk)+len(tail)) {
		t.Fatalf("incorrect attachment metadata: %+v", stored)
	}
	copied, err := store.copy(stored.StorageKey, stored.ContentType)
	if err != nil {
		t.Fatal(err)
	}
	if copied.SHA256 != stored.SHA256 || copied.StorageKey == stored.StorageKey {
		t.Fatalf("incorrect copy metadata: %+v", copied)
	}
	got, err := store.read(copied.StorageKey, int64(len(chunk)))
	if err != nil || got != base64.StdEncoding.EncodeToString(tail) {
		t.Fatalf("read tail: %q, %v", got, err)
	}
	if _, err := store.read("../outside", 0); err == nil {
		t.Fatal("invalid storage key accepted")
	}
	if count, err := store.cleanupChecked([]string{copied.StorageKey}); err != nil || count != 1 {
		t.Fatalf("cleanup removed %d: %v", count, err)
	}
	if _, err := store.read(stored.StorageKey, 0); err == nil {
		t.Fatal("unreferenced original survived cleanup")
	}
	if err := store.remove(copied.StorageKey); err != nil {
		t.Fatal(err)
	}
}

func TestAttachmentRejectsOversizedChunk(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	id, err := store.beginUpload()
	if err != nil {
		t.Fatal(err)
	}
	defer store.abortUpload(id)

	chunk := bytes.Repeat([]byte{1}, attachmentChunkBytes+3)
	encoded := base64.StdEncoding.EncodeToString(chunk)
	if len(encoded) <= base64.StdEncoding.EncodedLen(attachmentChunkBytes) {
		t.Fatalf("test chunk encoded length %d does not exceed %d", len(encoded), base64.StdEncoding.EncodedLen(attachmentChunkBytes))
	}
	if err := store.appendUpload(id, encoded); err == nil {
		t.Fatal("appendUpload accepted an oversized chunk")
	}
}

func TestAttachmentRejectsCumulativeUploadOverLimit(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	id, err := store.beginUpload()
	if err != nil {
		t.Fatal(err)
	}
	defer store.abortUpload(id)

	path := filepath.Join(store.root.Name(), id, ".upload")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxAttachmentBytes); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.appendUpload(id, base64.StdEncoding.EncodeToString([]byte("x"))); err == nil {
		t.Fatal("appendUpload accepted bytes beyond the attachment limit")
	}
}

func TestAttachmentPreviewLimitAndChunkedReads(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	content := bytes.Repeat([]byte{7}, 2*attachmentChunkBytes+7)
	stored := uploadAttachmentForTest(t, store, "preview.bin", content)

	for _, check := range []struct {
		offset int64
		size   int
	}{
		{0, attachmentChunkBytes},
		{attachmentChunkBytes, attachmentChunkBytes},
		{2 * attachmentChunkBytes, 7},
	} {
		encoded, err := store.read(stored.StorageKey, check.offset)
		if err != nil {
			t.Fatalf("read offset %d: %v", check.offset, err)
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("decode offset %d: %v", check.offset, err)
		}
		if len(decoded) != check.size {
			t.Fatalf("read offset %d returned %d bytes, want %d", check.offset, len(decoded), check.size)
		}
	}

	relative, err := attachmentPath(stored.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.root.Name(), relative)
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxPreviewBytes); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	encoded, err := store.read(stored.StorageKey, maxPreviewBytes-attachmentChunkBytes)
	if err != nil {
		_ = file.Close()
		t.Fatalf("read at the preview limit: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(decoded) != attachmentChunkBytes {
		_ = file.Close()
		t.Fatalf("preview-limit read returned %d bytes: %v", len(decoded), err)
	}
	if err := file.Truncate(maxPreviewBytes + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.read(stored.StorageKey, 0); err == nil {
		t.Fatal("read accepted a file beyond the preview limit")
	}
}

func TestAttachmentCopyRejectsSourceOverLimit(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	stored := uploadAttachmentForTest(t, store, "oversized.bin", []byte("x"))
	relative, err := attachmentPath(stored.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.root.Name(), relative)
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxAttachmentBytes + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.copy(stored.StorageKey, stored.ContentType); err == nil {
		t.Fatal("copy accepted a source beyond the attachment limit")
	}
}

func TestAttachmentRejectsEmptyUpload(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	id, err := store.beginUpload()
	if err != nil {
		t.Fatal(err)
	}
	defer store.abortUpload(id)
	if err := store.appendUpload(id, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.finishUpload(id, "empty.txt", "text/plain"); err == nil {
		t.Fatal("finishUpload accepted an empty file")
	}
}

func TestAttachmentRejectsInvalidFileNames(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	for _, name := range []string{
		"",
		".",
		"..",
		strings.Repeat("a", 256),
		"\x01\x02",
	} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			id, err := store.beginUpload()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.finishUpload(id, name, "text/plain"); err == nil {
				t.Fatalf("finishUpload accepted invalid file name %q", name)
			}
			if err := store.abortUpload(id); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func uploadAttachmentForTest(t *testing.T, store *AttachmentStore, name string, data []byte) StoredAttachment {
	t.Helper()
	id, err := store.beginUpload()
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(data); offset += attachmentChunkBytes {
		end := min(offset+attachmentChunkBytes, len(data))
		if err := store.appendUpload(id, base64.StdEncoding.EncodeToString(data[offset:end])); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := store.finishUpload(id, name, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func TestAttachmentCleanupKeepsReferencedDirectories(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	keep := uploadAttachmentForTest(t, store, "keep.txt", []byte("keep"))
	remove := uploadAttachmentForTest(t, store, "remove.txt", []byte("remove"))

	count, err := store.cleanupChecked([]string{keep.StorageKey})
	if err != nil || count != 1 {
		t.Fatalf("cleanup removed %d: %v", count, err)
	}
	if _, err := store.read(keep.StorageKey, 0); err != nil {
		t.Fatalf("referenced attachment was removed: %v", err)
	}
	if _, err := store.read(remove.StorageKey, 0); err == nil {
		t.Fatal("unreferenced attachment survived cleanup")
	}
}

func TestAttachmentCleanupSkipsActiveUploads(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	active, err := store.beginUpload()
	if err != nil {
		t.Fatal(err)
	}
	remove := uploadAttachmentForTest(t, store, "remove.txt", []byte("remove"))

	count, err := store.cleanupChecked(nil)
	if err != nil || count != 1 {
		t.Fatalf("cleanup removed %d: %v", count, err)
	}
	if _, err := store.root.Lstat(active); err != nil {
		t.Fatalf("active upload directory was removed: %v", err)
	}
	if _, err := store.read(remove.StorageKey, 0); err == nil {
		t.Fatal("unreferenced attachment survived cleanup")
	}
}

func TestAttachmentCleanupIgnoresInvalidKeys(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	stored := uploadAttachmentForTest(t, store, "remove.txt", []byte("remove"))
	directory := strings.Split(stored.StorageKey, "/")[1]

	count, err := store.cleanupChecked([]string{"../outside", "attachments/" + directory + "/not-a-file", "attachments/not-a-directory/file"})
	if err != nil || count != 1 {
		t.Fatalf("cleanup removed %d: %v", count, err)
	}
	if _, err := store.read(stored.StorageKey, 0); err == nil {
		t.Fatal("invalid key kept an attachment directory")
	}
}

func TestAttachmentCleanupRejectsTooManyKeys(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	stored := uploadAttachmentForTest(t, store, "keep.txt", []byte("keep"))
	keys := make([]string, maxCleanupKeys+1)
	for i := range keys {
		keys[i] = "invalid"
	}

	if _, err := store.cleanupChecked(keys); err == nil {
		t.Fatal("cleanup accepted too many keys")
	}
	if _, err := store.read(stored.StorageKey, 0); err != nil {
		t.Fatalf("cleanup deleted attachments after rejecting its keys: %v", err)
	}
}

func TestAttachmentCleanupRejectsOversizedKeys(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()

	if _, err := store.cleanupChecked([]string{strings.Repeat("a", maxCleanupKeyLength+1)}); err == nil {
		t.Fatal("cleanup accepted an oversized key")
	}
}

func TestAttachmentExportsRequireCaller(t *testing.T) {
	store, err := openAttachmentStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.root.Close()
	ctx := context.Background()
	checks := []struct {
		name string
		call func() error
	}{
		{"BeginUpload", func() error { _, err := store.BeginUpload(ctx); return err }},
		{"AppendUpload", func() error { return store.AppendUpload(ctx, "id", "") }},
		{"FinishUpload", func() error { _, err := store.FinishUpload(ctx, "id", "name.txt", "text/plain"); return err }},
		{"AbortUpload", func() error { return store.AbortUpload(ctx, "id") }},
		{"Read", func() error {
			_, err := store.Read(ctx, "attachments/00000000-0000-4000-8000-000000000000/file", 0)
			return err
		}},
		{"Copy", func() error {
			_, err := store.Copy(ctx, "attachments/00000000-0000-4000-8000-000000000000/file", "text/plain")
			return err
		}},
		{"Open", func() error { return store.Open(ctx, "attachments/00000000-0000-4000-8000-000000000000/file") }},
		{"Reveal", func() error { return store.Reveal(ctx, "attachments/00000000-0000-4000-8000-000000000000/file") }},
		{"Remove", func() error { return store.Remove(ctx, "attachments/00000000-0000-4000-8000-000000000000/file") }},
		{"Cleanup", func() error { _, err := store.Cleanup(ctx, nil); return err }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.call(); err == nil {
				t.Fatal("exported attachment method accepted a call without a page")
			}
		})
	}
}
