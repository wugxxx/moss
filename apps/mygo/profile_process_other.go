//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package main

func profileProcessAlive(_ int) (bool, error) {
	return false, nil
}
