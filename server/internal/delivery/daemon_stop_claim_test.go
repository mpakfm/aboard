package delivery

import (
	"bufio"
	"context"
	"net"
	"testing"
	"time"
)

type stopAcknowledgementConn struct {
	net.Conn
	claimed chan struct{}
}

func (c stopAcknowledgementConn) SetWriteDeadline(deadline time.Time) error {
	close(c.claimed)
	return c.Conn.SetWriteDeadline(deadline)
}

func TestConditionalStopClosesAdmissionBeforeAcknowledging(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const pid = 1234
	d := &Daemon{cfg: Config{PID: pid}, cancel: cancel}
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	claimed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.stopIfIdle(stopAcknowledgementConn{Conn: server, claimed: claimed}, pid)
	}()
	select {
	case <-claimed:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon did not claim shutdown")
	}
	if d.beginOpening() {
		d.endOpening()
		t.Error("session admission remained open after the shutdown claim")
	}
	var resp Response
	if err := ReadFrame(bufio.NewReader(client), &resp); err != nil || !resp.Stopped {
		t.Fatalf("read stop acknowledgement: %+v, %v", resp, err)
	}
	select {
	case <-done:
		if ctx.Err() == nil {
			t.Fatal("shutdown was acknowledged without cancellation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon did not finish its shutdown request")
	}
}
