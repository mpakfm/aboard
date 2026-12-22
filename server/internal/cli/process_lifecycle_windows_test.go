package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/delivery/control"
)

const lifecycleTestRole = "ABOARD_TEST_PROCESS_ROLE"

func TestWindowsManagedProcess(t *testing.T) {
	profile, err := resolvePaths(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	role := os.Getenv(lifecycleTestRole)
	if role != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		target := daemonStopTarget(profile)
		if role == "server" {
			target = localStopTarget(profile, "http://127.0.0.1:7400")
		}
		stopping, stop, err := manageProcess(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		_, _ = os.Stdout.WriteString("ready\n")
		<-stopping.Done()
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		return
	}

	home := filepath.Join(t.TempDir(), "Доставка Aboard")
	profile, err = resolvePaths(func(k string) string {
		if k == "ABOARD_HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ABOARD_HOME", home)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	start := func(role string) *exec.Cmd {
		t.Helper()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsManagedProcess$") //nolint:gosec // Re-exec this test binary with a fixed test selection.
		cmd.Env = append(os.Environ(), lifecycleTestRole+"="+role)
		cmd.SysProcAttr = detachedProcessAttrs()
		cmd.Stderr = os.Stderr
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		ready := make([]byte, len("ready\n"))
		if _, err := io.ReadFull(out, ready); err != nil || string(ready) != "ready\n" {
			t.Fatalf("read %s readiness: %s (%v)", role, ready, err)
		}
		return cmd
	}
	server := start("server")
	daemon := start("daemon")
	serverTarget := localStopTarget(profile, "http://127.0.0.1:7400")
	if _, closeExtra, err := manageProcess(t.Context(), serverTarget); err == nil {
		closeExtra()
		t.Fatal("two processes held the local server lock")
	}

	stale := captureProcess(daemonStopTarget(profile))
	if stale.err != nil {
		t.Fatal(stale.err)
	}
	stale.identity.Created--
	if err := stale.stop(t.Context(), daemon.Process.Pid, nil); err == nil || !strings.Contains(err.Error(), "no longer matches") {
		t.Fatalf("stop using reused pid: %v", err)
	}
	wrongAddress := captureProcess(localStopTarget(profile, "http://127.0.0.1:7401"))
	if err := wrongAddress.stop(t.Context(), server.Process.Pid, nil); err == nil || !strings.Contains(err.Error(), "no matching shutdown record") {
		t.Fatalf("stop using wrong address: %v", err)
	}

	for _, service := range []struct {
		cmd    *exec.Cmd
		target processTarget
	}{{daemon, daemonStopTarget(profile)}, {server, serverTarget}} {
		snapshot := captureProcess(service.target)
		if err := snapshot.stop(t.Context(), service.cmd.Process.Pid, nil); err != nil {
			t.Fatal(err)
		}
		if err := service.cmd.Wait(); err != nil {
			t.Fatalf("process didn't shut down normally: %v", err)
		}
		if _, err := os.Stat(service.target.record); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("shutdown record remains: %v", err)
		}
	}
}

func TestWindowsRefusesBroadShutdownEvent(t *testing.T) {
	p, err := resolvePaths(func(key string) string {
		if key == "ABOARD_HOME" {
			return t.TempDir()
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	target := daemonStopTarget(p)
	if err := control.PrepareDir(filepath.Dir(target.record)); err != nil {
		t.Fatal(err)
	}
	created, err := processCreated(windows.CurrentProcess())
	if err != nil {
		t.Fatal(err)
	}
	id := processIdentity{PID: os.Getpid(), Created: created}
	if err := writeJSONFile(target.record, id, 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;;GA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	eventName, err := target.eventName(id)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateEvent(sa, 1, 0, eventName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	snapshot := captureProcess(target)
	if err := snapshot.stop(t.Context(), id.PID, nil); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("stop using permissive event: %v", err)
	}
	if status, err := windows.WaitForSingleObject(h, 0); err != nil || status != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("untrusted event was signaled: %d, %v", status, err)
	}
	if _, end, err := manageProcess(t.Context(), target); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if end != nil {
			end()
		}
		t.Fatalf("accepting an occupied event: %v", err)
	}
}

func TestWindowsExitWithTracksExitCode259(t *testing.T) {
	const waitParent = "ABOARD_TEST_EXIT_259"
	if os.Getenv(waitParent) != "" {
		_, _ = os.Stdin.Read(make([]byte, 1))
		os.Exit(259)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWindowsExitWithTracksExitCode259$") //nolint:gosec // Re-exec this test binary with a fixed test selection.
	cmd.Env = append(os.Environ(), waitParent+"=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	runs, closeWatch := watchProcess(cmd.Process.Pid)
	defer closeWatch()
	if !runs() {
		t.Fatal("live process was missed")
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 259 {
		t.Fatalf("expected exit code 259, got %v", err)
	}
	if runs() {
		t.Fatal("process exiting with code 259 still counted as running")
	}
}

func TestWindowsUnsafeDaemonEndpointDoesNotStart(t *testing.T) {
	dir := t.TempDir()
	p := paths{state: filepath.Join(dir, "state")}
	if err := os.WriteFile(p.state, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := inboxApp(t)
	a.env.Executable = func() (string, error) {
		t.Error("attempted to launch the daemon on an unsafe endpoint")
		return "", errors.New("unexpected daemon launch")
	}
	c, err := a.startDaemonAndWait(t.Context(), p)
	if c != nil {
		_ = c.Close()
		t.Fatal("connected to an unsafe endpoint")
	}
	if err == nil || asError(err).Code != "socket_unsafe" {
		t.Fatalf("want socket_unsafe, got %v", err)
	}
}

func TestWindowsWatchRejectsTruncatedPID(t *testing.T) {
	alias := int64(os.Getpid()) + 1<<32
	if int64(int(alias)) != alias {
		t.Skip("requires a 64-bit int")
	}
	running, closeWatch := watchProcess(int(alias))
	defer closeWatch()
	if running() {
		t.Fatal("an out-of-range PID selected the test process")
	}
}
