package codex

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestCodexRunsWithoutConsole(t *testing.T) {
	cmd, err := codexCommand(t.Context(), "queue", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatal("a background codex command can open a console and take focus")
	}
}
