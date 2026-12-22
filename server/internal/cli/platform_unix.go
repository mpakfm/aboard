//go:build !windows

package cli

import (
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/leonidas1712/aboard/server/internal/launcher"
	"github.com/leonidas1712/aboard/server/internal/launcher/headless"
	"github.com/leonidas1712/aboard/server/internal/launcher/tmux"
)

const defaultLauncher = tmux.Name

func prepareProfile(paths) error { return nil }

func (a *app) builtinLauncher(name string) (launcher.Launcher, error) {
	if name == tmux.Name {
		return tmux.Launcher{}, nil
	}
	p, err := a.paths()
	if err != nil {
		return nil, err
	}
	return headless.Launcher{Dir: filepath.Join(p.swarms(), "headless")}, nil
}

func readAddr(path string) (string, bool) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", false
	}
	addr := strings.TrimSpace(string(raw))
	if _, port, err := net.SplitHostPort(addr); err != nil || port == "" || port == "0" {
		return "", false
	}
	return addr, true
}

func (*app) guardProfile() func() { return func() {} }
