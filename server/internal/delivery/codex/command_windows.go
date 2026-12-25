package codex

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// codexCommand resolves the native executable so a PATH wrapper cannot interpret message arguments.
func codexCommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath("codex.exe")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), "codex.exe") {
		return nil, errors.New("expected a native codex.exe on PATH")
	}
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // Absolute codex.exe checked above, with no command interpreter.
	// The daemon has no console. A new one would steal focus on each delivery.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd, cmd.Err
}
