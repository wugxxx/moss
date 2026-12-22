package main

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

var (
	profileLocksMu sync.Mutex
	profileLocks   = make(map[string]struct{})
)

type profileLock struct {
	file    *os.File
	release func() error
}

func acquireProfileLock(path string) (*profileLock, error) {
	if !reserveProfileLock(path) {
		return nil, ErrProfileInUse
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		releaseProfileLock(path)
		return nil, fmt.Errorf("open MyGo profile lock: %w", err)
	}
	release, err := lockProfileFile(file)
	if err != nil {
		_ = file.Close()
		releaseProfileLock(path)
		return nil, err
	}
	lock := &profileLock{
		file: file,
		release: func() error {
			releaseErr := release()
			releaseProfileLock(path)
			return releaseErr
		},
	}
	if err := file.Truncate(0); err == nil {
		_, _ = fmt.Fprintf(file, "pid=%d\nsince=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
		_ = file.Sync()
	}
	return lock, nil
}

func (l *profileLock) Close() error {
	if l == nil {
		return nil
	}
	var closeErr error
	if l.release != nil {
		closeErr = errors.Join(closeErr, l.release())
		l.release = nil
	}
	if l.file != nil {
		closeErr = errors.Join(closeErr, l.file.Close())
		l.file = nil
	}
	return closeErr
}

func reserveProfileLock(path string) bool {
	profileLocksMu.Lock()
	defer profileLocksMu.Unlock()
	if _, exists := profileLocks[path]; exists {
		return false
	}
	profileLocks[path] = struct{}{}
	return true
}

func releaseProfileLock(path string) {
	profileLocksMu.Lock()
	delete(profileLocks, path)
	profileLocksMu.Unlock()
}
