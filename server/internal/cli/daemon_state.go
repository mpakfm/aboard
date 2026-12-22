package cli

import (
	"context"
	"fmt"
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
	p, err := a.paths()
	if err != nil {
		return err
	}
	var snapshot processSnapshot
	if idlePID > 0 {
		unlock, err := lockUpgrade(ctx, p)
		if err != nil {
			return err
		}
		defer unlock()
		snapshot = captureProcess(daemonStopTarget(p))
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
	if idlePID > 0 {
		if !out.Running || out.PID != idlePID || out.Open != 0 {
			return newError("invalid_request", "The requested daemon is no longer idle or its PID changed.", "Close the open sessions and check aboard daemon status again.")
		}
		if err := snapshot.stop(ctx, idlePID, func() bool { now, _ := a.daemonStatus(ctx); return now == nil || now.PID != idlePID }); err != nil {
			return &Error{Code: "daemon_not_running", Message: "Could not stop the idle delivery daemon: " + err.Error(), Hint: "Check aboard daemon status again.", Err: err}
		}
		out.Running = false
		text = fmt.Sprintf("Stopped the idle delivery daemon (pid %d).\n", idlePID)
	}
	a.emit(out, text)
	return nil
}
