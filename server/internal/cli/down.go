package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

// stopTimeout is how long aboard down waits for the server or the daemon to stop.
const stopTimeout = 10 * time.Second

// runDown stops the local server and the delivery daemon, and waits until both have
// stopped. Open sessions start the daemon again on their next hook.
func runDown(ctx context.Context, a *app, args []string) error {
	use := usageOf("down")
	fs := a.flags("down")
	if _, err := a.parse(fs, args, use, 0, 0); err != nil {
		return err
	}
	serverStopped, daemonStopped, err := a.stopAll(ctx)
	if err != nil {
		return err
	}
	srv := a.localServer()
	a.emit(struct {
		Server        serverRef `json:"server"`
		ServerStopped bool      `json:"server_stopped"`
		DaemonStopped bool      `json:"daemon_stopped"`
	}{srv, serverStopped, daemonStopped}, stoppedText(srv, serverStopped, daemonStopped))
	return nil
}

// stopAll stops the local server and the delivery daemon, if they run, and waits until
// both have stopped. It reports which it stopped.
func (a *app) stopAll(ctx context.Context) (serverStopped, daemonStopped bool, err error) {
	p, err := a.paths()
	if err != nil {
		return false, false, err
	}
	srv := a.localServer()
	local := captureProcess(localStopTarget(p, srv.URL))
	if a.localRunning(ctx) {
		if err := local.stop(ctx, localPID(p), func() bool { return !a.localRunning(ctx) }); err != nil {
			return false, false, &Error{
				Code:    "server_not_running",
				Message: "Something answers at " + srv.URL + ", but it isn't a local Aboard server this machine started: " + err.Error(),
				Hint:    "Stop that program yourself, or set ABOARD_LOCAL_ADDR to another address.",
			}
		}
		serverStopped = true
	}
	daemon := captureProcess(daemonStopTarget(p))
	st, err := a.daemonStatus(ctx)
	if err != nil {
		return serverStopped, false, err
	}
	if st != nil {
		// Done when the daemon found has let go of the socket: none answers, or another
		// does. An open session's waiting stop hook starts a new daemon as soon as this
		// one stops, so waiting for none to answer would wait out the timeout.
		stopped := func() bool { now, _ := a.daemonStatus(ctx); return now == nil || now.PID != st.PID }
		if err := daemon.stop(ctx, st.PID, stopped); err != nil {
			return serverStopped, false, &Error{
				Code: "daemon_not_running", Message: "Couldn't stop the delivery daemon: " + err.Error(),
				Hint: "Look at the daemon log at " + p.daemonLog() + ".",
			}
		}
		daemonStopped = true
	}
	return serverStopped, daemonStopped, nil
}

// stoppedText says what aboard down stopped.
func stoppedText(srv serverRef, serverStopped, daemonStopped bool) string {
	switch {
	case serverStopped && daemonStopped:
		return "Stopped local Aboard at " + srv.URL + " and the delivery daemon.\n"
	case serverStopped:
		return "Stopped local Aboard at " + srv.URL + ". The delivery daemon wasn't running.\n"
	case daemonStopped:
		return "Stopped the delivery daemon. Local Aboard wasn't running.\n"
	}
	return "Local Aboard and the delivery daemon weren't running.\n"
}

// daemonStatus asks a running delivery daemon for its status, without starting one.
// It returns nil when no daemon answers.
func (a *app) daemonStatus(ctx context.Context) (*delivery.Status, error) {
	st, err := a.inspectDaemon(ctx)
	if errors.Is(err, errNoDaemonResponse) {
		return nil, nil
	}
	return st, err
}

var errNoDaemonResponse = errors.New("the delivery daemon did not return its status")

// Inspection during an upgrade must distinguish a broken connection from an
// absent daemon. Older callers treat a lost reply as a daemon going away.
func (a *app) inspectDaemon(ctx context.Context) (*delivery.Status, error) {
	p, err := a.paths()
	if err != nil {
		return nil, err
	}
	resp, err := a.daemonMaintenance(ctx, p, delivery.Request{Op: delivery.OpStatus})
	if err != nil || resp == nil {
		return nil, err
	}
	if resp.Status == nil || resp.Error != nil {
		return nil, errNoDaemonResponse
	}
	return resp.Status, nil
}

func (a *app) daemonMaintenance(ctx context.Context, p paths, req delivery.Request) (*delivery.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := a.tryDaemon(ctx, p)
	if c == nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	req.V = delivery.ProtocolVersion
	if err := delivery.WriteFrame(c, req); err != nil {
		return nil, fmt.Errorf("%w: %w", errNoDaemonResponse, err)
	}
	var resp delivery.Response
	if err := delivery.ReadFrame(bufio.NewReader(c), &resp); err != nil {
		return nil, fmt.Errorf("%w: %w", errNoDaemonResponse, err)
	}
	return &resp, nil
}
