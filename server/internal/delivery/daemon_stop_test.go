package delivery_test

import (
	"bufio"
	"context"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

type blockedSessionValidation struct {
	delivery.Adapter
	entered chan struct{}
	release chan struct{}
}

func (a blockedSessionValidation) Validate(ctx context.Context, id string) error {
	close(a.entered)
	select {
	case <-a.release:
		return a.Adapter.Validate(ctx, id)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestConditionalStopRefusesOpeningAndOpenSessions(t *testing.T) {
	for _, op := range []string{delivery.OpRegister, delivery.OpHello} {
		t.Run(op, func(t *testing.T) {
			r := newRig(t)
			r.status() // wait for the initial daemon to finish restoring before restarting it
			entered := make(chan struct{})
			release := make(chan struct{})
			r.configure = func(cfg *delivery.Config) {
				cfg.Adapters[0] = blockedSessionValidation{Adapter: r.claude, entered: entered, release: release}
			}
			r.restart()
			pid := r.status().PID
			conn := r.dial()
			defer func() { _ = conn.Close() }()
			if err := conn.SetDeadline(time.Now().Add(within)); err != nil {
				t.Fatal(err)
			}
			if err := delivery.WriteFrame(conn, delivery.Request{
				V: delivery.ProtocolVersion, Op: op, Harness: "claude-code", Session: "opening", Boot: "b1",
			}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-time.After(within):
				t.Fatal("registration did not reach validation")
			}
			if st := r.status(); st.OpenSessions != 0 {
				t.Fatalf("the session was already open during validation: %+v", st)
			}
			checkRefusal := func() {
				t.Helper()
				got := r.call(delivery.Request{Op: delivery.OpStopIfIdle, ExpectedPID: pid})
				if got.Error == nil || got.Stopped {
					t.Fatalf("stopped the daemon during registration or with an open session: %+v", got)
				}
			}
			checkRefusal()
			close(release)
			var registered delivery.Response
			if err := delivery.ReadFrame(bufio.NewReader(conn), &registered); err != nil || registered.Error != nil {
				t.Fatalf("registration failed after stop refusal: %+v, %v", registered, err)
			}
			if st := r.status(); st.OpenSessions != 1 {
				t.Fatalf("registration didn't leave an open session: %+v", st)
			}
			checkRefusal()
		})
	}
}

func TestConditionalStopMatchesTheIdleDaemon(t *testing.T) {
	r := newRig(t)
	pid := r.status().PID
	for _, wrong := range []int{0, pid + 1} {
		got := r.call(delivery.Request{Op: delivery.OpStopIfIdle, ExpectedPID: wrong})
		if got.Error == nil || got.Stopped {
			t.Fatalf("daemon accepted stale PID %d: %+v", wrong, got)
		}
	}
	got := r.ok(delivery.Request{Op: delivery.OpStopIfIdle, ExpectedPID: pid})
	if !got.Stopped || got.Status == nil || got.Status.PID != pid {
		t.Fatalf("incorrect stop acknowledgement: %+v", got)
	}
	select {
	case err := <-r.done:
		r.done <- err // the rig closes the journal and checks the daemon's result
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(within):
		t.Fatal("the daemon acknowledged stop but did not exit")
	}
}
