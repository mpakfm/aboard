package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leonidas1712/aboard/server/internal/harness"
)

const windowsClaudeMinVersion = "2.1.312"

func windowsClaude(name string) bool { return runtime.GOOS == "windows" && name == "claude-code" }

func (a *app) initHome() string {
	if runtime.GOOS == "windows" && filepath.IsAbs(a.env.Getenv("USERPROFILE")) {
		return a.env.Getenv("USERPROFILE")
	}
	return a.env.Getenv("HOME")
}

func (a *app) initAtHome() bool {
	if runtime.GOOS == "windows" {
		return sameClaudePath(a.env.Dir, a.initHome())
	}
	return a.env.Dir == a.initHome()
}

type claudeHookOwner struct {
	exe     string
	home    string
	profile string
}

func (a *app) claudeHookOwner(exe string) (claudeHookOwner, error) {
	p, err := a.paths()
	if err != nil {
		return claudeHookOwner{}, err
	}
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), "aboard.exe") {
		return claudeHookOwner{}, newError("invalid_request", "Claude Code needs an absolute path to the installed aboard.exe.", "Run the command using the installed aboard.exe.")
	}
	return claudeHookOwner{exe: exe, home: p.home, profile: claudeProfileID(p)}, nil
}

func (o claudeHookOwner) command(arg string) string {
	// The native CLI checks this marker against its inherited profile before opening it.
	return claudeProfileEnv + "=" + harness.ShellWord(o.profile) + " " + harness.ShellWord(filepath.ToSlash(o.exe)) + " hook claude-code " + arg
}

func (o claudeHookOwner) specs(hooks []harness.Hook) []harness.Hook {
	for i := range hooks {
		h := &hooks[i]
		h.Handler.Command = o.command(h.Arg)
		h.Handler.Options = maps.Clone(h.Handler.Options)
		if h.Handler.Options == nil {
			h.Handler.Options = make(map[string]any)
		}
		h.Handler.Options["shell"] = "bash"
		if h.Arg == "pre-tool" {
			h.Matcher = "Bash|PowerShell"
			h.Handler.Options["onFailure"] = "block"
		}
	}
	return hooks
}

// shellWordPrefix decodes only words produced by harness.ShellWord. It never evaluates
// a settings file's command. The rest starts immediately after the word.
func shellWordPrefix(text string) (word, rest string, ok bool) {
	if !strings.HasPrefix(text, "'") {
		word, _, _ = strings.Cut(text, " ")
		return word, text[len(word):], word != "" && harness.ShellWord(word) == word
	}
	var decoded strings.Builder
	remaining := text[1:]
	for {
		part, after, found := strings.Cut(remaining, "'")
		if !found {
			return "", "", false
		}
		decoded.WriteString(part)
		if !strings.HasPrefix(after, `\''`) {
			word = decoded.String()
			return word, after, harness.ShellWord(word) == text[:len(text)-len(after)]
		}
		decoded.WriteByte('\'')
		remaining = after[3:]
	}
}

func parseClaudeHook(command string) (owner claudeHookOwner, arg string, pinned, ok bool) {
	if value, found := strings.CutPrefix(command, claudeProfileEnv+"="); found {
		profile, rest, valid := shellWordPrefix(value)
		if !valid || profile == "" || !strings.HasPrefix(rest, " ") {
			return owner, "", false, false
		}
		owner.profile, command, pinned = profile, rest[1:], true
	} else if value, found := strings.CutPrefix(command, "ABOARD_HOME="); found {
		// Recognize entries written before the guard so init can replace them in place.
		home, rest, valid := shellWordPrefix(value)
		if !valid || !strings.HasPrefix(rest, " ") {
			return owner, "", false, false
		}
		owner.home, command, pinned = home, rest[1:], true
	}
	exe, rest, valid := shellWordPrefix(command)
	base := strings.ReplaceAll(exe, `\`, "/")
	arg, haveArgs := strings.CutPrefix(rest, " hook claude-code ")
	switch arg {
	case "session-start", "prompt", "stop", "resume-wait", "tool", "pre-tool", "end":
	default:
		return owner, "", false, false
	}
	if !valid || !haveArgs || !strings.HasSuffix(strings.ToLower(base), "/aboard.exe") {
		return owner, "", false, false
	}
	owner.exe = exe
	return owner, arg, pinned, true
}

func (o claudeHookOwner) arg(command string) (string, bool) {
	owner, arg, pinned, ok := parseClaudeHook(command)
	if !ok || !pinned || !sameClaudePath(owner.exe, o.exe) {
		return "", false
	}
	if owner.profile != "" {
		return arg, owner.profile == o.profile
	}
	return arg, sameClaudePath(owner.home, o.home)
}

func sameClaudePath(x, y string) bool {
	return (x == "") == (y == "") && strings.EqualFold(filepath.Clean(x), filepath.Clean(y))
}

type claudeSettings struct {
	Hooks map[string][]struct {
		Hooks []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func (o claudeHookOwner) inspectSettings(data []byte) (own, conflict bool, err error) {
	if len(data) == 0 {
		return false, false, nil
	}
	var settings claudeSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return false, false, err
	}
	seen := make(map[string]bool)
	for event, groups := range settings.Hooks {
		for _, group := range groups {
			for _, hook := range group.Hooks {
				if hook.Type != "command" {
					continue
				}
				if arg, ours := o.arg(hook.Command); ours {
					key := event + " " + arg
					conflict = conflict || seen[key] || len(group.Hooks) != 1
					seen[key], own = true, true
				} else if _, _, _, candidate := parseClaudeHook(hook.Command); candidate {
					conflict = true
				}
			}
		}
	}
	return own, conflict, nil
}

func (o claudeHookOwner) hasSettings(path string) (bool, error) {
	data, err := readClaudeSettings(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	own, _, err := o.inspectSettings(data)
	return own, err
}

func (o claudeHookOwner) sharedSkill(config string) (bool, error) {
	for _, name := range []string{"settings.json", "settings.local.json"} {
		path := filepath.Join(config, name)
		data, err := readClaudeSettings(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		_, conflict, err := o.inspectSettings(data)
		if conflict || err != nil {
			return conflict, err
		}
	}
	return false, nil
}

func (a *app) claudeSettingsConflict(h harness.Harness, owner claudeHookOwner, target string) error {
	installed, err := a.claudeSettingsTarget(h, owner)
	if err != nil {
		return err
	}
	if installed != "" && !sameClaudePath(installed, target) {
		return claudeSettingsConflictError(installed)
	}
	return nil
}

// claudeSettingsTarget finds the one effective file owned by this profile. A
// sibling profile, unsafe file or second installation remains a conflict.
func (a *app) claudeSettingsTarget(h harness.Harness, owner claudeHookOwner) (string, error) {
	paths := []string{a.hooksFile(h, scopeGlobal)}
	project := filepath.Join(a.env.Dir, ".claude")
	paths = append(paths, filepath.Join(project, "settings.json"), filepath.Join(project, "settings.local.json"))
	var installed string
	for _, path := range paths {
		data, err := readClaudeSettings(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read %s: %w", path, err)
		}
		own, conflict, err := owner.inspectSettings(data)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", path, err)
		}
		if conflict || (own && installed != "" && !sameClaudePath(path, installed)) {
			return "", claudeSettingsConflictError(path)
		}
		if own {
			installed = path
		}
	}
	return installed, nil
}

func claudeSettingsConflictError(path string) error {
	return newError("claude_hooks_conflict", "Conflicting Claude Code hooks in "+path+".",
		"Review the existing hooks. Remove them with the profile that installed them or edit the conflicting entries, then run aboard init again.")
}

func (a *app) checkWindowsClaudeSetup(version string) error {
	if harness.VersionNumber(version) == "" || !harness.VersionAtLeast(version, windowsClaudeMinVersion) {
		return newError("claude_hooks_unsupported", "Windows hook setup requires Claude Code "+windowsClaudeMinVersion+" or later.",
			"Update Claude Code, make sure claude --version works in this terminal, then run aboard init again.")
	}
	if !a.hasClaudeBash() {
		return newError("claude_bash_missing", "Claude Code needs Git Bash to run the Windows Aboard hooks.",
			"Install Git for Windows or set CLAUDE_CODE_GIT_BASH_PATH to your absolute path to bash.exe.")
	}
	return nil
}

func (a *app) hasClaudeBash() bool {
	bash := a.env.Getenv("CLAUDE_CODE_GIT_BASH_PATH")
	if bash != "" {
		return filepath.IsAbs(bash) && regularProgram(bash)
	}
	if path := a.henv().LookPath("bash.exe"); path != "" && !sameClaudePath(filepath.Dir(path), filepath.Join(a.env.Getenv("SystemRoot"), "System32")) {
		return true
	}
	for _, name := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		base := a.env.Getenv(name)
		if name == "LOCALAPPDATA" {
			base = filepath.Join(base, "Programs")
		}
		if filepath.IsAbs(base) && regularProgram(filepath.Join(base, "Git", "bin", "bash.exe")) {
			return true
		}
	}
	return false
}

func regularProgram(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
