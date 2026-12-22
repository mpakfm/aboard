package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

func TestWindowsCodexSetupRequiresExplicitInit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	e := lifecycleMachine(t, "https://issuer.example", "unused", agentCredential{})
	e.env["ABOARD_SESSION"] = "codex:setup-current"
	e.env["USERPROFILE"] = e.home
	e.env["CODEX_HOME"] = filepath.Join(e.home, ".codex")
	if err := os.MkdirAll(e.env["CODEX_HOME"], 0o700); err != nil {
		t.Fatal(err)
	}
	a := e.app(&bytes.Buffer{}, &bytes.Buffer{})
	fakeDaemonAnswering(t, a, func(delivery.Request) delivery.Response { return delivery.Response{V: delivery.ProtocolVersion} })
	exe := filepath.Join(e.home, "aboard.exe")
	check := func(scope string) {
		t.Helper()
		for range 2 {
			next, err := a.setupHarness(t.Context(), exe)
			if err != nil || next == nil || !strings.Contains(next.Command, "--scope "+scope+" --json") || strings.Contains(next.Resume, "--last") || a.setupAllowsCommands() {
				t.Fatalf("setup should offer an explicit preview for %s: %+v, %v", scope, next, err)
			}
			for _, root := range []string{e.home, e.dir} {
				for _, name := range []string{".codex/rules/aboard.rules", ".agents/skills/aboard/SKILL.md", ".codex/hooks.json"} {
					if root == e.dir && name == ".codex/hooks.json" && scope == scopeProject {
						continue
					}
					if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
						t.Fatalf("unapproved change in %s: %v", name, err)
					}
				}
			}
		}
	}
	check(scopeGlobal)
	data := []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"aboard hook codex session-start"}]}]}}`)
	put := func(root string) string {
		t.Helper()
		path := filepath.Join(root, ".codex", "hooks.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	project := put(e.dir)
	check(scopeProject)
	if got, err := os.ReadFile(filepath.Clean(project)); err != nil || !bytes.Equal(got, data) {
		t.Fatal("setup rewrote the project hooks")
	}
	put(e.home)
	if _, err := a.setupHarnessScope(exe); err == nil || asError(err).Code != "invalid_request" {
		t.Fatalf("accepted conflicting scopes: %v", err)
	}
}
