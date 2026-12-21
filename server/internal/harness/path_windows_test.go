package harness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsExecutablePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Бинарные файлы & (test)")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".exe", ".cmd"} {
		if err := os.WriteFile(filepath.Join(dir, "test-tool"+ext), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := Env{Getenv: func(name string) string {
		switch name {
		case "PATH":
			return ".;" + dir
		case "PATHEXT":
			return ".CMD;.EXE"
		}
		return ""
	}}
	if got := env.LookPath("test-tool"); got != filepath.Join(dir, "test-tool.CMD") {
		t.Fatalf("PATHEXT order: %s", got)
	}
	if got := env.LookPath("test-tool.exe"); got != filepath.Join(dir, "test-tool.exe") {
		t.Fatalf("with extension: %s", got)
	}
}
