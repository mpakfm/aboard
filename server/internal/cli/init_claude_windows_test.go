package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/delivery"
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
	data, err := os.ReadFile(filepath.Clean(path))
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

func TestWindowsClaudeSetupKeepsInstalledProjectScope(t *testing.T) {
	a, env, h := windowsClaudeInitApp(t, "2.1.312")
	ctx := t.Context()
	if err := runInit(ctx, a, []string{"--yes", "--harness", "claude-code", "--scope", "project"}); err != nil {
		t.Fatal(err)
	}
	project := a.hooksFile(h, scopeProject)
	global := a.hooksFile(h, scopeGlobal)
	before := readClaudeTestFile(t, project)
	env["ABOARD_SESSION"] = "claude-code:project-setup"
	fakeDaemonAnswering(t, a, func(req delivery.Request) delivery.Response {
		if req.Op != delivery.OpAgents || req.Harness != "claude-code" || req.Session != "project-setup" {
			t.Errorf("unexpected setup request: %+v", req)
		}
		return delivery.Response{V: delivery.ProtocolVersion}
	})
	exe := a.hookExe()
	for range 2 {
		next, err := a.setupHarness(ctx, exe)
		if err != nil || next == nil || next.Command != "aboard init --harness claude-code --scope project" {
			t.Fatalf("setup did not keep project scope: next=%+v err=%v", next, err)
		}
		if _, err := os.Stat(filepath.Dir(global)); !os.IsNotExist(err) {
			t.Fatalf("setup wrote global files: %v", err)
		}
		if got := readClaudeTestFile(t, project); got != before {
			t.Fatal("setup changed existing project settings")
		}
	}
	putClaudeTestFile(t, global, before)
	if _, err := a.setupHarness(ctx, exe); err == nil || asError(err).Code != "claude_hooks_conflict" {
		t.Fatalf("setup accepted hooks in both scopes: %v", err)
	}
}

func TestWindowsClaudeSetupAcceptsUserOwnedInstallerACL(t *testing.T) {
	a, _, _ := windowsClaudeInitApp(t, "2.1.312")
	exe := a.hookExe()
	putClaudeTestFile(t, exe, "fixture")
	setClaudeTestDACL(t, exe, `(A;;FA;;;SY)(A;;FA;;;BA)`)
	out := newSetupOutput(serverRef{})
	path, ok, err := a.setupInstalled(&out)
	if err != nil || !ok || path != exe || out.Steps[0].State != "complete" {
		t.Fatalf("setup refused the installed executable: path=%q ok=%v err=%v", path, ok, err)
	}
}

func TestWindowsClaudeHookProfileGuardBeforeOpeningState(t *testing.T) {
	a, env, _ := windowsClaudeInitApp(t, "2.1.312")
	for _, home := range []string{"", env["ABOARD_HOME"]} {
		env["ABOARD_HOME"] = home
		expected, err := resolvePaths(a.env.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		env[claudeProfileEnv] = claudeProfileID(expected)
		env["ABOARD_HOME"] = filepath.Join(env["USERPROFILE"], "other-profile")
		release := a.guardProfile()
		_, err = a.paths()
		release()
		if err == nil || !strings.Contains(err.Error(), "different Aboard profiles") {
			t.Fatalf("session start without a session marker accepted the other profile: %v", err)
		}
		if _, err := os.Stat(env["ABOARD_HOME"]); !os.IsNotExist(err) {
			t.Fatalf("mismatch touched the other profile: %v", err)
		}
	}
}

func setClaudeTestDACL(t *testing.T, path, extra string) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")" + extra)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	return claudeTestDACL(t, path)
}

func claudeTestDACL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func TestWindowsClaudeSettingsRetainProtectedDACL(t *testing.T) {
	a, _, h := windowsClaudeInitApp(t, "2.1.312")
	path := a.hooksFile(h, scopeGlobal)
	putClaudeTestFile(t, path, `{"model":"example"}`)
	setClaudeTestDACL(t, filepath.Dir(path), `(A;OICI;GR;;;WD)`)
	acl := setClaudeTestDACL(t, path, "")
	if err := runInit(t.Context(), a, []string{"--yes", "--harness", "claude-code"}); err != nil {
		t.Fatal(err)
	}
	if got := claudeTestDACL(t, path); got != acl {
		t.Fatalf("init changed the settings DACL: got %q, want %q", got, acl)
	}
	m := a.loadManifest()
	files, err := a.planUninstall(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.applyUninstall(files, &m); err != nil {
		t.Fatal(err)
	}
	if got := claudeTestDACL(t, path); got != acl || !strings.Contains(readClaudeTestFile(t, path), "example") {
		t.Fatalf("uninstall changed the settings protection or discarded user settings: %q", got)
	}
}

func TestWindowsClaudeSettingsPinsDirectoriesAgainstReplacement(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "project")
	dir := filepath.Join(parent, ".claude")
	putClaudeTestFile(t, filepath.Join(dir, "settings.local.json"), `{}`)
	release, err := pinClaudeSettingsDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{parent, dir} {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			release()
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err == nil {
			_ = windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			release()
			t.Fatalf("DELETE for %s while pinned: %v", path, err)
		}
		if err := os.Rename(path, path+"-replacement"); err == nil {
			release()
			t.Fatalf("renamed %s while pinned", path)
		}
	}
	release()
	if err := os.Rename(parent, parent+"-replacement"); err != nil {
		t.Fatalf("parent still pinned after release: %v", err)
	}
}

func TestWindowsClaudeSettingsRefuseUnsafePaths(t *testing.T) {
	for _, setup := range []string{"shared-directory", "shared-file", "hardlink"} {
		t.Run(setup, func(t *testing.T) {
			a, _, h := windowsClaudeInitApp(t, "2.1.312")
			path := a.hooksFile(h, scopeGlobal)
			const original = `{"model":"example"}`
			switch setup {
			case "shared-directory":
				putClaudeTestFile(t, path, original)
				setClaudeTestDACL(t, path, "")
				setClaudeTestDACL(t, filepath.Dir(path), `(A;OICI;GW;;;WD)`)
			case "shared-file":
				putClaudeTestFile(t, path, original)
				setClaudeTestDACL(t, path, `(A;;GW;;;WD)`)
			case "hardlink":
				linkTarget := filepath.Join(filepath.Dir(path), "other.json")
				putClaudeTestFile(t, linkTarget, original)
				if err := os.Link(linkTarget, path); err != nil {
					t.Fatal(err)
				}
			}
			if err := runInit(t.Context(), a, []string{"--yes", "--harness", "claude-code"}); err == nil {
				t.Fatal("init accepted unsafe settings")
			}
			if _, err := a.planUninstall(a.loadManifest()); err == nil {
				t.Fatal("uninstall accepted unsafe settings")
			}
			if got := readClaudeTestFile(t, path); got != original {
				t.Fatalf("unsafe settings were changed: %q", got)
			}
		})
	}
}
