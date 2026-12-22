//go:build !windows

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
	"github.com/leonidas1712/aboard/server/internal/delivery/proctable"
)

type (
	processTarget   struct{}
	processSnapshot struct{}
)

func daemonStopTarget(paths) processTarget         { return processTarget{} }
func localStopTarget(paths, string) processTarget  { return processTarget{} }
func captureProcess(processTarget) processSnapshot { return processSnapshot{} }
func prepareProcessDir(path string) error          { return os.MkdirAll(path, 0o700) }
func localStartReady(paths) bool                   { return true }

func lockBackgroundStart(context.Context, paths) (func(), error) {
	return func() {}, nil
}

func detachedProcessAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func manageProcess(ctx context.Context, _ processTarget) (context.Context, func(), error) {
	return ctx, func() {}, nil
}

// stop signals an aboard process, then waits for it to exit and finish writing
// files. A reused pid belongs to somebody else.
func (processSnapshot) stop(ctx context.Context, pid int, stopped func() bool) error {
	if pid <= 0 {
		return fmt.Errorf("no process id recorded")
	}
	if name, ok := proctable.Name(pid); !ok || name != "aboard" {
		return fmt.Errorf("process %d is not aboard", pid)
	}
	table := proctable.Table{}
	start, ok := table.StartTime(pid)
	if !ok {
		return fmt.Errorf("process %d is not running", pid)
	}
	process := delivery.Process{PID: pid, Start: start}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("signal process %d: %w", pid, err)
	}
	deadline := time.Now().Add(stopTimeout)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for !stopped() || table.Alive(process) {
		if time.Now().After(deadline) {
			return fmt.Errorf("process %d didn't stop within %s", pid, stopTimeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for process %d to stop: %w", pid, ctx.Err())
		case <-tick.C:
		}
	}
	return nil
}

// A process owned by someone else still exists when signal 0 fails with EPERM.
func watchProcess(pid int) (runs func() bool, closeWatch func()) {
	return func() bool {
		err := syscall.Kill(pid, 0)
		return err == nil || errors.Is(err, syscall.EPERM)
	}, func() {}
}

func (a *app) watchRunner(ctx context.Context) (context.Context, func(), error) {
	return ctx, func() {}, nil
}
