//go:build windows_e2e

package windows

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestUpgradeStopsOnlyTheSelectedIdleDaemon(t *testing.T) {
	p := newProfile(t, t.TempDir(), os.Getenv("ABOARD_TEST_BINARY"), "maintenance", loopbackAddress(t))
	type state struct {
		Running bool   `json:"running"`
		PID     int    `json:"pid"`
		Version string `json:"version"`
		Open    int    `json:"open_sessions"`
	}
	inspect := func() state {
		t.Helper()
		var got state
		readJSON(t, "daemon status", p.run("daemon", "status", "--json"), &got)
		return got
	}
	if inspect() != (state{}) {
		t.Fatal("inspection started a daemon")
	}
	p.run("up", "--json")
	pid := startConcurrentClients(t, p)
	requireRefusal := func(target int) {
		t.Helper()
		if r := p.invoke(t.Context(), p.bin, "", "daemon", "stop", "--if-idle-pid", strconv.Itoa(target), "--json"); r.code == 0 || inspect().PID != pid {
			t.Fatal("stopped the wrong or an active daemon")
		}
	}
	if got := inspect(); !got.Running || got.PID != pid || got.Version != os.Getenv("ABOARD_TEST_VERSION") || got.Open != 0 {
		t.Fatal("missing full build or daemon identity")
	}
	requireRefusal(pid + 1)
	var stopped state
	readJSON(t, "daemon stop", p.run("daemon", "stop", "--if-idle-pid", strconv.Itoa(pid), "--json"), &stopped)
	if stopped.Running || stopped.PID != pid || inspect() != (state{}) {
		t.Fatal("idle daemon did not stop")
	}
	var up struct {
		Started bool `json:"started"`
	}
	readJSON(t, "up after daemon stop", p.run("up", "--json"), &up)
	if up.Started {
		t.Fatal("stopping an idle daemon stopped the local server")
	}
	p.startSession("active", "startup")
	pid = inspect().PID
	if pid == 0 || inspect().Open == 0 {
		t.Fatal("missing open session")
	}
	requireRefusal(pid)
}

func (p *profile) installPackage(label string, busy bool) {
	t := p.t
	t.Helper()
	profile := p.terminal()
	profile.env = append(append([]string{}, profile.env...), "ABOARD_INSTALL_DIR="+filepath.Dir(profile.bin))
	dir := filepath.Join(os.Getenv("ABOARD_TEST_PACKAGES"), label)
	r := profile.invoke(t.Context(), os.Getenv("ABOARD_TEST_POWERSHELL"), "", "-NoProfile", "-NonInteractive", "-NoLogo", "-File", filepath.Join(dir, "install-windows.ps1"))
	if busy {
		if r.code == 0 || !bytes.Contains(r.stderr, []byte("in use")) {
			t.Fatal("installer did not report a busy installation during Stop")
		}
		return
	}
	if r.code != 0 {
		t.Fatalf("switch offline package to %s: %s", label, r.failure())
	}
	actual := profile.run("--version")
	expected := profile.invoke(t.Context(), filepath.Join(dir, "aboard.exe"), "", "--version")
	if expected.code != 0 || !bytes.Equal(actual, expected.stdout) {
		t.Fatal("switch activated an incorrect full version")
	}
}
