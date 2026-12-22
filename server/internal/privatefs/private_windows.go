// Package privatefs checks the operating system's protection of local state.
package privatefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func userSID() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

// Use a protected, inheritable DACL at creation, before SQLite or a hook can
// write anything. Never change the permissions of an existing directory.
func privateAttrs() (*windows.SecurityAttributes, error) {
	sid, err := userSID()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;OICI;FA;;;" + sid.String() + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

// Check the drive before touching any path component. UNC, device paths,
// alternate streams and network drives cannot be local state directories.
func localPath(path string) (string, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || len(path) <= 3 || strings.Contains(path[2:], ":") {
		return "", fmt.Errorf("private state needs an absolute local path: %s", path)
	}
	for _, part := range strings.Split(path[3:], `\`) {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || !filepath.IsLocal(part) {
			return "", fmt.Errorf("invalid private path: %s", path)
		}
	}
	drive, err := windows.UTF16PtrFromString(path[:3])
	if err != nil {
		return "", err
	}
	switch windows.GetDriveType(drive) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
	default:
		return "", fmt.Errorf("private state needs a local drive: %s", path[:3])
	}
	var flags uint32
	if err := windows.GetVolumeInformation(drive, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return "", err
	}
	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return "", errors.New("private state needs file access control lists")
	}
	return path, nil
}

func walk(path string, create bool) error {
	path, err := localPath(path)
	if err != nil {
		return err
	}
	current := path[:3]
	for _, part := range strings.Split(path[3:], `\`) {
		current = filepath.Join(current, part)
		ptr, err := windows.UTF16PtrFromString(current)
		if err != nil {
			return err
		}
		attr, err := windows.GetFileAttributes(ptr)
		if create && errors.Is(err, os.ErrNotExist) {
			sa, e := privateAttrs()
			if e != nil {
				return e
			}
			if e = windows.CreateDirectory(ptr, sa); e != nil && !errors.Is(e, os.ErrExist) {
				return &os.PathError{Op: "create private directory", Path: current, Err: e}
			}
			attr, err = windows.GetFileAttributes(ptr)
		}
		if err != nil {
			return &os.PathError{Op: "check private path", Path: current, Err: err}
		}
		if attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("private path traverses a reparse point: %s", current)
		}
		if current != path && attr&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return fmt.Errorf("not a directory: %s", current)
		}
	}
	return nil
}

// EnsureDir creates private directories as necessary and validates the leaf.
func EnsureDir(path string) error {
	if err := walk(path, true); err != nil {
		return err
	}
	return checkPath(path, true)
}

// CheckDir verifies the directory and the inheritance rules for new children.
func CheckDir(path string) error {
	if err := walk(path, false); err != nil {
		return err
	}
	return checkPath(path, true)
}

// CheckFile verifies a regular file under a local path without reparse points.
func CheckFile(path string) error {
	if err := walk(path, false); err != nil {
		return err
	}
	return checkPath(path, false)
}

func checkPath(path string, dir bool) error {
	p, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "open private path", Path: path, Err: err}
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := checkHandle(h, dir); err != nil {
		return &os.PathError{Op: "check permissions", Path: path, Err: err}
	}
	return nil
}

// CheckDirHandle checks the same handle used to derive the pipe's identity.
func CheckDirHandle(h windows.Handle) error { return checkHandle(h, true) }

// CheckOpenFile checks the owner, type and permissions of an open private file.
func CheckOpenFile(f *os.File, _ os.FileInfo) error {
	return checkHandle(windows.Handle(f.Fd()), false)
}

// An elevated token can assign BUILTIN\Administrators as the default owner
// of newly created files. Allow that owner only for this exact token default.
// In either case every access rule must still name the individual user SID.
func tokenOwns(owner, user *windows.SID) bool {
	if owner.Equals(user) {
		return true
	}
	token := windows.GetCurrentProcessToken()
	if !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || !token.IsElevated() {
		return false
	}
	var buf struct {
		Owner *windows.SID
		Data  [128]byte
	}
	var size uint32
	err := windows.GetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&buf)), uint32(unsafe.Sizeof(buf)), &size) //nolint:gosec // TokenOwner writes a SID pointer into this sized buffer.
	return err == nil && buf.Owner != nil && owner.Equals(buf.Owner)
}

// Shells can choose different default owners for the same elevated user.
// A file created by the native daemon may therefore have an administrator
// owner even when Git Bash chooses the user's own SID. For state files only,
// also recognize that group when the current token can set it as an owner.
// The DACL must still grant access exclusively to this user's SID.
func eligibleFileOwner(owner *windows.SID) bool {
	token := windows.GetCurrentProcessToken()
	if !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || !token.IsElevated() {
		return false
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return false
	}
	for _, group := range groups.AllGroups() {
		if group.Sid.Equals(owner) {
			const required = windows.SE_GROUP_ENABLED | windows.SE_GROUP_OWNER
			return group.Attributes&(required|windows.SE_GROUP_USE_FOR_DENY_ONLY) == required
		}
	}
	return false
}

// AllowsSID identifies a plain allow entry for the specified Windows user.
// Other entry types can have different layouts, so check the type first.
func AllowsSID(ace *windows.ACCESS_ALLOWED_ACE, sid *windows.SID) bool {
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return false
	}
	grantee := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // GetAce embeds the variable-length SID at SidStart.
	return grantee.Equals(sid)
}

func checkHandle(h windows.Handle, dir bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && info.NumberOfLinks != 1) {
		return errors.New("private state must not be a link or an unexpected file type")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	sid, err := userSID()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("private state has no verified owner")
	}
	if !tokenOwns(owner, sid) && (dir || !eligibleFileOwner(owner)) {
		if dir {
			return errors.New("private directory belongs to another account")
		}
		return errors.New("private file belongs to another account")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return errors.New("private state needs an owner-only access list")
	}
	// Reject unknown ACE types rather than interpreting object or conditional ACEs
	// as plain permissions. Children must inherit the same protection.
	inherit := uint8(windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE)
	inherited := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if !AllowsSID(ace, sid) {
			return errors.New("private state must grant access only to the current account")
		}
		flags := ace.Header.AceFlags
		if flags&inherit == inherit && flags&(windows.NO_PROPAGATE_INHERIT_ACE|windows.INHERIT_ONLY_ACE) == 0 {
			inherited = true
		}
	}
	if dir && !inherited {
		return errors.New("private directory must protect child files and directories")
	}
	return nil
}

// PinProfile keeps every directory in the path open without FILE_SHARE_DELETE.
// A writable ancestor must not let another user rename a checked directory
// and replace it with a junction between validation and a credential write.
func PinProfile(root string) (func(), error) {
	root, err := localPath(root)
	if err != nil {
		return nil, err
	}
	var handles []windows.Handle
	release := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = windows.CloseHandle(handles[i])
		}
	}
	current := root[:3]
	for _, part := range strings.Split(root[3:], "\\") {
		current = filepath.Join(current, part)
		h, err := pinDirectory(current)
		if err != nil {
			release()
			return nil, &os.PathError{Op: "pin private profile", Path: current, Err: err}
		}
		handles = append(handles, h)
	}
	if err := CheckDirHandle(handles[len(handles)-1]); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func pinDirectory(path string) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	open := func() (windows.Handle, error) {
		return windows.CreateFile(ptr, windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	h, err := open()
	if errors.Is(err, os.ErrNotExist) {
		sa, e := privateAttrs()
		if e != nil {
			return 0, e
		}
		if e = windows.CreateDirectory(ptr, sa); e != nil && !errors.Is(e, os.ErrExist) {
			return 0, e
		}
		h, err = open()
	}
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
		_ = windows.CloseHandle(h)
		return 0, errors.New("expected a local directory without reparse points")
	}
	return h, nil
}
