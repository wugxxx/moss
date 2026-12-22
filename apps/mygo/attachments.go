package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

const maxAttachmentBytes = 250 * 1024 * 1024
const maxPreviewBytes = 25 * 1024 * 1024
const attachmentChunkBytes = 256 * 1024
const maxCleanupKeys = 100000
const maxCleanupKeyLength = 256
const maxCleanupKeyBytes = 16 * 1024 * 1024

var (
	attachmentKey       = regexp.MustCompile("(?i)^attachments/([a-f0-9-]{36})/([a-f0-9]{8}-[a-f0-9]{4}-[1-5][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}(?:\\.[a-z0-9]{1,16})?)$")
	attachmentDirectory = regexp.MustCompile("(?i)^[a-f0-9-]{36}$")
	attachmentExtension = regexp.MustCompile("^\\.[a-z0-9]{1,16}$")
	contentTypePattern  = regexp.MustCompile("^[a-z0-9][a-z0-9!#$&^_.+*-]*/[a-z0-9][a-z0-9!#$&^_.+*-]*(?:[ \\t]*;[ \\t]*[a-z0-9_-]+=[^;\\r\\n]+)*$")
)

type StoredAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	ByteSize    int64  `json:"byteSize"`
	SHA256      string `json:"sha256"`
	StorageKey  string `json:"storageKey"`
}

type AttachmentStore struct {
	root   *os.Root
	mu     sync.Mutex
	active map[string]struct{}
}

func openAttachmentStore(path string) (*AttachmentStore, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &AttachmentStore{root: root, active: make(map[string]struct{})}, nil
}

func (s *AttachmentStore) validateCaller(ctx context.Context) error {
	if appCallerPage(ctx) == nil {
		return errors.New("attachment request requires a Moss page")
	}
	return nil
}

func attachmentUUID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func attachmentPath(key string) (string, error) {
	parts := attachmentKey.FindStringSubmatch(key)
	if parts == nil {
		return "", errors.New("invalid attachment storage key")
	}
	return filepath.Join(parts[1], parts[2]), nil
}

func attachmentMime(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if !contentTypePattern.MatchString(value) {
		return "application/octet-stream"
	}
	return value
}

func (s *AttachmentStore) BeginUpload(ctx context.Context) (string, error) {
	if err := s.validateCaller(ctx); err != nil {
		return "", err
	}
	return s.beginUpload()
}

func (s *AttachmentStore) beginUpload() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := attachmentUUID()
	if err := s.root.Mkdir(id, 0o700); err != nil {
		return "", err
	}
	s.active[id] = struct{}{}
	return id, nil
}

func (s *AttachmentStore) AppendUpload(ctx context.Context, id, encoded string) error {
	if err := s.validateCaller(ctx); err != nil {
		return err
	}
	return s.appendUpload(id, encoded)
}

func (s *AttachmentStore) appendUpload(id, encoded string) error {
	if len(encoded) > base64.StdEncoding.EncodedLen(attachmentChunkBytes) {
		return errors.New("attachment chunk is too large")
	}
	chunk, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[id]; !ok {
		return errors.New("unknown attachment upload")
	}
	file, err := s.root.OpenFile(filepath.Join(id, ".upload"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if info.Size()+int64(len(chunk)) > maxAttachmentBytes {
		return errors.Join(errors.New("attachment exceeds 250 MB"), file.Close())
	}
	_, err = file.Write(chunk)
	return errors.Join(err, file.Close())
}

func (s *AttachmentStore) FinishUpload(ctx context.Context, id, name, contentType string) (StoredAttachment, error) {
	if err := s.validateCaller(ctx); err != nil {
		return StoredAttachment{}, err
	}
	return s.finishUpload(id, name, contentType)
}

func (s *AttachmentStore) finishUpload(id, name, contentType string) (StoredAttachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[id]; !ok {
		return StoredAttachment{}, errors.New("unknown attachment upload")
	}
	name = filepath.Base(name)
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r <= unicode.MaxASCII && unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." || name == string(filepath.Separator) || len(name) > 255 || !utf8.ValidString(name) {
		return StoredAttachment{}, errors.New("invalid attachment file name")
	}
	temporary := filepath.Join(id, ".upload")
	file, err := s.root.OpenFile(temporary, os.O_RDWR, 0)
	if err != nil {
		return StoredAttachment{}, err
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, maxAttachmentBytes+1))
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return StoredAttachment{}, err
	}
	if size == 0 || size > maxAttachmentBytes {
		return StoredAttachment{}, errors.New("attachment size is outside allowed bounds")
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !attachmentExtension.MatchString(ext) {
		ext = ""
	}
	filename := attachmentUUID() + ext
	if err := s.root.Rename(temporary, filepath.Join(id, filename)); err != nil {
		return StoredAttachment{}, err
	}
	delete(s.active, id)
	return StoredAttachment{name, attachmentMime(contentType), size, hex.EncodeToString(hash.Sum(nil)), "attachments/" + id + "/" + filename}, nil
}

func (s *AttachmentStore) AbortUpload(ctx context.Context, id string) error {
	if err := s.validateCaller(ctx); err != nil {
		return err
	}
	return s.abortUpload(id)
}

func (s *AttachmentStore) abortUpload(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[id]; !ok {
		return nil
	}
	if err := s.root.RemoveAll(id); err != nil {
		return err
	}
	delete(s.active, id)
	return nil
}

func (s *AttachmentStore) Read(ctx context.Context, key string, offset int64) (string, error) {
	if err := s.validateCaller(ctx); err != nil {
		return "", err
	}
	return s.read(key, offset)
}

func (s *AttachmentStore) read(key string, offset int64) (string, error) {
	path, err := attachmentPath(key)
	if err != nil {
		return "", err
	}
	file, err := s.root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxPreviewBytes || offset < 0 || offset > info.Size() {
		return "", errors.New("invalid attachment preview")
	}
	size := min(int64(attachmentChunkBytes), info.Size()-offset)
	chunk := make([]byte, size)
	_, err = file.ReadAt(chunk, offset)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(chunk), nil
}

func (s *AttachmentStore) Copy(ctx context.Context, key, contentType string) (StoredAttachment, error) {
	if err := s.validateCaller(ctx); err != nil {
		return StoredAttachment{}, err
	}
	return s.copy(key, contentType)
}

func (s *AttachmentStore) copy(key, contentType string) (StoredAttachment, error) {
	path, err := attachmentPath(key)
	if err != nil {
		return StoredAttachment{}, err
	}
	source, err := s.root.Open(path)
	if err != nil {
		return StoredAttachment{}, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return StoredAttachment{}, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxAttachmentBytes {
		return StoredAttachment{}, errors.New("invalid attachment source")
	}
	id, err := s.beginUpload()
	if err != nil {
		return StoredAttachment{}, err
	}
	defer s.abortUpload(id)
	target, err := s.root.OpenFile(filepath.Join(id, ".upload"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return StoredAttachment{}, err
	}
	_, err = io.Copy(target, io.LimitReader(source, maxAttachmentBytes+1))
	if err = errors.Join(err, target.Close()); err != nil {
		return StoredAttachment{}, err
	}
	return s.finishUpload(id, filepath.Base(path), contentType)
}

func (s *AttachmentStore) systemPath(key string) (string, error) {
	path, err := attachmentPath(key)
	if err != nil {
		return "", err
	}
	for _, part := range []string{filepath.Dir(path), path} {
		info, err := s.root.Lstat(part)
		if err != nil {
			return "", err
		}
		if (part == path && !info.Mode().IsRegular()) || (part != path && !info.IsDir()) {
			return "", errors.New("invalid stored attachment")
		}
	}
	return filepath.Join(s.root.Name(), path), nil
}

func (s *AttachmentStore) Open(ctx context.Context, key string) error {
	if err := s.validateCaller(ctx); err != nil {
		return err
	}
	return s.open(key)
}

func (s *AttachmentStore) open(key string) error {
	path, err := s.systemPath(key)
	if err != nil {
		return err
	}
	return mygo.Shell.OpenPath(path)
}

func (s *AttachmentStore) Reveal(ctx context.Context, key string) error {
	if err := s.validateCaller(ctx); err != nil {
		return err
	}
	return s.reveal(key)
}

func (s *AttachmentStore) reveal(key string) error {
	path, err := s.systemPath(key)
	if err != nil {
		return err
	}
	mygo.Shell.ShowItemInFolder(path)
	return nil
}

func (s *AttachmentStore) Remove(ctx context.Context, key string) error {
	if err := s.validateCaller(ctx); err != nil {
		return err
	}
	return s.remove(key)
}

func (s *AttachmentStore) remove(key string) error {
	path, err := attachmentPath(key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Dir(path)
	if _, ok := s.active[dir]; ok {
		return errors.New("attachment upload is in progress")
	}
	if err := s.root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.root.RemoveAll(dir)
}

func validateCleanupKeys(keys []string) error {
	if len(keys) > maxCleanupKeys {
		return errors.New("too many attachment storage keys")
	}
	total := 0
	for _, key := range keys {
		if len(key) > maxCleanupKeyLength {
			return errors.New("attachment storage key is too long")
		}
		total += len(key)
		if total > maxCleanupKeyBytes {
			return errors.New("attachment storage keys are too large")
		}
	}
	return nil
}

func (s *AttachmentStore) Cleanup(ctx context.Context, keys []string) (int, error) {
	if err := s.validateCaller(ctx); err != nil {
		return 0, err
	}
	return s.cleanupChecked(keys)
}

func (s *AttachmentStore) cleanupChecked(keys []string) (int, error) {
	if err := validateCleanupKeys(keys); err != nil {
		return 0, err
	}
	return s.cleanup(keys)
}

func (s *AttachmentStore) cleanup(keys []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if path, err := attachmentPath(key); err == nil {
			keep[filepath.Dir(path)] = struct{}{}
		}
	}
	dir, err := s.root.Open(".")
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		_, referenced := keep[name]
		_, uploading := s.active[name]
		if referenced || uploading || !entry.IsDir() || !attachmentDirectory.MatchString(name) {
			continue
		}
		if err := s.root.RemoveAll(name); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
