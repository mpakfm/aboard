package cli

import (
	"bufio"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
	"github.com/leonidas1712/aboard/server/internal/delivery/control"
)

func TestStrictDaemonInspectionReportsLostResponse(t *testing.T) {
	for _, stalled := range []bool{false, true} {
		name := "EOF"
		if stalled {
			name = "timeout"
		}
		t.Run(name, func(t *testing.T) {
			a := maintenanceApp(t)
			p, err := a.paths()
			if err != nil {
				t.Fatal(err)
			}
			l, err := control.Listen(p.socket())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l.Close() })
			for i := 0; i < 2; i++ {
				done := make(chan error, 1)
				go func() {
					c, err := l.Accept()
					if err != nil {
						done <- err
						return
					}
					defer func() { _ = c.Close() }()
					var req delivery.Request
					if err = delivery.ReadFrame(bufio.NewReader(c), &req); err == nil && stalled {
						_, _ = io.Copy(io.Discard, c)
					}
					done <- err
				}()
				var status *delivery.Status
				if i == 0 {
					status, err = a.inspectDaemon(t.Context())
					if status != nil || !errors.Is(err, errNoDaemonResponse) {
						t.Errorf("strict inspection returned %+v, %v", status, err)
					}
				} else {
					status, err = a.daemonStatus(t.Context())
					if status != nil || err != nil {
						t.Errorf("soft status returned %+v, %v", status, err)
					}
				}
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("test daemon did not close the inspection connection")
				}
			}
		})
	}
}

func TestConditionalStopRequiresExplicitAcknowledgement(t *testing.T) {
	a := maintenanceApp(t)
	p, err := a.paths()
	if err != nil {
		t.Fatal(err)
	}
	l, err := control.Listen(p.socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })

	const pid = 1234
	requests := make(chan delivery.Request, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		var req delivery.Request
		if delivery.ReadFrame(bufio.NewReader(c), &req) == nil {
			requests <- req
			// A status-shaped reply from a daemon that doesn't acknowledge
			// conditional stop cannot authorize a signal or a successful upgrade.
			_ = delivery.WriteFrame(c, delivery.Response{V: delivery.ProtocolVersion, Status: &delivery.Status{PID: pid}})
		}
	}()
	if err := a.daemonState(t.Context(), pid); err == nil || asError(err).Code != "daemon_protocol_mismatch" {
		t.Fatalf("stop succeeded without the protocol acknowledgement: %v", err)
	}
	select {
	case req := <-requests:
		if req.Op != delivery.OpStopIfIdle || req.ExpectedPID != pid {
			t.Fatalf("expected a conditional shutdown request, got %+v", req)
		}
	default:
		t.Fatal("the daemon never received a stop request")
	}
}

func maintenanceApp(t *testing.T) *app {
	t.Helper()
	a := inboxApp(t)
	home := filepath.Join(t.TempDir(), "state")
	getenv := a.env.Getenv
	a.env.Getenv = func(name string) string {
		if name == "ABOARD_HOME" {
			return home
		}
		return getenv(name)
	}
	return a
}
