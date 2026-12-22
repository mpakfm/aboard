package privatefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateTreeAndInheritedFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "путь с пробелами & 1", "state")
	if err := CheckDir(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing directory: %v", err)
	}
	for range 2 {
		if err := EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"delivery.db", "delivery.db-wal", "delivery.db-shm", "credentials.json"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckFile(path); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := CheckDir(path); err == nil {
			t.Fatal("file accepted as directory")
		}
	}
}

func TestRejectSharedAccessAndLinks(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "proof")
	if err := os.WriteFile(path, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(path); err == nil {
		t.Fatal("allowed hard-linked proof")
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(dir); err == nil {
		t.Fatal("accepted shared directory")
	}
	for _, p := range []string{`\\invalid\share\secret`, `C:relative`, "relative", dir + ":stream"} {
		if err := EnsureDir(p); err == nil {
			t.Fatal("accepted unsafe path")
		}
	}
}

func TestWindowsProfileCannotBeReplacedDuringUse(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	root := filepath.Join(parent, "private")
	release, err := PinProfile(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	canDelete := func(path string) error {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		h, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err == nil {
			_ = windows.CloseHandle(h)
		}
		return err
	}
	for _, p := range []string{parent, root} {
		if err := canDelete(p); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("DELETE access while pinned: %v", err)
		}
		if err := os.Rename(p, p+".moved"); err == nil {
			t.Fatal("renamed an active profile or ancestor")
		}
	}
	release()
	release = nil
	if err := canDelete(parent); err != nil {
		t.Fatalf("DELETE access after release: %v", err)
	}
	if err := os.Rename(parent, parent+".moved"); err != nil {
		t.Fatalf("profile lock leaked: %v", err)
	}
}

func TestWindowsSharedFileUnderPrivateRootIsRejected(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "credentials.json")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := userSID()
	if err != nil {
		t.Fatal(err)
	}
	// An extra grant cannot become valid just because the owner is eligible.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.String() + ")(A;;FR;;;BA)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(file); err == nil {
		t.Fatal("accepted a grant to the entire administrators group")
	}
}
