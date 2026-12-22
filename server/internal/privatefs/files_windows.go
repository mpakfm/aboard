package privatefs

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Owned is also used for an executable. It need not have an owner-only DACL.
func Owned(path string, _ os.FileInfo) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	sid, err := userSID()
	return err == nil && tokenOwns(owner, sid)
}

// Private checks whether other users are denied access.
func Private(path string, info os.FileInfo) bool {
	if info.IsDir() {
		return CheckDir(path) == nil
	}
	return info.Mode().IsRegular() && CheckFile(path) == nil
}

// OpenNoFollow opens an existing proof for reading or a lock file for locking.
// Never open a reparse target, even when the file changed since the path check.
func OpenNoFollow(path string, flags int, _ os.FileMode) (*os.File, error) {
	if err := CheckDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	access, creation := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	switch flags {
	case os.O_RDONLY:
	case os.O_CREATE | os.O_RDWR:
		access |= windows.GENERIC_WRITE
		creation = windows.OPEN_ALWAYS
	default:
		return nil, errors.New("unsupported private file open flags")
	}
	h, err := windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, creation, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open private file", Path: path, Err: err}
	}
	if err := checkHandle(h, false); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// Replace publishes a flushed file. MoveFileEx writes the rename through,
// Windows has no equivalent of fsync on an opened directory.
func Replace(name, path string) error {
	return move(name, path, windows.MOVEFILE_REPLACE_EXISTING)
}

// Publish creates the target once without creating a second link to a
// credential or a blob. An existing destination is never replaced.
func Publish(name, path string) error { return move(name, path, 0) }

func move(name, path string, flags uint32) error {
	src, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	dest, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err = windows.MoveFileEx(src, dest, flags|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "replace", Old: name, New: path, Err: err}
	}
	return nil
}

// SyncDir flushes metadata for entries in dir on systems with directory sync.
func SyncDir(string) error { return nil }

// SyncOpenDir is unnecessary after a write-through rename on Windows.
func SyncOpenDir(*os.File) error { return nil }
