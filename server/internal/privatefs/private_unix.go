//go:build !windows

// Package privatefs checks the operating system's protection of local state.
package privatefs

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func EnsureDir(path string) error { return os.MkdirAll(path, 0o700) }

func Owned(_ string, info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(st.Uid) == int64(os.Getuid())
}

func Private(_ string, info os.FileInfo) bool { return info.Mode().Perm()&0o077 == 0 }

func CheckOpenFile(f *os.File, info os.FileInfo) error {
	if !info.Mode().IsRegular() || !Private(f.Name(), info) || !Owned(f.Name(), info) {
		return fmt.Errorf("%s is not a private regular file", f.Name())
	}
	return nil
}

func OpenNoFollow(path string, flags int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(filepath.Clean(path), flags|syscall.O_NOFOLLOW, perm)
}

func Replace(name, path string) error { return os.Rename(name, path) }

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

func SyncOpenDir(dir *os.File) error { return dir.Sync() }

func Publish(name, path string) error { return os.Link(name, path) }
