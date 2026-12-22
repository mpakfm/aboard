//go:build !windows

// Package filelock serializes local clients and daemons using an open file.
package filelock

import (
	"os"
	"syscall"
)

// Lock takes an exclusive lock until Unlock or close.
func Lock(f *os.File, nonblocking bool) error {
	flags := syscall.LOCK_EX
	if nonblocking {
		flags |= syscall.LOCK_NB
	}
	return syscall.Flock(int(f.Fd()), flags) //nolint:gosec // a file descriptor fits an int
}

// Unlock releases the exclusive lock held by f.
func Unlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // a file descriptor fits an int
}
