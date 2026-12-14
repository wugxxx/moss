//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func lockProfileFile(file *os.File) (func() error, error) {
	overlapped := new(windows.Overlapped)
	handle := windows.Handle(file.Fd())
	err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, overlapped)
	if err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil, ErrProfileInUse
		}
		return nil, fmt.Errorf("lock MyGo profile: %w", err)
	}
	return func() error {
		if err := windows.UnlockFileEx(handle, 0, 1, 0, overlapped); err != nil {
			return fmt.Errorf("unlock MyGo profile: %w", err)
		}
		return nil
	}, nil
}
