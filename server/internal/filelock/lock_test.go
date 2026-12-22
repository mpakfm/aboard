package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestExclusiveUntilReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guard")
	open := func() *os.File {
		f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	a, b := open(), open()
	if err := Lock(a, false); err != nil {
		t.Fatal(err)
	}
	if err := Lock(b, true); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("contended lock: %v", err)
	}
	if err := Unlock(a); err != nil {
		t.Fatal(err)
	}
	if err := Lock(b, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Lock(a, true); err != nil {
		t.Fatal(err)
	}
}
