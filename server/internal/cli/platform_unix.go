//go:build !windows

package cli

import (
	"path/filepath"

	"github.com/leonidas1712/aboard/server/internal/launcher"
	"github.com/leonidas1712/aboard/server/internal/launcher/headless"
	"github.com/leonidas1712/aboard/server/internal/launcher/tmux"
)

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
