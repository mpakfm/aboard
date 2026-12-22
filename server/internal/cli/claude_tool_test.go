package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWindowsClaudeToolIdentity(t *testing.T) {
	for _, tc := range []struct{ tool, command, prefix string }{
		{"PowerShell", `& 'C:\Users\Тест (2)\aboard.exe' say hello`, `$env:ABOARD_SUBAGENT = 'worker-1'; `},
		{"Bash", `"C:/Local Data/aboard.exe" say hello`, `export ABOARD_SUBAGENT=worker-1; `},
		{"Bash", "./scripts/do-work", "export ABOARD_SUBAGENT=worker-1; "},
	} {
		got, err := claudeWindowsPrefix(tc.tool, "worker-1")
		if err != nil || got != tc.prefix {
			t.Fatalf("prefix for %s: %q, %v", tc.tool, got, err)
		}
		var out bytes.Buffer
		h := hookCall{a: &app{env: Env{Stdout: &out}}}
		h.in.AgentID = "worker-1"
		h.in.ToolInput, _ = json.Marshal(map[string]any{"command": tc.command, "timeout": 2500})
		if err := h.markCommand(got); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Specific struct {
				Updated struct {
					Command string `json:"command"`
					Timeout int    `json:"timeout"`
				} `json:"updatedInput"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Specific.Updated.Command != tc.prefix+tc.command || result.Specific.Updated.Timeout != 2500 || strings.Contains(out.String(), "permissionDecision") {
			t.Fatal("lost tool settings or changed permissions")
		}
	}
	for _, agent := range []string{"", " ", "worker'\ncall", "$env:USERNAME"} {
		if _, err := claudeWindowsPrefix("PowerShell", agent); err == nil {
			t.Fatal("accepted a non-identifier")
		}
	}
}

func TestSubagentCannotUseArgumentAsPermission(t *testing.T) {
	env := Env{Getenv: func(k string) string {
		if k == "ABOARD_SUBAGENT" {
			return "worker-1"
		}
		return ""
	}, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	for _, args := range [][]string{{"say", "--", "--help"}, {"inbox", "--peek", "--peek=false"}} {
		out := env.Stdout.(*bytes.Buffer)
		out.Reset()
		if code := Run(t.Context(), append([]string{args[0], "--json"}, args[1:]...), env); code != 1 || !strings.Contains(out.String(), "subagent_without_seat") {
			t.Errorf("subagent guard missed %v", args)
		}
	}
}
