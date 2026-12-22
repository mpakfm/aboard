//go:build windows_e2e

// The native Windows smoke test can also run on Unix with a native aboard binary.
package windows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const commandTimeout = 35 * time.Second

func TestLoopbackDeliveryAcrossProfiles(t *testing.T) {
	source, version := os.Getenv("ABOARD_TEST_BINARY"), os.Getenv("ABOARD_TEST_VERSION")
	if !filepath.IsAbs(source) || version == "" {
		t.Fatal("set ABOARD_TEST_BINARY to the absolute path of a native CLI and ABOARD_TEST_VERSION to its version")
	}
	root := filepath.Join(t.TempDir(), "Проверка & (тест)")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := copyNativeClient(t, root, source)
	addr := loopbackAddress(t)
	_, port, _ := net.SplitHostPort(addr)
	inviteHost := net.JoinHostPort("localhost", port)
	writer := newProfile(t, root, source, "writer", addr)
	reviewer := newProfile(t, root, bin, "reviewer", "127.0.0.1:0")

	if got := strings.TrimSpace(string(writer.run("--version"))); got != "aboard "+version {
		t.Fatal("aboard --version differs from the build version")
	}
	if !bytes.Contains(writer.run("--help"), []byte("status")) {
		t.Fatal("aboard --help omits status")
	}
	if first := reviewer.status(); first.Agent != "" || first.Daemon.PID != 0 {
		t.Fatal("a fresh profile already has an agent or delivery daemon")
	}

	var server struct {
		Started bool   `json:"started"`
		PID     int    `json:"pid"`
		DataDir string `json:"data_dir"`
	}
	readJSON(t, "up", writer.run("up", "--json"), &server)
	if !server.Started || server.PID == 0 || !samePath(server.DataDir, filepath.Join(writer.state, "data")) {
		t.Fatal("up did not start an isolated local server")
	}
	if runtime.GOOS == "windows" {
		reviewer.installClaude("global")
	}
	reviewerPID := startConcurrentClients(t, reviewer)
	writer.startSession("writer-session", "startup")
	writer.run("pair", "writer-reviewer", "--board", "windows-smoke", "--name", "writer", "--json")
	var invite struct {
		Line string `json:"join_line"`
	}
	readJSON(t, "invite", writer.terminal().run("invite", "--board", "windows-smoke", "--guest", "smoke-guest", "--json"), &invite)
	if !strings.HasPrefix(invite.Line, "Join Aboard board windows-smoke on "+inviteHost+" as guest with code ") {
		t.Fatal("invite did not name the smoke board on loopback")
	}
	reviewer.startSession("reviewer-session", "startup")
	reviewer.run("join", invite.Line, "--name", "reviewer", "--json")

	w := writer.status()
	r := reviewer.status()
	if w.Agent != "writer" || r.Agent != "reviewer" || w.Board != "windows-smoke" || r.Board != w.Board ||
		w.Server.URL != "http://"+addr || r.Server.URL != "http://"+inviteHost ||
		w.Daemon.PID == 0 || r.Daemon.PID != reviewerPID || w.Daemon.PID == r.Daemon.PID {
		t.Fatal("profiles did not select distinct agents and daemons on the loopback board")
	}
	for _, profile := range []*profile{writer, reviewer} {
		if _, err := os.Stat(filepath.Join(profile.state, "config", "credentials.json")); err != nil {
			t.Fatal("each profile must have its own credentials file")
		}
	}
	checkShells(t, reviewer, r, version)
	if reviewer.hooks != nil {
		reviewer.checkClaudeTools(r)
	}

	// Rename a live seat in the actual package. The first message still uses
	// the former address. The second uses the current one after recovery.
	var renamed struct {
		MemberID string `json:"member_id"`
		Changed  bool   `json:"changed"`
	}
	readJSON(t, "agent rename", reviewer.run("agent", "rename", "@reviewer", "blue", "--board", "windows-smoke", "--json"), &renamed)
	if renamed.MemberID == "" || !renamed.Changed || reviewer.status().Agent != "blue" {
		t.Fatal("rename lost the live seat")
	}

	// Receiving a bundle is distinct from confirming its turn. Stop the reviewer's
	// daemon in that gap, then resume the session with a new boot before it ran the
	// turn. A new stop on the old boot would instead confirm the turn had run.
	const first = "before-confirmation-marker"
	writer.run("say", "--to", "@reviewer", first)
	requireWake(t, reviewer.stopHook()(), first)
	if !reviewer.unreadBy("blue", first) {
		t.Fatal("delivery was acknowledged before the reviewer's next turn")
	}
	reviewer.down(true)
	if os.Getenv("ABOARD_TEST_PACKAGES") != "" && runtime.GOOS == "windows" {
		// Upgrade and roll back while the journal contains a handed-off,
		// unconfirmed message. The next hook must recover it.
		reviewer.installPackage("new", false)
		reviewer.installPackage("old", false)
	}
	if !reviewer.unreadBy("blue", first) {
		t.Fatal("unconfirmed message was lost when the daemon stopped")
	}
	reviewer.startSession("reviewer-session", "resume")
	requireWake(t, reviewer.hook("resume-wait", reviewer.hookInput("SessionStart", "resume")), first)
	restarted := reviewer.status().Daemon.PID
	if restarted == 0 || restarted == reviewerPID {
		t.Fatal("the hook did not start a new delivery daemon")
	}

	// The next stop confirms the previous bundle and itself waits. Restart while
	// that hook is still open, then deliver to the resumed wait.
	wait := reviewer.stopHook()
	eventually(t, "the previous turn to be acknowledged", func() bool { return !reviewer.unreadBy("blue", first) })
	if os.Getenv("ABOARD_TEST_PACKAGES") != "" && runtime.GOOS == "windows" {
		reviewer.installPackage("new", true)
		if reviewer.status().Daemon.PID != restarted {
			t.Fatal("the installer interrupted a waiting hook")
		}
	}
	reviewer.down(true)
	eventually(t, "the waiting hook to restart the daemon", func() bool {
		// Do not run a command that might itself start a new daemon or
		// require an agent's server selection. The outstanding hook must do it.
		raw, err := os.ReadFile(filepath.Join(reviewer.state, "state", "daemon.pid"))
		if err != nil {
			return false
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		return pid != 0 && pid != restarted
	})
	const second = "after-reconnect-marker"
	if reviewer.status().Agent != "blue" {
		t.Fatal("the reviewer lost its new name across restart")
	}
	writer.run("say", "--to", "@blue", second)
	wake := wait()
	requireWake(t, wake, second)
	if bytes.Contains(wake.stderr, []byte(first)) {
		t.Fatal("the acknowledged message was handed over after reconnecting")
	}
	if current := writer.status(); !current.ServerRunning || current.Daemon.PID != w.Daemon.PID {
		t.Fatal("restarting the reviewer interrupted the writer or loopback server")
	}
	const reply = "reply-from-reviewer-marker"
	reviewer.run("say", "--to", "@writer", reply)
	requireWake(t, writer.stopHook()(), reply)
	if reviewer.hooks != nil {
		reviewer.removeClaude()
	}
}

type profile struct {
	t       *testing.T
	bin     string
	dir     string
	state   string
	env     []string
	session []string
	id      string
	hooks   map[string]string
}

func newProfile(t *testing.T, root, bin, name, addr string) *profile {
	t.Helper()
	base := filepath.Join(root, name)
	home, dir := filepath.Join(base, "home"), filepath.Join(base, "project")
	state, temp := filepath.Join(base, "aboard"), filepath.Join(base, "temp")
	for _, path := range []string{home, dir, temp, filepath.Join(home, "Local"), filepath.Join(home, "Roaming")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Whitelist only Windows process plumbing. In particular, subprocesses receive
	// neither proxy and login variables nor the caller's applications on PATH.
	env := []string{
		"PATH=" + filepath.Join(base, "empty-path"), "NoDefaultCurrentDirectoryInExePath=1",
		"HOME=" + home, "USERPROFILE=" + home, "USER=smoke-owner",
		"APPDATA=" + filepath.Join(home, "Roaming"), "LOCALAPPDATA=" + filepath.Join(home, "Local"),
		"TMP=" + temp, "TEMP=" + temp, "TMPDIR=" + temp,
		"CODEX_HOME=" + filepath.Join(home, "codex"), "CLAUDE_CONFIG_DIR=" + filepath.Join(home, "claude"),
		"ABOARD_HOME=" + state, "ABOARD_LOCAL_ADDR=" + addr, "ABOARD_NO_UPDATE_CHECK=1",
		"ABOARD_EXIT_WITH_PID=" + strconv.Itoa(os.Getpid()),
		"POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off",
	}
	if runtime.GOOS == "windows" {
		drive := filepath.VolumeName(home)
		env = append(env, "HOMEDRIVE="+drive, "HOMEPATH="+strings.TrimPrefix(home, drive))
		for _, k := range []string{"OS", "PROCESSOR_ARCHITECTURE", "PROCESSOR_ARCHITEW6432", "SystemRoot", "SystemDrive", "WINDIR", "COMSPEC", "PATHEXT"} {
			if value := os.Getenv(k); value != "" {
				env = append(env, k+"="+value)
			}
		}
	}
	p := &profile{t: t, bin: bin, dir: dir, state: state, env: env}
	t.Cleanup(func() {
		result := p.terminal().invoke(context.Background(), p.bin, "", "down", "--json")
		if result.code != 0 {
			t.Errorf("%s profile cleanup: %s", name, result.failure())
		}
	})
	return p
}

func (p *profile) terminal() *profile {
	terminal := *p
	terminal.session = nil
	return &terminal
}

func loopbackAddress(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

type commandResult struct {
	stdout []byte
	stderr []byte
	code   int
}

func (r commandResult) failure() string {
	// Never log command arguments, process output, invite lines or server state.
	diagnostic := "exit status " + strconv.Itoa(r.code)
	var response struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(r.stdout, &response); err == nil {
		code := response.Error.Code
		const codeCharacters = "abcdefghijklmnopqrstuvwxyz0123456789_"
		if code != "" && len(code) < 64 && strings.Trim(code, codeCharacters) == "" {
			diagnostic += " (" + code + ")"
			// Only emit a fixed category. Server text and paths stay private.
			for _, label := range []string{"ABOARD_HOME", "ABOARD_SESSION", "ABOARD_LOCAL_ADDR", "private directory belongs", "private file belongs", "no verified owner", "only to the current account", "owner-only access list", "absolute local path", "local drive", "file access control lists", "unexpected file type", "private state", "reparse point", "private profile", "profile", "not valid JSON", "address", "session", "server", "folder", "board", "daemon", "path"} {
				if strings.Contains(response.Error.Message, label) {
					diagnostic += " category " + label
					break
				}
			}
		}
	}
	return diagnostic
}

func (p *profile) invoke(ctx context.Context, exe, input string, args ...string) commandResult {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...) //nolint:gosec // Test-owned CLI or an explicit absolute shell, with fixed test commands.
	cmd.Dir = p.dir
	cmd.Env = append(append([]string{}, p.env...), p.session...)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second
	code := 0
	var exit *exec.ExitError
	if err := cmd.Run(); errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		code = -1
	}
	return commandResult{stdout.Bytes(), stderr.Bytes(), code}
}

func (p *profile) run(args ...string) []byte {
	p.t.Helper()
	r := p.invoke(p.t.Context(), p.bin, "", args...)
	if r.code != 0 {
		p.t.Fatalf("aboard %s: %s", args[0], r.failure())
	}
	return r.stdout
}

func readJSON(t *testing.T, label string, raw []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s did not return valid JSON", label)
	}
}

type cliStatus struct {
	Agent         string `json:"agent"`
	Board         string `json:"board"`
	ServerRunning bool   `json:"server_running"`
	Server        struct {
		URL string `json:"url"`
	} `json:"server"`
	Daemon struct {
		PID int `json:"pid"`
	} `json:"daemon"`
}

func (p *profile) status() cliStatus {
	p.t.Helper()
	var status cliStatus
	readJSON(p.t, "status", p.run("status", "--json"), &status)
	return status
}

func startConcurrentClients(t *testing.T, p *profile) int {
	t.Helper()
	results := make(chan commandResult, 2)
	for range cap(results) {
		go func() { results <- p.invoke(t.Context(), p.bin, "", "daemon", "start", "--json") }()
	}
	var pid int
	for _, result := range [2]commandResult{<-results, <-results} {
		if result.code != 0 {
			t.Fatalf("concurrent daemon start: %s", result.failure())
		}
		var start struct {
			PID int `json:"pid"`
		}
		readJSON(t, "daemon start", result.stdout, &start)
		if start.PID == 0 || (pid != 0 && start.PID != pid) {
			t.Fatal("concurrent clients did not converge on one delivery daemon")
		}
		pid = start.PID
	}
	return pid
}

// startSession and stopHook play the external harness boundary. The hooks run in
// aboard subprocesses and talk to the real daemon and SQLite journal.
func (p *profile) startSession(id, source string) {
	p.t.Helper()
	p.id = id
	p.session = nil
	envFile := filepath.Join(p.dir, "hook-"+source+".env")
	start := p.terminal()
	start.session = []string{"CLAUDE_ENV_FILE=" + envFile, "CODEX_THREAD_ID=outer-thread"}
	r := start.hook("session-start", p.hookInput("SessionStart", source))
	if r.code != 0 {
		p.t.Fatalf("session-start hook: %s", r.failure())
	}
	raw, err := os.ReadFile(filepath.Clean(envFile))
	if err != nil {
		p.t.Fatal("session-start hook did not write the harness environment")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "export "); ok {
			if strings.HasPrefix(v, "ABOARD_CLAUDE_PROFILE=") || v == "CODEX_THREAD_ID=" || v == "ABOARD_SESSION=claude-code:"+id || strings.HasPrefix(v, "ABOARD_BOOT=") {
				p.session = append(p.session, v)
			}
		}
	}
	want := 2
	if runtime.GOOS == "windows" {
		want = 4
	}
	if len(p.session) != want {
		p.t.Fatal("the hook did not set a session and boot for the fixture")
	}
}

func (p *profile) hookInput(event, source string) string {
	data, _ := json.Marshal(struct {
		Session string `json:"session_id"`
		Event   string `json:"hook_event_name"`
		CWD     string `json:"cwd"`
		Source  string `json:"source,omitempty"`
	}{p.id, event, p.dir, source})
	return string(data)
}

func (p *profile) stopHook() func() commandResult {
	done := make(chan struct{})
	var result commandResult
	go func() {
		defer close(done)
		result = p.hook("stop", p.hookInput("Stop", ""))
	}()
	p.t.Cleanup(func() { <-done })
	return func() commandResult {
		<-done
		return result
	}
}

func requireWake(t *testing.T, r commandResult, marker string) {
	t.Helper()
	if r.code != 2 || bytes.Count(r.stderr, []byte(marker)) != 1 {
		t.Fatalf("expected one hook delivery of %s, got %s", marker, r.failure())
	}
}

func (p *profile) down(wantDaemon bool) {
	p.t.Helper()
	var stopped struct {
		Server bool `json:"server_stopped"`
		Daemon bool `json:"daemon_stopped"`
	}
	readJSON(p.t, "down", p.terminal().run("down", "--json"), &stopped)
	if stopped.Server || stopped.Daemon != wantDaemon {
		p.t.Fatal("down did not stop only the reviewer daemon")
	}
}

func (p *profile) unread(marker string) bool {
	return p.unreadBy("reviewer", marker)
}

func (p *profile) unreadBy(agent, marker string) bool {
	p.t.Helper()
	var inbox struct {
		Messages []struct {
			Body string `json:"body"`
		} `json:"messages"`
	}
	readJSON(p.t, "inbox --peek", p.terminal().run("inbox", "--as", agent, "--peek", "--json"), &inbox)
	for _, msg := range inbox.Messages {
		if msg.Body == marker {
			return true
		}
	}
	return false
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for !condition() {
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func copyNativeClient(t *testing.T, root, source string) string {
	t.Helper()
	bin := filepath.Join(root, "aboard")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	raw, err := os.ReadFile(filepath.Clean(source)) //nolint:gosec // The explicit test input is the executable being tested.
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, raw, 0o700); err != nil { //nolint:gosec // Only the owner may run the CLI copy.
		t.Fatal(err)
	}

	return bin
}
