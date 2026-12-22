package winlaunch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/launcher"
)

const (
	fixtureArg = "__windows-launcher-test-fixture"
	startArg   = "__windows-launcher-test-start"
)

type fixtureReport struct {
	Argv       []string
	Env        string
	Dir        string
	Console    bool
	Descendant uint32
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case KeeperArg:
			os.Exit(RunKeeper(os.Args[2:]))
		case fixtureArg:
			os.Exit(runFixture(os.Args[2:]))
		case startArg:
			os.Exit(runStart(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func runStart(args []string) int {
	var req launcher.StartRequest
	if len(args) != 2 || json.NewDecoder(os.Stdin).Decode(&req) != nil {
		return 1
	}
	started, err := (Launcher{Dir: args[0], Name: args[1]}).Start(context.Background(), req)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := json.NewEncoder(os.Stdout).Encode(started); err != nil {
		return 1
	}
	return 0
}

func runFixture(args []string) int {
	if len(args) == 1 && args[0] == "descendant" {
		time.Sleep(2 * time.Minute)
		return 0
	}
	cwd, err := os.Getwd()
	if err != nil {
		return 1
	}
	input, _ := windows.GetStdHandle(windows.STD_INPUT_HANDLE)
	var mode uint32
	console := windows.GetConsoleMode(input, &mode) == nil
	child := exec.CommandContext(context.Background(), os.Args[0], fixtureArg, "descendant") //nolint:gosec // Only re-exec the native fixture.
	if err := child.Start(); err != nil {
		return 1
	}
	if child.Process.Pid <= 0 || uint64(child.Process.Pid) > math.MaxUint32 {
		return 1
	}
	pid := uint32(child.Process.Pid)
	_ = child.Process.Release()
	_, _ = fmt.Fprintln(os.Stdout, "launcher stdout fixture")
	_, _ = fmt.Fprintln(os.Stderr, "launcher stderr fixture")
	payload, err := json.Marshal(fixtureReport{Argv: args, Env: os.Getenv("ABOARD_LAUNCHER_FIXTURE"), Dir: cwd, Console: console, Descendant: pid})
	if err != nil {
		return 1
	}
	if err := os.WriteFile("running.json", payload, 0o600); err != nil {
		return 1
	}
	if os.Getenv("ABOARD_LAUNCHER_EXIT") == "1" {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for range 1000 {
			if _, err := os.Stat("let-root-exit"); err == nil {
				return 0
			}
			<-tick.C
		}
		return 1
	}
	time.Sleep(2 * time.Minute)
	return 0
}

func fixtureRequest(t *testing.T, agent, mode string) launcher.StartRequest {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "папка с пробелами")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return launcher.StartRequest{
		Swarm: "test-swarm", Agent: agent, Harness: "fixture", Mode: mode,
		Argv: []string{exe, fixtureArg, "two words", `"quoted"`, `trailing\`, "кириллица", ""},
		Env:  map[string]string{"ABOARD_LAUNCHER_FIXTURE": "привет"}, Dir: dir,
	}
}

func readFixture(t *testing.T, req launcher.StartRequest) fixtureReport {
	t.Helper()
	var report fixtureReport
	waitFor(t, func() bool {
		raw, err := os.ReadFile(filepath.Join(req.Dir, "running.json"))
		return err == nil && json.Unmarshal(raw, &report) == nil
	})
	return report
}

func waitFor(t *testing.T, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("timed out waiting for fixture")
		}
	}
}

func startFixture(t *testing.T, l Launcher, req launcher.StartRequest, separate bool) launcher.Ref {
	t.Helper()
	var started launcher.Started
	var err error
	if separate {
		data, e := json.Marshal(req)
		if e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, req.Argv[0], startArg, l.Dir, l.Name) //nolint:gosec // Self-launch fixture, no shell.
		cmd.Stdin = strings.NewReader(string(data))
		raw, e := cmd.Output()
		if e != nil {
			var exit *exec.ExitError
			if errors.As(e, &exit) {
				t.Fatalf("start process: %v: %s", e, exit.Stderr)
			}
			t.Fatalf("start process: %v", e)
		}
		err = json.Unmarshal(raw, &started)
	} else {
		started, err = l.Start(context.Background(), req)
	}
	if err != nil || started.Handle == "" || started.PID <= 0 {
		t.Fatalf("start fixture: %+v, %v", started, err)
	}
	ref := launcher.Ref{Swarm: req.Swarm, Agent: req.Agent, Handle: started.Handle}
	t.Cleanup(func() { _, _ = l.Stop(context.Background(), ref) })
	return ref
}

func openFixtureProcess(t *testing.T, pid uint32) windows.Handle {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(h) })
	return h
}

func TestWindowsLauncherModesAndPersistentHandle(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		console    bool
	}{
		{"windows", launcher.ModeInteractive, true},
		{"headless", launcher.ModeHeadless, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := Launcher{Dir: filepath.Join(t.TempDir(), "launches"), Name: tc.name}
			info, err := l.Info(context.Background())
			if err != nil || info.Name != tc.name || !reflect.DeepEqual(info.Modes, []string{tc.mode}) {
				t.Fatalf("info: %+v, %v", info, err)
			}
			req := fixtureRequest(t, "fixture", tc.mode)
			ref := startFixture(t, l, req, true)
			report := readFixture(t, req)
			if report.Console != tc.console || report.Env != req.Env["ABOARD_LAUNCHER_FIXTURE"] || !strings.EqualFold(report.Dir, req.Dir) || !reflect.DeepEqual(report.Argv, req.Argv[2:]) {
				t.Fatalf("unexpected fixture input: %+v", report)
			}
			desc := openFixtureProcess(t, report.Descendant)
			if state, err := l.Status(context.Background(), ref); err != nil || state != launcher.Running {
				t.Fatalf("status: %s, %v", state, err)
			}
			for range 2 {
				if state, err := l.Stop(context.Background(), ref); err != nil || state != launcher.Exited {
					t.Fatalf("stop: %s, %v", state, err)
				}
			}
			if wait, err := windows.WaitForSingleObject(desc, 5000); err != nil || wait != windows.WAIT_OBJECT_0 {
				t.Fatalf("descendant still running: %d, %v", wait, err)
			}
			if tc.mode == launcher.ModeHeadless {
				log := l.sessionPaths(req.Swarm, req.Agent).log
				raw, err := os.ReadFile(filepath.Clean(log))
				if err != nil || !strings.Contains(string(raw), "launcher stdout fixture") || !strings.Contains(string(raw), "launcher stderr fixture") {
					t.Fatalf("archived output missing: %v", err)
				}
			}
		})
	}
}

func TestWindowsLauncherDuplicateAndNeighbor(t *testing.T) {
	l := Launcher{Dir: filepath.Join(t.TempDir(), "launches"), Name: "headless"}
	one := fixtureRequest(t, "first", launcher.ModeHeadless)
	two := fixtureRequest(t, "second", launcher.ModeHeadless)
	first := startFixture(t, l, one, false)
	second := startFixture(t, l, two, false)
	readFixture(t, one)
	readFixture(t, two)
	var cause *launcher.Error
	if _, err := l.Start(context.Background(), one); !errors.As(err, &cause) || cause.Code != "already_running" {
		t.Fatalf("duplicate start: %v", err)
	}
	if state, err := l.Stop(context.Background(), first); err != nil || state != launcher.Exited {
		t.Fatalf("stop first: %s, %v", state, err)
	}
	if state, err := l.Status(context.Background(), second); err != nil || state != launcher.Running {
		t.Fatalf("neighbor: %s, %v", state, err)
	}
	newFirst := startFixture(t, l, one, false)
	if newFirst.Handle == first.Handle {
		t.Fatal("restart reused the old handle")
	}
	if state, err := l.Stop(context.Background(), first); err != nil || state != launcher.Exited {
		t.Fatalf("stop stale handle: %s, %v", state, err)
	}
	if state, err := l.Status(context.Background(), newFirst); err != nil || state != launcher.Running {
		t.Fatalf("stale handle affected replacement: %s, %v", state, err)
	}
}

func TestWindowsLauncherRefusesReusedPID(t *testing.T) {
	l := Launcher{Dir: filepath.Join(t.TempDir(), "launches"), Name: "headless"}
	req := fixtureRequest(t, "fixture", launcher.ModeHeadless)
	ref := startFixture(t, l, req, false)
	readFixture(t, req)
	path := l.sessionPaths(req.Swarm, req.Agent).record
	original, err := readRecord(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := writeRecord(path, original); err != nil {
			t.Errorf("restore fixture record: %v", err)
		}
	})
	// This is an actual live process handle with the same PID and a different
	// recorded birth time, as a stale record would see after PID reuse.
	mismatch := original
	mismatch.Born--
	if err := writeRecord(path, mismatch); err != nil {
		t.Fatal(err)
	}
	if state, err := l.Status(context.Background(), ref); err != nil || state != launcher.Unknown {
		t.Fatalf("status with mismatched creation time: %s, %v", state, err)
	}
	if state, err := l.Stop(context.Background(), ref); err == nil || state != launcher.Unknown {
		t.Fatalf("stop with mismatched creation time: %s, %v", state, err)
	}
	var cause *launcher.Error
	if _, err := l.Start(context.Background(), req); !errors.As(err, &cause) || cause.Code != "already_running" {
		t.Fatalf("start beside uncertain process: %v", err)
	}
	main := openFixtureProcess(t, original.PID)
	if wait, err := windows.WaitForSingleObject(main, 0); err != nil || wait != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("unverified process did not survive: %d, %v", wait, err)
	}
}

func TestWindowsLauncherNaturalExitClosesDescendants(t *testing.T) {
	l := Launcher{Dir: filepath.Join(t.TempDir(), "launches"), Name: "headless"}
	req := fixtureRequest(t, "fixture", launcher.ModeHeadless)
	req.Env["ABOARD_LAUNCHER_EXIT"] = "1"
	ref := startFixture(t, l, req, true)
	descendant := openFixtureProcess(t, readFixture(t, req).Descendant)
	if err := os.WriteFile(filepath.Join(req.Dir, "let-root-exit"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		wait, err := windows.WaitForSingleObject(descendant, 0)
		return err == nil && wait == windows.WAIT_OBJECT_0
	})
	waitFor(t, func() bool {
		state, err := l.Status(context.Background(), ref)
		return err == nil && state == launcher.Exited
	})
}

func TestWindowsLauncherRequiresPublishedHandle(t *testing.T) {
	l := Launcher{Dir: filepath.Join(t.TempDir(), "launches"), Name: "headless"}
	req := fixtureRequest(t, "worker", launcher.ModeHeadless)
	var called bool
	_, err := l.StartRecorded(t.Context(), req, func(started launcher.Started) error {
		called = validHandle(started.Handle)
		return errors.New("injected swarm save failure")
	})
	if !called || err == nil {
		t.Fatal("ignored failed swarm record")
	}
	if _, err := os.Stat(filepath.Join(req.Dir, "running.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unrecorded process ran")
	}
	startFixture(t, l, req, true)
	readFixture(t, req)
}
