//go:build windows_e2e

package windows

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	codexA  = "019a0000-0000-7000-8000-0000000000a1"
	codexB  = "019a0000-0000-7000-8000-0000000000b1"
	child   = "019a0000-0000-7000-8000-0000000000c1"
	swapped = "019a0000-0000-7000-8000-0000000000d1"
)

// Only the test process runs Go. The CLI, daemon and their children get
// a PATH containing just the fixture, even if Codex is installed on the host.
func TestNativeCodex(t *testing.T) {
	if !filepath.IsAbs(os.Getenv("ABOARD_TEST_BINARY")) {
		t.Fatal("ABOARD_TEST_BINARY must name an absolute path to the native CLI")
	}
	dir := filepath.Join(t.TempDir(), "Стенд Codex & (test)")
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-buildvcs=false", "-o", exe, "../fakecodex") //nolint:gosec // Fixed Go package and a test-owned output path.
	if err := cmd.Run(); err != nil {
		t.Fatalf("building the native Codex fixture: %v", err)
	}
	t.Run("threads", func(t *testing.T) {
		p := codexProfile(t, dir)
		a, b := pairCodex(t, p)
		testCodexThreads(t, p, a, b)
	})
	t.Run("queue rejection", func(t *testing.T) {
		p := codexProfile(t, dir)
		p.env = append(p.env, "FAKE_CODEX_QUEUE_ECHO=1")
		a, b := pairCodex(t, p)
		const marker = "private-queue-error-marker"
		a.run("say", "--to", "@reviewer", marker)
		eventually(t, "a rejected handoff to be logged", func() bool {
			log, err := os.ReadFile(filepath.Join(p.state, "state", "daemon.log"))
			if err != nil {
				t.Fatal("cannot read the test daemon log")
			}
			if bytes.Contains(log, []byte(marker)) {
				t.Fatal("the queue echoed a message into the daemon log")
			}
			return bytes.Contains(log, []byte("delivery failed"))
		})
		if !b.unread(marker) {
			t.Fatal("a rejected queue entry was acknowledged")
		}
		for _, command := range []string{"status", "doctor"} {
			r := b.invoke(t.Context(), b.bin, "", command, "--json")
			if r.code < 0 || !json.Valid(r.stdout) || bytes.Contains(r.stdout, []byte(marker)) || bytes.Contains(r.stderr, []byte(marker)) {
				t.Fatalf("invalid or unredacted %s output", command)
			}
		}
	})
}

func codexProfile(t *testing.T, dir string) *profile {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Два чата")
	p := newProfile(t, root, os.Getenv("ABOARD_TEST_BINARY"), "codex", loopbackAddress(t))
	p.env = append(p.env, "PATH="+dir, "PATHEXT=.EXE", "FAKE_CODEX_STRICT=1",
		"FAKE_CODEX_THREADS="+filepath.Join(p.dir, "threads.json"),
		"FAKE_CODEX_CALLS="+filepath.Join(p.dir, "calls.jsonl"),
		"FAKE_CODEX_LOG="+filepath.Join(p.dir, "accepted.jsonl"))
	p.writeThreads(false)
	return p
}

func (p *profile) writeThreads(unloaded bool) {
	p.t.Helper()
	home := filepath.Join(filepath.Dir(p.state), "home", "codex")
	raw, err := json.Marshal(map[string]any{
		codexA:  map[string]any{"home": home, "unloaded": unloaded},
		codexB:  map[string]any{"home": home},
		child:   map[string]any{"parent": codexB},
		swapped: map[string]any{"reply_id": codexA},
	})
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.dir, "threads.json"), raw, 0o600); err != nil { //nolint:gosec // The project was created under t.TempDir by newProfile.
		p.t.Fatal(err)
	}
}

func (p *profile) thread(id string) *profile {
	s := p.terminal()
	s.id = id
	s.session = []string{"CODEX_THREAD_ID=" + id, "CODEX_SESSION_ID=" + id}
	return s
}

func (p *profile) codexHook(command, event, source string) {
	p.t.Helper()
	r := p.invoke(p.t.Context(), p.bin, p.hookInput(event, source), "hook", "codex", command)
	if r.code != 0 || len(r.stderr) != 0 {
		p.t.Fatalf("Codex %s hook: %s", event, r.failure())
	}
}

func pairCodex(t *testing.T, p *profile) (a, b *profile) {
	t.Helper()
	p.run("up", "--json")
	a, b = p.thread(codexA), p.thread(codexB)
	a.codexHook("session-start", "SessionStart", "startup")
	var pair struct {
		Join struct {
			Line string `json:"line"`
		} `json:"join"`
	}
	readJSON(t, "pair", a.run("pair", "writer-reviewer", "--board", "codex-native", "--name", "writer", "--json"), &pair)
	b.codexHook("session-start", "SessionStart", "startup")
	b.run("join", pair.Join.Line, "--name", "reviewer", "--json")
	sa, sb := a.status(), b.status()
	if sa.Agent != "writer" || sb.Agent != "reviewer" || sa.Daemon.PID == 0 || sa.Daemon.PID != sb.Daemon.PID {
		t.Fatal("the two threads did not bind separate seats on the same daemon")
	}
	return a, b
}

func testCodexThreads(t *testing.T, p, a, b *profile) {
	for _, tc := range []struct{ id, home, code string }{
		{swapped, "", "harness_unavailable"},
		{child, "", "codex_subagent_target"},
		{codexA, filepath.Join(p.dir, "other home"), "codex_target_absent"},
	} {
		s := p.thread(tc.id)
		if tc.home != "" {
			s.session = append(s.session, "CODEX_HOME="+tc.home)
		}
		r := s.invoke(t.Context(), p.bin, "", "resume", "reviewer", "--json")
		var result struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		readJSON(t, "resume", r.stdout, &result)
		if r.code != 1 || result.Error.Code != tc.code {
			t.Fatalf("expected refusal %s, got %s", tc.code, r.failure())
		}
	}
	if a.status().Agent != "writer" || b.status().Agent != "reviewer" {
		t.Fatal("a refused binding displaced a root thread")
	}
	const (
		first  = "маркер-один"
		reply  = "reply-while-both-open"
		held   = "marker-for-closed-A"
		second = "marker-for-open-B"
	)
	b.run("say", "--to", "@writer", first)
	eventually(t, "A to acknowledge its bundle", func() bool { return !p.unreadBy("writer", first) })
	a.run("say", "--to", "@reviewer", reply)
	eventually(t, "B to acknowledge its bundle", func() bool { return !b.unread(reply) })
	// An explicit end takes A out of service while its history still
	// exists. B stays open in the very same project and process.
	a.codexHook("end", "SessionEnd", "")
	p.writeThreads(true)
	b.run("say", "--to", "@writer", held)
	p.run("say", "--as", "writer", "--to", "@reviewer", second)
	eventually(t, "B to acknowledge while A is closed", func() bool { return !b.unread(second) })
	if !p.unreadBy("writer", held) {
		t.Fatal("closed A lost its unread message")
	}
	checkCodexQueue(t, p, []string{codexA, codexB, codexB}, []string{first, reply, second})
	p.writeThreads(false)
	a.codexHook("session-start", "SessionStart", "resume")
	eventually(t, "A to acknowledge after resume", func() bool { return !p.unreadBy("writer", held) })
	checkCodexQueue(t, p, []string{codexA, codexB, codexB, codexA}, []string{first, reply, second, held})
}

func checkCodexQueue(t *testing.T, p *profile, ids, markers []string) {
	t.Helper()
	for _, file := range []string{"calls.jsonl", "accepted.jsonl"} {
		raw, err := os.ReadFile(filepath.Join(p.dir, file)) //nolint:gosec // Only these two fixed fixture logs in the test project.
		if err != nil {
			t.Fatal("missing Codex fixture evidence")
		}
		lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
		if len(lines) != len(ids) {
			t.Fatalf("%s recorded %d entries, want %d", file, len(lines), len(ids))
		}
		for i, line := range lines {
			var entry struct {
				Thread  string `json:"thread"`
				Message string `json:"message"`
			}
			readJSON(t, "queue log", line, &entry)
			if entry.Thread != ids[i] {
				t.Fatalf("queue entry %d reached the wrong thread", i)
			}
			for j, marker := range markers {
				want := 0
				if file == "accepted.jsonl" && j == i {
					want = 1
				}
				if strings.Count(entry.Message, marker) != want {
					t.Fatalf("unexpected message content at queue entry %d", i)
				}
			}
		}
	}
}
