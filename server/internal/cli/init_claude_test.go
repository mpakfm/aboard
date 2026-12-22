package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/harness"
)

func TestWindowsClaudeSettingsKeepUserHookWithIdenticalSuffix(t *testing.T) {
	settings := []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo aboard hook claude-code stop"}]}]}}`)
	owner := claudeHookOwner{exe: "C:/Program Files/Aboard/aboard.exe", profile: "test-default"}
	specs := []harness.Hook{{Event: "Stop", Arg: "stop", Handler: harness.Handler{
		Type: "command", Command: owner.command("stop"),
	}}}
	updated, _, err := mergeHookEntries(settings, specs, hookSelector("claude-code", &owner))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), "echo aboard hook claude-code stop") {
		t.Fatalf("user hook was replaced: %s", updated)
	}
}

func TestWindowsClaudeHookOwnerChecksPathProfileAndHandler(t *testing.T) {
	owner := claudeHookOwner{exe: "C:/Программа ' & $client (64)/aboard.exe", home: "C:/Профиль ' & $home", profile: "test-profile"}
	specs := owner.specs([]harness.Hook{{Event: "PreToolUse", Arg: "pre-tool", Matcher: "Bash", Handler: harness.Handler{Type: "command"}}})
	hook := specs[0]
	if got, ok := owner.arg(hook.Handler.Command); !ok || got != "pre-tool" {
		t.Fatalf("can't recover the owner of the generated command %q", hook.Handler.Command)
	}
	settings, _, err := mergeHookEntries(nil, specs, hookSelector("claude-code", &owner))
	if err != nil {
		t.Fatal(err)
	}
	other := claudeHookOwner{exe: owner.exe, profile: "test-default"}
	if own, conflict, err := other.inspectSettings(settings); own || !conflict || err != nil {
		t.Fatalf("foreign settings look owned: own=%v conflict=%v err=%v", own, conflict, err)
	}
	if own, conflict, err := owner.inspectSettings(settings); !own || conflict || err != nil {
		t.Fatalf("owned settings look foreign: own=%v conflict=%v err=%v", own, conflict, err)
	}
	for _, command := range []string{
		other.command("pre-tool"),
		(claudeHookOwner{exe: "C:/Other/aboard.exe", home: owner.home, profile: owner.profile}).command("pre-tool"),
		"echo " + hook.Handler.Command,
		hook.Handler.Command + " && other-command",
	} {
		if _, ok := owner.arg(command); ok {
			t.Errorf("unexpected ownership of %q", command)
		}
	}
	if got := other.command("stop"); !strings.HasPrefix(got, `ABOARD_CLAUDE_PROFILE=test-default `) || strings.Contains(got, "ABOARD_HOME=") {
		t.Fatalf("default hook changes the inherited profile or lacks its guard: %q", got)
	}
	keptOrRemoved, _, err := mergeHookEntries(settings, other.specs([]harness.Hook{{Event: "Stop", Arg: "stop", Handler: harness.Handler{Type: "command"}}}), hookSelector("claude-code", &other))
	if err != nil {
		t.Fatal(err)
	}
	remaining, changed, empty, err := removeHookEntries(keptOrRemoved, "", hookSelector("claude-code", &owner))
	if err != nil || !changed || empty {
		t.Fatalf("remove: changed=%v empty=%v err=%v", changed, empty, err)
	}
	var got claudeSettings
	if err := json.Unmarshal(remaining, &got); err != nil || len(got.Hooks) != 1 || got.Hooks["Stop"][0].Hooks[0].Command != other.command("stop") {
		t.Fatalf("foreign entry was not kept: %s (%v)", remaining, err)
	}
}
