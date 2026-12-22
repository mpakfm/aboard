//go:build windows_e2e

package windows

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func checkShells(t *testing.T, p *profile, want cliStatus, version string) {
	t.Helper()
	bash := os.Getenv("ABOARD_TEST_BASH")
	if bash == "" && runtime.GOOS != "windows" {
		bash, _ = exec.LookPath("bash")
	}
	if !filepath.IsAbs(bash) {
		t.Fatal("set ABOARD_TEST_BASH to the absolute path of Git Bash on Windows or Bash on Unix")
	}
	bashProfile := *p
	bashProfile.env = append(append([]string{}, p.env...),
		"ABOARD_TEST_CLI="+filepath.ToSlash(p.bin), "MSYS2_ARG_CONV_EXCL=*",
		// MSYS path-list conversion must not rewrite a harness:session ID or
		// host:port. Use native, absolute profile paths in both shells.
		"MSYS2_ENV_CONV_EXCL=ABOARD_;CODEX_HOME;CLAUDE_CONFIG_DIR")
	t.Run("Bash", func(t *testing.T) {
		checkShell(t, &bashProfile, want, version, "Bash", bash, []string{"--noprofile", "--norc", "-c"},
			`exec "$ABOARD_TEST_CLI" `)
	})

	if runtime.GOOS == "windows" {
		pwsh := os.Getenv("ABOARD_TEST_POWERSHELL")
		if !filepath.IsAbs(pwsh) {
			t.Fatal("set ABOARD_TEST_POWERSHELL to the absolute path of pwsh.exe")
		}
		psProfile := *p
		psProfile.env = append(append([]string{}, p.env...), "ABOARD_TEST_CLI="+p.bin)
		t.Run("PowerShell", func(t *testing.T) {
			checkShell(t, &psProfile, want, version, "PowerShell", pwsh,
				[]string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command"}, `& $env:ABOARD_TEST_CLI `)
		})
	}
}

func checkShell(t *testing.T, p *profile, want cliStatus, version, name, exe string, prefix []string, command string) {
	t.Helper()
	run := func(cli string) commandResult {
		script := command + cli
		if name == "PowerShell" {
			script += "; exit $LASTEXITCODE"
		}
		return p.invoke(t.Context(), exe, "", append(prefix, script)...)
	}
	if r := run("--version"); r.code != 0 || strings.TrimSpace(string(r.stdout)) != "aboard "+version {
		t.Fatalf("%s version check failed, %s", name, r.failure())
	}
	if r := run("--help"); r.code != 0 || !bytes.Contains(r.stdout, []byte("status")) {
		t.Fatalf("%s help check failed, %s", name, r.failure())
	}
	r := run("status --json")
	if r.code != 0 {
		t.Fatalf("%s status check failed, %s", name, r.failure())
	}
	var status cliStatus
	readJSON(t, name+" status", r.stdout, &status)
	if status != want {
		t.Fatalf("%s selected a different profile, board or delivery daemon", name)
	}
	r = run("doctor --json")
	if r.code != 0 && r.code != 3 {
		t.Fatalf("%s doctor check failed, %s", name, r.failure())
	}
	var report struct {
		Checks []struct {
			Name  string `json:"name"`
			Level string `json:"level"`
			Code  string `json:"code"`
		} `json:"checks"`
	}
	readJSON(t, name+" doctor", r.stdout, &report)
	for _, check := range report.Checks {
		if check.Name == "daemon" {
			if check.Level != "ok" {
				t.Fatalf("%s doctor did not report a healthy daemon (%s)", name, check.Code)
			}
			return
		}
	}
	t.Fatalf("%s doctor omitted the daemon check", name)
}
