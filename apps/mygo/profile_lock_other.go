//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package main

import (
	"errors"
	"os"
)

func lockProfileFile(_ *os.File) (func() error, error) {
	return nil, errors.New("MyGo profile locking is unsupported on this platform")
}
