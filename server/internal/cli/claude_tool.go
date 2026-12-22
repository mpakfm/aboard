package cli

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/leonidas1712/aboard/server/internal/harness"
)

// A shell can run aboard indirectly from a script. Mark all subagent shell
// calls on Windows so that a quoted path, wrapper or alias keeps the marker.
// Only shell-neutral identifiers can become part of a command.
func claudeWindowsPrefix(tool, agentID string) (string, error) {
	if !sessionIDPattern.MatchString(agentID) {
		return "", errors.New("invalid subagent identifier")
	}
	switch tool {
	case "Bash":
		return "export " + harness.SubagentEnv + "=" + agentID + "; ", nil
	case "PowerShell":
		return "$env:" + harness.SubagentEnv + " = '" + agentID + "'; ", nil
	}
	return "", errors.New("unsupported shell")
}

// Claude Code imports plain assignments for PowerShell tools but excludes
// Windows paths. This marker lets the CLI reject a mismatched inherited home.
const claudeProfileEnv = "ABOARD_CLAUDE_PROFILE"

func claudeProfileID(p paths) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p.state)))
}

func claudeWindowsEnvironment(p paths, inherited []string) string {
	// Write the path for Git Bash without expansions. A literal apostrophe
	// is allowed in a profile name, and backslashes have become slashes.
	quote := strings.NewReplacer("$", "\\$", "`", "\\`", "\"", "\\\"")
	lines := "export ABOARD_HOME=\"" + quote.Replace(filepath.ToSlash(p.home)) + "\"\n" +
		"export " + claudeProfileEnv + "=" + claudeProfileID(p) + "\n"
	for _, v := range inherited {
		if envName.MatchString(v) {
			lines += "export " + v + "=\n"
		}
	}
	return lines
}
