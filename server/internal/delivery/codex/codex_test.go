package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/delivery"
	"github.com/leonidas1712/aboard/server/internal/delivery/deliverytest"
)

// The tests run the fake codex from e2e/fakecodex.
func TestMain(m *testing.M) {
	code, err := runTests(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

func runTests(m *testing.M) (int, error) {
	dir, err := os.MkdirTemp("", "aboard-codex-test-")
	if err != nil {
		return 1, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if paths := filepath.SplitList(dir); !filepath.IsAbs(dir) || len(paths) != 1 || paths[0] != dir {
		return 1, errors.New("expected a single absolute directory on the fixture PATH")
	}
	fakePath = filepath.Join(dir, "codex")
	if runtime.GOOS == "windows" {
		fakePath += ".exe"
	}
	build := exec.CommandContext(context.Background(), "go", "build", "-mod=readonly", "-buildvcs=false", "-o", fakePath, "github.com/leonidas1712/aboard/e2e/fakecodex") //nolint:gosec // Fixed Go package built into a private temporary directory.
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		return 1, fmt.Errorf("build fake codex: %w", err)
	}
	threadFile := filepath.Join(dir, "threads.json")
	for key, value := range map[string]string{
		"PATH":                               dir,
		"PATHEXT":                            ".EXE",
		"NoDefaultCurrentDirectoryInExePath": "1",
		"FAKE_CODEX_LOG":                     filepath.Join(dir, "queue.jsonl"),
		"FAKE_CODEX_THREADS":                 threadFile,
		"FAKE_CODEX_CALLS":                   filepath.Join(dir, "calls.jsonl"),
		"FAKE_CODEX_STRICT":                  "",
		"FAKE_CODEX_EXPECT_HOME":             "",
		"FAKE_CODEX_QUEUE_FAIL":              "",
		"FAKE_CODEX_QUEUE_ECHO":              "",
	} {
		if err := os.Setenv(key, value); err != nil {
			return 1, err
		}
	}
	// No other PATH entries remain if the fixture disappears during a test.
	path, err := exec.LookPath("codex")
	if err != nil {
		return 1, fmt.Errorf("find fake codex: %w", err)
	}
	if path != fakePath {
		return 1, errors.New("codex lookup did not resolve to the fixture")
	}
	threads := `{"019a0000-0000-7000-8000-00000000000b":{"parent":"019a0000-0000-7000-8000-00000000000a"},` +
		`"019a0000-0000-7000-8000-0000000000dd":{"missing":true}}`
	if err := os.WriteFile(threadFile, []byte(threads), 0o600); err != nil {
		return 1, err
	}
	return m.Run(), nil
}

var fakePath string

// queued returns the messages the fake codex queued for a thread.
func queued(t *testing.T, thread string) []string {
	t.Helper()
	var out []string
	for _, c := range queueLog(t, "FAKE_CODEX_LOG") {
		if c.Thread == thread {
			out = append(out, c.Message)
		}
	}
	return out
}

type queueEntry struct {
	Thread  string `json:"thread"`
	Message string `json:"message"`
}

func queueLog(t *testing.T, key string) []queueEntry {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(os.Getenv(key))) //nolint:gosec // TestMain and strictFixture set both logs to test-owned paths.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var entries []queueEntry
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var entry queueEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("read queue log: %v", err)
		}
		entries = append(entries, entry)
	}
	return entries
}

// threads counts the root threads the tests made, so each test queues to a thread of
// its own even when the tests run several times.
var threads int

func TestCodexAdapterContract(t *testing.T) {
	deliverytest.RunAdapter(t, deliverytest.AdapterFixture{
		New: func(*testing.T) delivery.Adapter { return &Adapter{ClientVersion: "test"} },
		Root: func(*testing.T) string {
			threads++
			return fmt.Sprintf("019a0000-0000-7000-8000-%012d", threads)
		},
		SubAgent: func(*testing.T) string { return "019a0000-0000-7000-8000-00000000000b" },
		Absent:   func(*testing.T) string { return "019a0000-0000-7000-8000-0000000000dd" },
		Received: queued,
	})
}

func TestQueueFailureIsAFailedAttempt(t *testing.T) {
	t.Setenv("FAKE_CODEX_QUEUE_FAIL", "1")
	confirmed, err := (&Adapter{}).Hand(t.Context(), delivery.Handover{SessionID: "019a0000-0000-7000-8000-0000000000aa", Bundle: "x"})
	if confirmed || err == nil || errors.Is(err, delivery.ErrBusy) || errors.Is(err, delivery.ErrTargetAbsent) {
		t.Fatalf("a failed queue run = %v, want an error that counts as an attempt", err)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatal("queue error did not preserve the process exit status")
	}
}

func TestCodexDoesNotUseTheDaemonsHome(t *testing.T) {
	check := func(t *testing.T, absentHome bool) {
		home := filepath.Join(t.TempDir(), "Дом")
		userProfile := filepath.Join(t.TempDir(), "Профиль пользователя")
		t.Setenv("HOME", home)
		if absentHome {
			if err := os.Unsetenv("HOME"); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("USERPROFILE", userProfile)
		want := home
		if runtime.GOOS == "windows" {
			want = userProfile
		}
		t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "bogus"))
		t.Setenv("FAKE_CODEX_EXPECT_HOME", filepath.Join(want, ".codex"))
		a := &Adapter{}
		id := "019a0000-0000-7000-8000-0000000000ee"
		if err := a.Validate(t.Context(), id); err != nil {
			t.Fatalf("validate default session home: %v", err)
		}
		if confirmed, err := a.Hand(t.Context(), delivery.Handover{SessionID: id, Bundle: "hello"}); !confirmed || err != nil {
			t.Fatalf("queue default session home: confirmed %v, %v", confirmed, err)
		}
	}
	t.Run("HOME and USERPROFILE differ", func(t *testing.T) { check(t, false) })
	if runtime.GOOS == "windows" {
		t.Run("HOME unset", func(t *testing.T) { check(t, true) })
	}
}

func TestCodexValidatesAndQueuesInTheSessionsHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Профиль Codex")
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "bogus"))
	t.Setenv("FAKE_CODEX_EXPECT_HOME", home)
	a := &Adapter{}
	id := "019a0000-0000-7000-8000-0000000000ef"
	if err := a.ValidateSession(context.Background(), id, home); err != nil {
		t.Fatalf("validate session home: %v", err)
	}
	if _, err := a.Hand(context.Background(), delivery.Handover{SessionID: id, CodexHome: home, Bundle: "hello"}); err != nil {
		t.Fatalf("queue session home: %v", err)
	}
}

const (
	chatA = "019a0000-0000-7000-8000-00000000001a"
	chatB = "019a0000-0000-7000-8000-00000000001b"
)

func strictFixture(t *testing.T, threads map[string]any) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "threads.json")
	raw, err := json.Marshal(threads)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CODEX_STRICT", "1")
	t.Setenv("FAKE_CODEX_THREADS", path)
	t.Setenv("FAKE_CODEX_LOG", filepath.Join(dir, "queue.jsonl"))
	t.Setenv("FAKE_CODEX_CALLS", filepath.Join(dir, "calls.jsonl"))
}

func TestCodexQueuesOnlyToTheSelectedThread(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Профиль с пробелами")
	strictFixture(t, map[string]any{
		chatA: map[string]string{"home": home},
		chatB: map[string]string{"home": home},
	})
	bundleA := "метка A: \"double\" 'single' & | < > ^ %PATH% ! $()\\\r\nвторая строка"
	bundleB := "метка B: --thread --message \"другой чат\""
	want := []queueEntry{
		{Thread: chatA, Message: bundleA},
		{Thread: chatB, Message: bundleB},
		{Thread: chatA, Message: bundleA},
	}
	a := &Adapter{}
	for _, entry := range want {
		if err := a.ValidateSession(t.Context(), entry.Thread, home); err != nil {
			t.Fatalf("validate selected test thread: %v", err)
		}
		confirmed, err := a.Hand(t.Context(), delivery.Handover{SessionID: entry.Thread, CodexHome: home, Bundle: entry.Message})
		if !confirmed || err != nil {
			t.Fatalf("queue selected test thread: confirmed %v, %v", confirmed, err)
		}
	}
	if got := queueLog(t, "FAKE_CODEX_LOG"); !reflect.DeepEqual(got, want) {
		t.Fatal("queue did not preserve the destination, order and exact arguments")
	}
	wantCalls := []queueEntry{{Thread: chatA}, {Thread: chatB}, {Thread: chatA}}
	if got := queueLog(t, "FAKE_CODEX_CALLS"); !reflect.DeepEqual(got, wantCalls) {
		t.Fatal("unexpected queue invocation or destination")
	}
}

func TestCodexRejectsUnverifiedThread(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Профиль")
	otherHome := filepath.Join(t.TempDir(), "Чужой профиль")
	tests := []struct {
		name string
		info map[string]string
		want error
	}{
		{"wrong profile", map[string]string{"home": otherHome}, delivery.ErrTargetAbsent},
		{"subagent", map[string]string{"home": home, "parent": chatB}, delivery.ErrSubAgent},
		{"wrong ID", map[string]string{"home": home, "reply_id": chatB}, nil},
		{"empty ID", map[string]string{"home": home, "reply_id": ""}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			strictFixture(t, map[string]any{chatA: tt.info, chatB: map[string]string{"home": home}})
			err := (&Adapter{}).ValidateSession(t.Context(), chatA, home)
			switch {
			case err == nil:
				t.Error("validation accepted the unverified thread")
			case tt.want != nil && !errors.Is(err, tt.want):
				t.Errorf("validate thread: %v, want %v", err, tt.want)
			case tt.want == nil && errors.Is(err, delivery.ErrTargetAbsent):
				t.Error("invalid reply ID was treated as an absent thread")
			}
			if got := queueLog(t, "FAKE_CODEX_CALLS"); len(got) != 0 {
				t.Fatal("queue invoked for an unverified thread")
			}
		})
	}
}

func TestCodexAcceptsSavedRootThreadForCLI(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Профиль")
	strictFixture(t, map[string]any{chatA: map[string]any{"home": home, "unloaded": true}})
	if err := (&Adapter{}).ValidateSession(t.Context(), chatA, home); err != nil {
		t.Fatalf("validate saved root thread: %v", err)
	}
}

func TestCodexValidationOmitsAppServerOutput(t *testing.T) {
	home := t.TempDir()
	for _, tt := range []struct {
		name, marker string
	}{
		{"early exit", "thread not found in CODEX_HOME"},
		{"rpc error", "invalid thread entry in FAKE_CODEX_THREADS"},
		{"source", "synthetic-parent-thread"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			switch tt.name {
			case "early exit":
				t.Setenv("FAKE_CODEX_EXPECT_HOME", t.TempDir())
			case "rpc error":
				strictFixture(t, map[string]any{chatA: nil})
			case "source":
				strictFixture(t, map[string]any{chatA: map[string]string{"parent": tt.marker}})
			}
			err := (&Adapter{}).validate(t.Context(), chatA, home)
			if err == nil || strings.Contains(err.Error(), tt.marker) {
				t.Fatal("expected a validation error without the app-server output")
			}
		})
	}
}

func TestCodexQueueDoesNotDiscloseMessageFromStderr(t *testing.T) {
	home := t.TempDir()
	strictFixture(t, map[string]any{chatA: map[string]string{"home": home}})
	t.Setenv("FAKE_CODEX_QUEUE_ECHO", "1")
	for _, private := range []string{"synthetic-private-echo subagent", "synthetic-private-echo thread not found"} {
		confirmed, err := (&Adapter{}).Hand(t.Context(), delivery.Handover{SessionID: chatA, CodexHome: home, Bundle: private})
		if confirmed || err == nil {
			t.Fatal("the failed queue invocation was accepted")
		}
		if strings.Contains(err.Error(), private) {
			t.Fatal("queue error exposed the message returned by the process")
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Error("echoed content changed the queue failure category")
		}
	}
	if got := queueLog(t, "FAKE_CODEX_CALLS"); !reflect.DeepEqual(got, []queueEntry{{Thread: chatA}, {Thread: chatA}}) {
		t.Fatal("expected both failed invocations to the selected thread")
	}
	if got := queueLog(t, "FAKE_CODEX_LOG"); len(got) != 0 {
		t.Fatal("failed invocation queued a message")
	}
}

func TestCodexQueueAtBundleLimit(t *testing.T) {
	home := t.TempDir()
	strictFixture(t, map[string]any{chatA: map[string]string{"home": home}})
	a := &Adapter{}
	// Both bodies fill the UTF-8 bundle budget. The escaped ASCII argument also
	// exceeds the Windows limit for the full UTF-16 command line.
	unicodeBundle := strings.Repeat("ж", delivery.BundleLimit/len("ж"))
	confirmed, err := a.Hand(t.Context(), delivery.Handover{SessionID: chatA, CodexHome: home, Bundle: unicodeBundle})
	if !confirmed || err != nil {
		t.Fatalf("queue Unicode bundle at byte limit: confirmed %v, %v", confirmed, err)
	}
	asciiBundle := strings.Repeat("\"", delivery.BundleLimit)
	confirmed, err = a.Hand(t.Context(), delivery.Handover{SessionID: chatA, CodexHome: home, Bundle: asciiBundle})
	want := []queueEntry{{Thread: chatA, Message: unicodeBundle}}
	if runtime.GOOS == "windows" {
		if confirmed || err == nil {
			t.Fatal("oversized Windows command line was accepted")
		}
	} else {
		if !confirmed || err != nil {
			t.Fatalf("queue escaped bundle at byte limit: confirmed %v, %v", confirmed, err)
		}
		want = append(want, queueEntry{Thread: chatA, Message: asciiBundle})
	}
	if got := queueLog(t, "FAKE_CODEX_LOG"); !reflect.DeepEqual(got, want) {
		t.Fatal("queue truncated or altered a bundle")
	}
}

func TestCodexFixtureMissingDoesNotFallBack(t *testing.T) {
	moved := fakePath + ".hidden"
	if err := os.Rename(fakePath, moved); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Rename(moved, fakePath); err != nil {
			t.Error(err)
		}
	})
	a := &Adapter{}
	if _, err := a.Version(t.Context()); err == nil || a.HasQueue(t.Context()) {
		t.Fatal("Codex was found outside the isolated PATH")
	}
	if err := a.Validate(t.Context(), chatA); err == nil {
		t.Fatal("thread validation ran outside the isolated PATH")
	}
	confirmed, err := a.Hand(t.Context(), delivery.Handover{SessionID: chatA, Bundle: "message"})
	if confirmed || err == nil {
		t.Fatal("queue accepted a message without the fixture")
	}
}

func TestCodexRejectsWindowsScriptWrappers(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows executable search only")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".CMD;.BAT;.PS1;.EXE")
	raw, err := os.ReadFile(filepath.Clean(fakePath))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex.cmd", "codex.bat", "codex.ps1", "codex.exe.cmd"} {
		t.Run(name, func(t *testing.T) {
			// A native image under the wrapper name could reveal a wrong launch
			// even on a runner which can't execute a script directly.
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, raw, 0o600); err != nil { //nolint:gosec // Fixed fixture names inside t.TempDir.
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(path) })
			a := &Adapter{}
			if _, err := a.Version(t.Context()); err == nil || a.HasQueue(t.Context()) {
				t.Fatal("Codex wrapper passed executable checks")
			}
			if err := a.Validate(t.Context(), chatA); err == nil {
				t.Fatal("thread validation used a Codex wrapper")
			}
			confirmed, err := a.Hand(t.Context(), delivery.Handover{SessionID: chatA, Bundle: "message"})
			if confirmed || err == nil {
				t.Fatal("queue used a Codex wrapper")
			}
		})
	}
}

func TestVersionAndQueueCommand(t *testing.T) {
	a := &Adapter{}
	v, err := a.Version(context.Background())
	if err != nil || v != "codex-cli 0.159.3" {
		t.Fatalf("Version = %q, %v", v, err)
	}
	if !a.HasQueue(context.Background()) {
		t.Fatal("HasQueue = false")
	}
}

func TestQueueErrorsAreClassifiedByWhatCodexPrinted(t *testing.T) {
	cause := errors.New("exit status 1")
	const private = "synthetic-stderr-marker"
	tests := []struct {
		stderr string
		want   error
	}{
		{"Error: failed to queue session message: thread/queue/add failed: failed to read thread: invalid thread-store request: no rollout found for thread id 019a (code -32603)", delivery.ErrTargetAbsent},
		{"Error: failed to queue session message: thread not found: 019a", delivery.ErrTargetAbsent},
		{"Error: No active session found matching 'x'.", delivery.ErrTargetAbsent},
		{"Error: direct app-server input is not allowed for unloaded spawned sub-agents", delivery.ErrSubAgent},
		{"Error: the local app-server daemon does not support thread/queue/add; update or restart it", nil},
	}
	for _, tt := range tests {
		err := queueError(tt.stderr+" "+private, cause)
		if strings.Contains(err.Error(), private) {
			t.Error("queue error exposed stderr")
		}
		if tt.want == nil {
			if errors.Is(err, delivery.ErrTargetAbsent) || errors.Is(err, delivery.ErrSubAgent) {
				t.Errorf("%q classified as %v", tt.stderr, err)
			}
			continue
		}
		if !errors.Is(err, tt.want) {
			t.Errorf("%q = %v, want %v", tt.stderr, err, tt.want)
		}
	}
}
