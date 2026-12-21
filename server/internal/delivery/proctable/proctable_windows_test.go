package proctable_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestHarnessSkipsWindowsPowerShell(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(t.Context(), path, "-NoProfile", "-NonInteractive", "-Command", "& $env:PROCTABLE_SELF") //nolint:gosec // Windows system shell
	cmd.Env = append(os.Environ(), "PROCTABLE_SELF="+self)
	checkHarnessChild(t, cmd)
}
