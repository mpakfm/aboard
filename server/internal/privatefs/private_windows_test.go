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
