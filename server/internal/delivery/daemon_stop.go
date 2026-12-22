package delivery

import (
	"net"
	"time"
)

func (d *Daemon) beginOpening() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping {
		return false
	}
	d.opening++
	return true
}

func (d *Daemon) endOpening() {
	d.mu.Lock()
	d.opening--
	d.mu.Unlock()
}

func openingRefused() Response {
	return errorResponse("daemon_not_running", "The delivery daemon is stopping.", "Run the command again; it starts the daemon.")
}

// stopIfIdle claims shutdown before acknowledging it. Opening requests that
// arrived first retain admission through validation and publication of open
// state. Once shutdown is claimed, later requests cannot open a session.
func (d *Daemon) stopIfIdle(conn net.Conn, expectedPID int) {
	d.mu.Lock()
	if expectedPID <= 0 || expectedPID != d.cfg.PID || d.stopping || d.opening != 0 || d.openCountLocked() != 0 {
		d.mu.Unlock()
		_ = WriteFrame(conn, errorResponse("invalid_request",
			"The requested daemon is no longer idle or its PID changed.",
			"Close the open or starting sessions and check aboard daemon status again."))
		return
	}
	d.stopping = true
	d.mu.Unlock()

	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := WriteFrame(conn, Response{
		V: ProtocolVersion, Stopped: true, Status: &Status{PID: d.cfg.PID, Build: d.cfg.Build},
	}); err != nil {
		d.mu.Lock()
		d.stopping = false
		d.mu.Unlock()
		return
	}
	d.cancel()
}
