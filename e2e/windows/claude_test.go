//go:build windows_e2e

package windows

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Use the test binary as a native version and login probe. No real Claude
// executable or user profile is visible to any of the test clients.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe") == "claude" && os.Getenv("ABOARD_TEST_CLAUDE") == "1" {
		switch strings.Join(os.Args[1:], " ") {
		case "--version":
			fmt.Println("2.1.312 (Claude Code)")
		case "auth status":
			fmt.Println(`{"loggedIn":true}`)
		default:
			os.Exit(runSwarmClaudeFixture(os.Args[1:]))
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func (p *profile) hook(event, input string) commandResult {
	if p.hooks == nil {
		return p.invoke(p.t.Context(), p.bin, input, "hook", "claude-code", event)
	}
	command := p.hooks[event]
	return p.invoke(p.t.Context(), os.Getenv("ABOARD_TEST_BASH"), input, "--noprofile", "--norc", "-c", command)
}

func (p *profile) claudeSettings() string {
	return filepath.Join(filepath.Dir(p.state), "home", "claude", "settings.json")
}

func (p *profile) installClaude() {
	t := p.t
	t.Helper()
	bin := filepath.Join(filepath.Dir(p.state), "empty-path")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Clean(exe))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bin, "claude.exe"), data, 0o700); err != nil { //nolint:gosec // Test executable in the isolated PATH.
		t.Fatal(err)
	}
	p.env = append(p.env, "ABOARD_TEST_CLAUDE=1", "CLAUDE_CODE_GIT_BASH_PATH="+os.Getenv("ABOARD_TEST_BASH"))
	settings := p.claudeSettings()
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	seed := []byte(`{"env":{"KEEP":"preserve-me"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo aboard hook claude-code stop"}]}]}}`)
	if err := os.WriteFile(settings, seed, 0o600); err != nil {
		t.Fatal(err)
	}
	var first []byte
	for i := range 2 {
		p.run("init", "--harness", "claude-code", "--scope", "global", "--yes", "--json")
		raw, err := os.ReadFile(filepath.Clean(settings))
		if err != nil {
			t.Fatal(err)
		}
		if i != 0 && !bytes.Equal(raw, first) {
			t.Fatal("init is not idempotent")
		}
		first = raw
	}
	if !bytes.Contains(first, []byte("preserve-me")) || !bytes.Contains(first, []byte("echo aboard hook")) || bytes.Contains(first, []byte("Bash(aboard")) {
		t.Fatal("init changed unrelated settings or granted permission")
	}
	var got struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command, Shell, OnFailure string
				AsyncRewake               bool
			} `json:"hooks"`
		} `json:"hooks"`
	}
	readJSON(t, "init settings", first, &got)
	p.hooks = map[string]string{}
	for event, groups := range got.Hooks {
		for _, group := range groups {
			for _, handler := range group.Hooks {
				if handler.Command == "echo aboard hook claude-code stop" {
					continue
				}
				_, arg, found := strings.Cut(handler.Command, " hook claude-code ")
				if !found || handler.Shell != "bash" || p.hooks[arg] != "" {
					t.Fatalf("unexpected or duplicate %s hook", event)
				}
				if (arg == "stop" || arg == "resume-wait") && !handler.AsyncRewake {
					t.Fatal("wake hook is synchronous")
				}
				if arg == "pre-tool" && (group.Matcher != "Bash|PowerShell" || handler.OnFailure != "block") {
					t.Fatal("incomplete tool guard")
				}
				p.hooks[arg] = handler.Command
			}
		}
	}
	for _, event := range []string{"session-start", "resume-wait", "stop", "pre-tool", "end", "prompt", "tool"} {
		if p.hooks[event] == "" {
			t.Fatalf("missing installed hook %s", event)
		}
	}
}

func (p *profile) checkClaudeTools(want cliStatus) {
	t := p.t
	t.Helper()
	bash, powershell := os.Getenv("ABOARD_TEST_BASH"), os.Getenv("ABOARD_TEST_POWERSHELL")
	envFile := filepath.Join(p.dir, "hook-startup.env")
	tool := *p
	tool.env = append(append([]string{}, p.env...), "ABOARD_TEST_CLI="+filepath.ToSlash(p.bin), "CLAUDE_ENV_FILE="+filepath.ToSlash(envFile))
	// Source the exact SessionStart output instead of supplying our parsed values.
	tool.session = []string{"CODEX_THREAD_ID=outer-thread"}
	r := tool.invoke(t.Context(), bash, "", "--noprofile", "--norc", "-c", `source "$CLAUDE_ENV_FILE" && exec "$ABOARD_TEST_CLI" status --json`)
	var got cliStatus
	if r.code != 0 {
		t.Fatal("sourcing SessionStart:", r.failure())
	}
	readJSON(t, "sourced status", r.stdout, &got)
	if got != want {
		t.Fatal("session-start selected another board or daemon")
	}
	tool.session = p.session
	for _, shell := range []string{"Bash", "PowerShell"} {
		line := `"$ABOARD_TEST_CLI" say --json never-send`
		if shell == "PowerShell" {
			line = `& $env:ABOARD_TEST_CLI say --json never-send`
		}
		input, _ := json.Marshal(map[string]any{"session_id": p.id, "agent_id": "worker-1", "hook_event_name": "PreToolUse", "tool_name": shell, "tool_input": map[string]string{"command": line}})
		guard := p.hook("pre-tool", string(input))
		if guard.code != 0 || bytes.Contains(guard.stdout, []byte("permissionDecision")) {
			t.Fatalf("%s guard failed", shell)
		}
		var out struct {
			HookSpecificOutput struct{ UpdatedInput struct{ Command string } }
		}
		readJSON(t, "pre-tool", guard.stdout, &out)
		command := out.HookSpecificOutput.UpdatedInput.Command
		if !strings.HasSuffix(command, line) || !strings.Contains(command, "ABOARD_SUBAGENT") {
			t.Fatalf("%s command not marked", shell)
		}
		if shell == "PowerShell" {
			r = tool.invoke(t.Context(), powershell, "", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", command+"; exit $LASTEXITCODE")
		} else {
			r = tool.invoke(t.Context(), bash, "", "--noprofile", "--norc", "-c", command)
		}
		if r.code != 1 || !bytes.Contains(r.stdout, []byte("subagent_without_seat")) {
			t.Fatalf("%s allowed a subagent to write: %s", shell, r.failure())
		}
	}
	if r := p.hook("pre-tool", "{"); r.code != 2 {
		t.Fatal("malformed subagent guard input was not blocked")
	}
	subagent := *p
	subagent.session = append(append([]string{}, p.session...), "ABOARD_SUBAGENT=worker-1")
	if result := subagent.hook("end", p.hookInput("SessionEnd", "")); result.code != 0 {
		t.Fatal("unexpected hook failure")
	}
	var diag struct {
		Open int `json:"open_sessions"`
	}
	readJSON(t, "daemon status", p.terminal().run("daemon", "status", "--json"), &diag)
	if diag.Open != 1 {
		t.Fatal("a subagent closed its parent's session")
	}
	mismatch := *p
	mismatch.session = append(append([]string{}, p.session...), "ABOARD_HOME="+filepath.Join(p.dir, "wrong-profile"))
	if r := mismatch.invoke(t.Context(), p.bin, "", "status", "--json"); r.code == 0 || !bytes.Contains(r.stdout, []byte("different Aboard profiles")) {
		t.Fatal("another profile inherited the session")
	}
	wrong := filepath.Join(p.dir, "unrelated")
	envFile = filepath.Join(p.dir, "unexpected.env")
	mismatch.session = []string{"ABOARD_HOME=" + wrong, "CLAUDE_ENV_FILE=" + envFile}
	_ = mismatch.hook("session-start", p.hookInput("SessionStart", "startup"))
	for _, path := range []string{wrong, envFile} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("another profile used the installed session hook")
		}
	}
}

func (p *profile) removeClaude() {
	t := p.t
	if r := p.hook("end", p.hookInput("SessionEnd", "")); r.code != 0 {
		t.Fatal("session end:", r.failure())
	}
	p.terminal().run("uninstall", "--yes", "--json")
	data, err := os.ReadFile(filepath.Clean(p.claudeSettings()))
	if err != nil || !bytes.Contains(data, []byte("preserve-me")) || !bytes.Contains(data, []byte("echo aboard hook")) || bytes.Contains(data, []byte("ABOARD_CLAUDE_PROFILE=")) {
		t.Fatal("uninstall did not preserve unrelated settings")
	}
}
