package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

type daemonState struct {
	Running bool   `json:"running"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
	Open    int    `json:"open_sessions"`
}

// daemonState queries the daemon without selecting a board, starting a
// background process or replacing an old build. A positive PID requests
// a conditional stop for an installer.
func (a *app) daemonState(ctx context.Context, idlePID int) error {
	if idlePID > 0 {
		return a.stopIdleDaemon(ctx, idlePID)
	}
	st, err := a.inspectDaemon(ctx)
	if err != nil {
		return err
	}
	var out daemonState
	text := "The delivery daemon is not running.\n"
	if st != nil {
		out = daemonState{Running: true, PID: st.PID, Version: st.Build.Version, Open: st.OpenSessions}
		text = fmt.Sprintf("Delivery daemon %s (pid %d), open sessions %d.\n", out.Version, out.PID, out.Open)
	}
	a.emit(out, text)
	return nil
}

func (a *app) stopIdleDaemon(ctx context.Context, pid int) error {
	p, err := a.paths()
	if err != nil {
		return err
	}
	unlock, err := lockUpgrade(ctx, p)
	if err != nil {
		return err
	}
	defer unlock()
	resp, err := a.daemonMaintenance(ctx, p, delivery.Request{Op: delivery.OpStopIfIdle, ExpectedPID: pid})
	if err != nil {
		return err
	}
	if resp == nil {
		return newError("invalid_request", "The requested daemon no longer answers.", "Check aboard daemon status again.")
	}
	if resp.Error != nil {
		return &Error{Code: resp.Error.Code, Message: resp.Error.Message, Hint: resp.Error.Hint}
	}
	if resp.V != delivery.ProtocolVersion || !resp.Stopped || resp.Status == nil || resp.Status.PID != pid || resp.Status.OpenSessions != 0 {
		return newError("daemon_protocol_mismatch", "The running daemon did not confirm a conditional stop.", "Check aboard daemon status again.")
	}

	// The daemon keeps the lock while it finishes closing the journal and
	// control listener. Background starts on Windows also take upgrade.lock.
	wait, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !lockFree(p.daemonLock()) {
		select {
		case <-wait.Done():
			return &Error{
				Code: "daemon_not_running", Message: "The idle delivery daemon did not finish shutting down.",
				Hint: "Check aboard daemon status again.", Err: wait.Err(),
			}
		case <-tick.C:
		}
	}
	a.emit(daemonState{PID: pid, Version: resp.Status.Build.Version}, fmt.Sprintf("Stopped the idle delivery daemon (pid %d).\n", pid))
	return nil
}
