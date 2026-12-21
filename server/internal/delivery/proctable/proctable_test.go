package proctable_test

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/delivery"
	"github.com/leonidas1712/aboard/server/internal/delivery/proctable"
)

// TestMain lets the test binary play a harness that runs a child: with
// PROCTABLE_REPORT set, it prints the harness the child process finds. With
// PROCTABLE_WAIT set, it runs until the parent closes its stdin.
func TestMain(m *testing.M) {
	if os.Getenv("PROCTABLE_WAIT") != "" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		if runtime.GOOS == "windows" {
			// A process can exit with the same numeric code as STILL_ACTIVE.
			os.Exit(259)
		}
		os.Exit(0)
	}
	if os.Getenv("PROCTABLE_REPORT") != "" {
		p, ok := proctable.Harness()
		if !ok {
			os.Exit(3)
		}
		_, _ = os.Stdout.WriteString(strconv.Itoa(p.PID))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A command run through a shell finds the program that ran the shell, not the shell.
func TestHarnessSkipsShells(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		path := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		cmd = exec.CommandContext(t.Context(), path, "/d", "/c", "%PROCTABLE_SELF%") //nolint:gosec // Windows system shell
		cmd.Env = append(os.Environ(), "PROCTABLE_SELF=\""+self+"\"")
	} else {
		cmd = exec.CommandContext(t.Context(), "/bin/sh", "-c", `"$0"; true`, self) //nolint:gosec // self is this test binary
		cmd.Env = os.Environ()
	}
	checkHarnessChild(t, cmd)
}

func checkHarnessChild(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.Env = append(cmd.Env, "PROCTABLE_REPORT=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child: %v", err)
	}
	if got, want := strings.TrimSpace(string(out)), strconv.Itoa(os.Getpid()); got != want {
		t.Fatalf("harness pid %s, want this test process %s", got, want)
	}
}

func TestAliveUntilTheProcessExits(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self) //nolint:gosec // self is this test binary
	cmd.Env = append(os.Environ(), "PROCTABLE_WAIT=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	tab := proctable.Table{}
	pid := cmd.Process.Pid
	start, ok := tab.StartTime(pid)
	if !ok {
		t.Fatalf("process %d not found", pid)
	}
	if runtime.GOOS == "windows" {
		want := strings.TrimSuffix(strings.ToLower(filepath.Base(self)), ".exe")
		if name, ok := proctable.Name(pid); !ok || name != want {
			t.Fatalf("process name = %q, %v; want %q", name, ok, want)
		}
	}
	p := delivery.Process{PID: pid, Start: start}
	if !tab.Alive(p) {
		t.Fatal("a running process reads as dead")
	}
	if tab.Alive(delivery.Process{PID: p.PID, Start: p.Start + 1}) {
		t.Fatal("a process with another start time reads as the same one")
	}
	_ = stdin.Close()
	err = cmd.Wait()
	if runtime.GOOS == "windows" {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 259 {
			t.Fatalf("child did not exit with code 259: %v", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	if tab.Alive(p) {
		t.Fatal("an exited process reads as alive")
	}
}
