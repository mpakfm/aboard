package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

func TestWindowsProfileResolution(t *testing.T) {
	env := map[string]string{"HOME": `C:\bash-home`, "USERPROFILE": `D:\Профиль`, "LOCALAPPDATA": `D:\Local Data`}
	get := func(key string) string { return env[key] }
	for _, tc := range []struct{ clear, want string }{
		{"", `D:\Local Data\aboard`},
		{"LOCALAPPDATA", `D:\Профиль\AppData\Local\aboard`},
	} {
		delete(env, tc.clear)
		p, err := resolvePaths(get)
		if err != nil || p.config != filepath.Join(tc.want, "config") || p.data != filepath.Join(tc.want, "data") || p.state != filepath.Join(tc.want, "state") || p.home != "" {
			t.Fatalf("profile %+v: %v", p, err)
		}
	}
	delete(env, "USERPROFILE")
	if _, err := resolvePaths(get); err == nil {
		t.Fatal("used the shell's home without a Windows profile")
	}
	env["ABOARD_HOME"] = `C:relative`
	if _, err := resolvePaths(get); err == nil {
		t.Fatal("accepted a relative profile")
	}
	env["ABOARD_HOME"] = filepath.Join(t.TempDir(), "state & (тест)")
	a := app{env: Env{Getenv: get}}
	p, err := a.paths()
	if err != nil || p.home != env["ABOARD_HOME"] {
		t.Fatalf("explicit profile: %v", err)
	}
	for _, dir := range []string{p.config, p.data, p.state} {
		if err := privatefs.CheckDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{p.credentials(), p.deliveryDB() + "-wal", p.deliveryDB() + "-shm"} {
		if err := os.WriteFile(name, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		alias := name + ".link"
		if err := os.Link(name, alias); err != nil {
			t.Fatal(err)
		}
		if err := prepareProfile(p); err == nil {
			t.Fatalf("accepted linked %s", filepath.Base(name))
		}
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWindowsPendingProofIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private", "onboarding")
	path := filepath.Join(dir, "fixture.json")
	lock, err := lockSetup(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	for range 2 {
		if err := saveSetupPending(path, &setupPending{}); err != nil {
			t.Fatal(err)
		}
		if err := privatefs.CheckFile(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(path, path+".second"); err != nil {
		t.Fatal(err)
	}
	if _, err := readSetupPending(path); err == nil {
		t.Fatal("read a linked proof")
	}
}

func TestWindowsLocalAddressAndSandbox(t *testing.T) {
	home := filepath.Join(t.TempDir(), "profile")
	env := func(k string) string {
		switch k {
		case "ABOARD_HOME":
			return home
		case "CODEX_SANDBOX":
			return "1"
		}
		return ""
	}
	a := &app{env: Env{Getenv: env}}
	p, err := a.paths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.addrFile(), []byte("192.0.2.1:7400"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.paths(); err == nil || a.localAddr() != "" {
		t.Fatal("untrusted recorded address was accepted")
	}
	if err := os.Remove(p.addrFile()); err != nil {
		t.Fatal(err)
	}
	if addr := a.localAddr(); addr == "" {
		t.Fatal("no local address")
	}
	if err := os.Link(p.addrFile(), p.addrFile()+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.paths(); err == nil {
		t.Fatal("linked recorded address was accepted")
	}
	if err := os.Remove(p.addrFile() + ".link"); err != nil {
		t.Fatal(err)
	}
	if c, err := a.dialDaemon(t.Context()); err == nil {
		_ = c.Close()
		t.Fatal("started a daemon from inside a sandbox")
	}
	if err := runDaemon(t.Context(), a, nil); err == nil || asError(err).Code != "daemon_in_sandbox" {
		t.Fatalf("foreground sandbox daemon: %v", err)
	}
	for _, f := range []string{p.daemonLock(), p.daemonPID(), p.deliveryDB()} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("daemon state in sandbox: %v", err)
		}
	}
}
