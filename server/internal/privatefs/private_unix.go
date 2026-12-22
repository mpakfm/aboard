//go:build !windows

// Package privatefs checks the operating system's protection of local state.
package privatefs

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// EnsureDir creates missing directories with owner-only permissions.
func EnsureDir(path string) error { return os.MkdirAll(path, 0o700) }

// Owned checks whether the file belongs to this user.
func Owned(_ string, info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(st.Uid) == int64(os.Getuid())
}

// Private checks whether other users are denied access.
func Private(_ string, info os.FileInfo) bool { return info.Mode().Perm()&0o077 == 0 }

// CheckOpenFile checks the owner, type and permissions of an open private file.
func CheckOpenFile(f *os.File, info os.FileInfo) error {
	if !info.Mode().IsRegular() || !Private(f.Name(), info) || !Owned(f.Name(), info) {
		return fmt.Errorf("%s is not a private regular file", f.Name())
	}
	return nil
}

// OpenNoFollow prevents following a final symlink while opening a file.
func OpenNoFollow(path string, flags int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(filepath.Clean(path), flags|syscall.O_NOFOLLOW, perm)
}

// Replace publishes a completed temporary file at the destination.
func Replace(name, path string) error { return os.Rename(name, path) }

// SyncDir flushes metadata for entries in dir on systems with directory sync.
func SyncDir(dir string) error {
	d, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// SyncOpenDir syncs an already opened directory where supported.
func SyncOpenDir(dir *os.File) error { return dir.Sync() }

// Publish atomically adds a destination only when it does not exist.
func Publish(name, path string) error { return os.Link(name, path) }
