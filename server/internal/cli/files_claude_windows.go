package cli

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

// pinClaudeSettingsDir keeps each checked component from being renamed while
// settings are read or changed. It allows standard user-profile ACLs and checks
// the leaf against writes by other accounts before using a temporary file there.
func pinClaudeSettingsDir(dir string, create bool) (func(), error) {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || len(filepath.VolumeName(dir)) != 2 || len(dir) <= 3 || strings.Contains(dir[2:], ":") {
		return nil, errors.New("the Claude Code settings path must be absolute and on a local drive")
	}
	volume, err := windows.UTF16PtrFromString(dir[:3])
	if err != nil {
		return nil, err
	}
	switch windows.GetDriveType(volume) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
	default:
		return nil, errors.New("the Claude Code settings must be on a local drive")
	}
	var flags uint32
	if err := windows.GetVolumeInformation(volume, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return nil, err
	}
	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return nil, errors.New("the Claude Code settings drive must support file access control lists")
	}
	var handles []windows.Handle
	release := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = windows.CloseHandle(handles[i])
		}
	}
	current := dir[:3]
	for _, part := range strings.Split(dir[3:], `\`) {
		if !filepath.IsLocal(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			release()
			return nil, errors.New("invalid Claude Code settings directory")
		}
		current = filepath.Join(current, part)
		h, err := openClaudeSettingsHandle(current, true)
		if create && errors.Is(err, os.ErrNotExist) {
			if err = privatefs.EnsureDir(current); err == nil {
				h, err = openClaudeSettingsHandle(current, true)
			}
		}
		if err != nil {
			release()
			return nil, err
		}
		handles = append(handles, h)
	}
	if err := checkClaudeSettingsACL(handles[len(handles)-1]); err != nil {
		release()
		return nil, &os.PathError{Op: "verify Claude Code settings directory", Path: dir, Err: err}
	}
	return release, nil
}

func openClaudeSettingsHandle(path string, directory bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return 0, err
	}
	access := uint32(windows.GENERIC_READ)
	share := uint32(windows.FILE_SHARE_READ)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		access = windows.FILE_LIST_DIRECTORY | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL
		share |= windows.FILE_SHARE_WRITE
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, &os.PathError{Op: "open Claude Code settings path", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err == nil &&
		(info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
			(!directory && info.NumberOfLinks != 1)) {
		err = errors.New("the Claude Code settings path must not be a link or an unexpected file type")
	}
	if err != nil {
		_ = windows.CloseHandle(h)
		return 0, &os.PathError{Op: "verify Claude Code settings path", Path: path, Err: err}
	}
	return h, nil
}

func checkClaudeSettingsACL(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("the Claude Code settings have no verified owner")
	}
	userOwns := owner.Equals(user.User.Sid)
	adminOwns := owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) && token.IsElevated()
	if !userOwns && !adminOwns {
		return errors.New("the Claude Code settings must be owned by the current account")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return errors.New("the Claude Code settings must have an access control list")
	}
	// Other accounts may already have read access to a project, but must be unable
	// to replace settings or change their access control while Aboard works.
	const fileDeleteChild = 0x40
	const writeAccess = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
		windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | fileDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			if ace.Mask&writeAccess == 0 {
				continue
			}
			// GetAce stores the variable-length SID inline following this field.
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // Layout documented by ACCESS_ALLOWED_ACE.
			if sid.Equals(user.User.Sid) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
				(sid.IsWellKnown(windows.WinCreatorOwnerSid) && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0) {
				continue
			}
		}
		return errors.New("the Claude Code settings are writable by another account or have unsupported access rules")
	}
	return nil
}

func readPinnedClaudeSettings(path string) ([]byte, error) {
	h, err := openClaudeSettingsHandle(path, false)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer func() { _ = f.Close() }()
	if err := checkClaudeSettingsACL(h); err != nil {
		return nil, &os.PathError{Op: "verify Claude Code settings", Path: path, Err: err}
	}
	return io.ReadAll(f)
}

func readClaudeSettings(path string) ([]byte, error) {
	release, err := pinClaudeSettingsDir(filepath.Dir(path), false)
	if err != nil {
		return nil, err
	}
	defer release()
	return readPinnedClaudeSettings(path)
}

// writeClaudeSettings stages bytes in a file accessible only to the current user.
// ReplaceFileW retains the existing Windows file DACL, and the zero flags make
// failure to retain ACLs an error. Publish creates new settings only if still absent.
func writeClaudeSettings(path string, data, original []byte, action string) error {
	dir := filepath.Dir(path)
	release, err := pinClaudeSettingsDir(dir, action == actionCreate)
	if err != nil {
		return err
	}
	defer release()
	old, err := readPinnedClaudeSettings(path)
	if err != nil && (action != actionCreate || !errors.Is(err, os.ErrNotExist)) {
		return err
	}
	if action == actionCreate && err == nil || action != actionCreate && !bytes.Equal(old, original) {
		return fmt.Errorf("the Claude Code settings at %s changed before writing; run the command again", path)
	}
	if action == actionDelete {
		return os.Remove(filepath.Clean(path))
	}
	tmp, err := createClaudeSettingsTemp(dir)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(data)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	if action == actionCreate {
		return privatefs.Publish(tmp.Name(), path)
	}
	return replaceClaudeSettings(tmp.Name(), path)
}

func createClaudeSettingsTemp(dir string) (*os.File, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() + "D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	path := filepath.Join(dir, ".aboard-settings-"+rand.Text()+".tmp")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create temporary Claude Code settings file", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

var replaceClaudeSettingsFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

func replaceClaudeSettings(temp, target string) error {
	dest, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	src, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	status, _, err := replaceClaudeSettingsFile.Call(uintptr(unsafe.Pointer(dest)), uintptr(unsafe.Pointer(src)), 0, 0, 0, 0) //nolint:gosec // ReplaceFileW takes pointers to the UTF-16 paths for this call.
	if status == 0 {
		return &os.LinkError{Op: "replace Claude Code settings preserving permissions", Old: temp, New: target, Err: err}
	}
	return nil
}
