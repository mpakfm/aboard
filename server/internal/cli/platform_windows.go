package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/leonidas1712/aboard/server/internal/launcher"
	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

// Ensure child files (including WAL and SHM) inherit owner-only permissions.
// Check any pre-existing files before opening them for reading or appending.
func prepareProfile(p paths) error {
	for _, dir := range []string{p.config, p.data, p.state} {
		if err := privatefs.EnsureDir(dir); err != nil {
			return err
		}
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
