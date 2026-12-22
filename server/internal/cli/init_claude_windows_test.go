package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/harness"
)

type testClaudeWindowsVersion struct {
	harness.Harness
	version string
}

func (h testClaudeWindowsVersion) Version(context.Context, harness.Env) string { return h.version }
func (testClaudeWindowsVersion) Detected(harness.Env) bool                     { return true }

func (testClaudeWindowsVersion) InstalledChecks(context.Context, harness.Env) ([]harness.CheckResult, bool) {
	return nil, true
}

func windowsClaudeInitApp(t *testing.T, version string) (*app, map[string]string, harness.Harness) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "Windows profile")
	bash := filepath.Join(root, "Git for Windows", "bash.exe")
	putClaudeTestFile(t, bash, "fixture")
	getenv := map[string]string{
		"USERPROFILE": home, "LOCALAPPDATA": filepath.Join(root, "app data"),
		"ABOARD_HOME": filepath.Join(root, "Профиль $(x) & ' value"), "CLAUDE_CODE_GIT_BASH_PATH": bash,
	}
	exe := filepath.Join(root, "Программа & (64) ' $client", "aboard.exe")
	h := testClaudeWindowsVersion{Harness: harnessNamed(t, "claude-code"), version: version}
	a := &app{harnesses: harness.Set{h}, env: Env{
		Dir: filepath.Join(root, "Проект & test"), Stdin: strings.NewReader(""),
		Stdout: io.Discard, Stderr: io.Discard,
		Getenv:     func(name string) string { return getenv[name] },
		Executable: func() (string, error) { return exe, nil },
	}}
	return a, getenv, h
}

func putClaudeTestFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readClaudeTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWindowsClaudeInitDoctorAndUninstall(t *testing.T) {
	for _, scope := range []string{scopeGlobal, scopeProject} {
		t.Run(scope, func(t *testing.T) {
			ctx := context.Background()
			a, env, h := windowsClaudeInitApp(t, "2.1.312 (Claude Code)")
			if scope == scopeProject {
				env["CLAUDE_CONFIG_DIR"] = filepath.Join(env["USERPROFILE"], "custom Claude config")
			}
			path := a.hooksFile(h, scope)
			wantFolder := filepath.Join(env["USERPROFILE"], ".claude")
			if scope == scopeProject {
				wantFolder = filepath.Join(a.env.Dir, ".claude")
				if got := a.hooksFile(h, scopeGlobal); got != filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json") {
					t.Fatalf("global custom settings path = %q", got)
				}
			}
			if filepath.Dir(path) != wantFolder {
				t.Fatalf("settings file = %q", path)
			}
			putClaudeTestFile(t, path, `{"model":"example","permissions":{"deny":["Read(sample)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo aboard hook claude-code stop"}]}]}}`)
			args := []string{"--harness", "claude-code", "--scope", scope, "--yes"}
			if err := runInit(ctx, a, args); err != nil {
				t.Fatal(err)
			}
			settings := readClaudeTestFile(t, path)
			for _, want := range []string{`"model": "example"`, `"matcher": "Bash|PowerShell"`, `"shell": "bash"`, `"onFailure": "block"`, `"asyncRewake": true`, `echo aboard hook claude-code stop`} {
				if !strings.Contains(settings, want) {
					t.Errorf("settings missing %s", want)
				}
			}
			if strings.Contains(settings, "Bash(aboard *)") {
				t.Fatal("init --yes granted implicit tool permission")
			}
			skill, _ := a.item(h, scope, harness.ItemSkill)
			if got := readClaudeTestFile(t, skill.Path); got != string(skill.Data) {
				t.Fatal("installed skill differs")
			}
			if err := runInit(ctx, a, args); err != nil || readClaudeTestFile(t, path) != settings {
				t.Fatalf("repeat init changed settings: %v", err)
			}
			if checks := a.checkHarness(ctx, h); !slices.ContainsFunc(checks, func(check doctorCheck) bool { return check.Name == "claude_hooks" && check.Level == levelOK }) {
				t.Fatalf("doctor didn't recognize setup: %+v", checks)
			}
			if err := runInit(ctx, a, append(args, "--allow-commands")); err != nil || !strings.Contains(readClaudeTestFile(t, path), "Bash(aboard *)") {
				t.Fatalf("explicit consent didn't add the Bash rule: %v", err)
			}
			m := a.loadManifest()
			files, err := a.planUninstall(m)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.applyUninstall(files, &m); err != nil {
				t.Fatal(err)
			}
			settings = readClaudeTestFile(t, path)
			if strings.Contains(settings, "Bash(aboard *)") || strings.Contains(settings, "asyncRewake") || !strings.Contains(settings, "Read(sample)") || !strings.Contains(settings, "echo aboard hook claude-code stop") {
				t.Fatalf("uninstall did not preserve the user's settings and hooks: %s", settings)
			}
			if _, err := os.Stat(skill.Path); !os.IsNotExist(err) {
				t.Fatalf("uninstall left the owned skill: %v", err)
			}
		})
	}
}

func TestWindowsClaudeInitRejectsAnotherProfileBeforeWriting(t *testing.T) {
	ctx := context.Background()
	a, env, h := windowsClaudeInitApp(t, "2.1.312")
	if err := runInit(ctx, a, []string{"--yes", "--harness", "claude-code"}); err != nil {
		t.Fatal(err)
	}
	path := a.hooksFile(h, scopeGlobal)
	before := readClaudeTestFile(t, path)
	env["ABOARD_HOME"] = filepath.Join(env["USERPROFILE"], "other aboard profile")
	if err := runInit(ctx, a, []string{"--yes", "--scope", scopeProject, "--harness", "claude-code", "--allow-commands"}); err == nil || asError(err).Code != "claude_hooks_conflict" {
		t.Fatalf("expected profile conflict, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.env.Dir, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("conflicting init changed project files: %v", err)
	}
	if files, err := a.planUninstall(a.loadManifest()); err != nil || len(files) != 0 {
		t.Fatalf("uninstall planned changes for another profile: %+v, %v", files, err)
	}
	if readClaudeTestFile(t, path) != before {
		t.Fatal("conflicting profile modified the settings")
	}
}

func TestWindowsClaudeInitChecksVersionBeforeWriting(t *testing.T) {
	for _, version := range []string{"", "2.1.311"} {
		a, _, h := windowsClaudeInitApp(t, version)
		err := runInit(context.Background(), a, []string{"--yes", "--harness", "claude-code"})
		if err == nil || asError(err).Code != "claude_hooks_unsupported" {
			t.Fatalf("version %q: expected unsupported hooks, got %v", version, err)
		}
		if _, err := os.Stat(a.hooksFile(h, scopeGlobal)); !os.IsNotExist(err) {
			t.Fatalf("version %q: init changed settings: %v", version, err)
		}
	}
}
