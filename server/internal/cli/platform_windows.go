package cli

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/leonidas1712/aboard/server/internal/launcher"
	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

// Ensure child files (including WAL and SHM) inherit owner-only permissions.
// Check any pre-existing files before opening them for reading or appending.
func prepareProfile(p paths) error {
	for _, dir := range []string{filepath.Dir(p.config), p.config, p.data, p.state} {
		if err := privatefs.EnsureDir(dir); err != nil {
			return err
		}
	}
	if _, err := verifiedLocalAddress(p.addrFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, path := range []string{
		p.ownerToken(), p.credentials(), p.servers(), p.heads(), p.pidFile(), p.serverLog(),
		p.daemonLock(), p.daemonPID(), p.daemonLog(), upgradeLock(p), localLock(p),
		filepath.Join(p.state, "daemon.stop"), filepath.Join(p.state, "server.stop"),
		p.deliveryDB(), p.deliveryDB() + "-wal", p.deliveryDB() + "-shm", p.deliveryDB() + "-journal",
		filepath.Join(p.data, "aboard.db"), filepath.Join(p.data, "aboard.db-wal"),
		filepath.Join(p.data, "aboard.db-shm"), filepath.Join(p.data, "aboard.db-journal"),
	} {
		if err := privatefs.CheckFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (a *app) builtinLauncher(name string) (launcher.Launcher, error) {
	return nil, newError("launcher_not_found", "The "+name+" launcher is unavailable on Windows.", "Connect an already open session or choose an installed external launcher.")
}

// A recorded address is used with the local owner's credentials. Only the
// numeric loopback address that recordedAddr generates can be trusted.
func verifiedLocalAddress(path string) (string, error) {
	f, err := privatefs.OpenNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return "", err
	}
	ap, err := netip.ParseAddrPort(strings.TrimSpace(string(raw)))
	if len(raw) == 64 || err != nil || ap.Addr() != netip.MustParseAddr("127.0.0.1") || ap.Port() == 0 {
		return "", errors.New("invalid loopback address in server.addr")
	}
	return ap.String(), nil
}

func readAddr(path string) (string, bool) {
	addr, err := verifiedLocalAddress(path)
	return addr, err == nil
}

// Resolve once on first use. Help and version do not touch the user's state.
func (a *app) guardProfile() func() {
	var release func()
	a.profilePaths = sync.OnceValues(func() (paths, error) {
		p, err := resolvePaths(a.env.Getenv)
		if err != nil {
			return paths{}, err
		}
		release, err = privatefs.PinProfile(filepath.Dir(p.state))
		if err == nil {
			err = prepareProfile(p)
		}
		if err != nil {
			return paths{}, &Error{Code: "invalid_request", Message: "Cannot use this local aboard profile: " + err.Error(), Hint: "Use a private local folder for ABOARD_HOME.", Err: err}
		}
		return p, nil
	})
	return func() {
		if release != nil {
			release()
		}
	}
}
