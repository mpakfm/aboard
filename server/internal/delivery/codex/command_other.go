//go:build !windows

package codex

import (
	"context"
	"os/exec"
)

func codexCommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, "codex", args...) //nolint:gosec // Fixed program with separate arguments, never a shell.
	return cmd, cmd.Err
}
