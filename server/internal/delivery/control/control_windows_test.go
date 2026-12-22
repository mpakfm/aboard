package control

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func TestWindowsPipeIdentity(t *testing.T) {
	l, state := listen(t)
	// An alternate path spelling must hit the same first instance.
	alias := filepath.Dir(state) + `\.\` + filepath.Base(state)
	if l, err := Listen(Path(alias)); err == nil {
		_ = l.Close()
		t.Fatal("an alternate spelling opened a second listener for the same directory")
	}
	name, err := Identity(alias)
	if err != nil {
		t.Fatalf("resolve alternate spelling: %v", err)
	}
	if name != l.l.Addr().String() {
		t.Fatal("an alternate spelling resolved to a different pipe")
	}
	_, other := listen(t)
	otherName, err := Identity(other)
	if err != nil {
		t.Fatal(err)
	}
	if otherName == name {
		t.Fatal("separate state directories share a pipe")
	}
}

func TestWindowsPipeAbsentAndBusy(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := CheckDir(state); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("CheckDir missing: %v", err)
	}
	if _, err := dial(Path(state)); !IsAbsent(err) {
		t.Fatalf("Dial missing state: %v", err)
	}
	if err := PrepareDir(state); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(Path(state)); !IsAbsent(err) {
		t.Fatalf("Dial missing pipe: %v", err)
	}
	l, state := listen(t)
	clients := fillBacklog(t, state)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Dial(ctx, Path(state)); !errors.Is(err, context.DeadlineExceeded) || IsAbsent(err) {
		t.Fatalf("Dial busy pipe: %v", err)
	}
	for _, conn := range clients {
		_ = conn.Close()
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(Path(state)); !IsAbsent(err) {
		t.Fatalf("Dial closed pipe: %v", err)
	}
}

func TestWindowsPipeConnectsBeforeAccept(t *testing.T) {
	l, state := listen(t)
	client, err := dial(state)
	if err != nil {
		t.Fatalf("Dial before first Accept: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
}

func TestWindowsPipeCloseClosesFullBacklog(t *testing.T) {
	l, state := listen(t)
	clients := fillBacklog(t, state)
	for range 2 {
		if err := l.Close(); err != nil {
			t.Fatalf("Close with a full backlog: %v", err)
		}
	}
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept after Close: %v", err)
	}
	for _, conn := range clients {
		if err := conn.SetReadDeadline(time.Now().Add(pipeDialTimeout)); err != nil {
			t.Fatal(err)
		}
		var timeout net.Error
		if _, err := conn.Read(make([]byte, 1)); err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
			t.Fatalf("queued connection still open after Close: %v", err)
		}
	}
}

func fillBacklog(t *testing.T, path string) []net.Conn {
	t.Helper()
	clients := make([]net.Conn, 0, pipeBacklog)
	for range pipeBacklog {
		conn, err := dial(path)
		if err != nil {
			t.Fatalf("Dial %d into backlog: %v", len(clients)+1, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		clients = append(clients, conn)
	}
	return clients
}

func TestWindowsPipeChecksPeerACL(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := PrepareDir(state); err != nil {
		t.Fatal(err)
	}
	name, sid, err := endpoint(state)
	if err != nil {
		t.Fatal(err)
	}
	// A pipe with the right owner and a shared DACL still fails authentication.
	pipe, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid.String() + "D:P(A;;GA;;;WD)",
	})
	if err != nil {
		t.Fatal(err)
	}
	l := newPipeListener(pipe)
	t.Cleanup(func() { _ = l.Close() })
	accepted := acceptConnection(l)
	if conn, err := dial(Path(state)); !errors.Is(err, ErrPeerRefused) || IsAbsent(err) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatalf("Dial pipe with a shared ACL: %v", err)
	}
	_ = l.Close()
	if server := <-accepted; server.conn != nil {
		_ = server.conn.Close()
	}
}

func TestWindowsPipeRejectsSharedState(t *testing.T) {
	state := filepath.Join(t.TempDir(), "shared")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() + "D:P(A;OICI;GA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	path, err := windows.UTF16PtrFromString(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(path, &sa); err != nil {
		t.Fatal(err)
	}
	if l, err := Listen(Path(state)); !errors.Is(err, ErrUnsafe) {
		if l != nil {
			_ = l.Close()
		}
		t.Fatalf("Listen in shared state: %v", err)
	}
	if conn, err := dial(Path(state)); !errors.Is(err, ErrUnsafe) || IsAbsent(err) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatalf("Dial with shared state: %v", err)
	}
}

func TestWindowsPipeRejectsLinkedState(t *testing.T) {
	_, state := listen(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(state, link); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skipf("creating symlinks requires a Windows privilege: %v", err)
		}
		t.Fatal(err)
	}
	if conn, err := dial(Path(link)); !errors.Is(err, ErrUnsafe) || IsAbsent(err) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatalf("Dial with linked state: %v", err)
	}
}

// delayedPipe holds the single in-flight Accept just before it returns.
// Its first wake attempt also sees a missing pipe, forcing a retry.
type delayedPipe struct {
	net.Listener
	entered   chan struct{}
	connected chan net.Conn
	release   chan struct{}
	closed    chan struct{}
	missed    bool
}

func (p *delayedPipe) Addr() net.Addr {
	addr := p.Listener.Addr()
	if !p.missed {
		p.missed = true
		return &net.UnixAddr{Name: addr.String() + "-absent"}
	}
	return addr
}

func (p *delayedPipe) Accept() (net.Conn, error) {
	close(p.entered)
	c, err := p.Listener.Accept()
	p.connected <- c
	<-p.release
	return c, err
}

func (p *delayedPipe) Close() error {
	close(p.closed)
	return p.Listener.Close()
}

func TestWindowsPipeCloseTimeoutKeepsWakeUntilAcceptReturns(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := PrepareDir(state); err != nil {
		t.Fatal(err)
	}
	name, sid, err := endpoint(state)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "O:" + sid.String() + "D:P(A;;GA;;;" + sid.String() + ")"})
	if err != nil {
		t.Fatal(err)
	}
	pipe := &delayedPipe{Listener: raw, entered: make(chan struct{}), connected: make(chan net.Conn, 1), release: make(chan struct{}), closed: make(chan struct{})}
	release := sync.OnceFunc(func() { close(pipe.release) })
	l := newPipeListener(pipe)
	t.Cleanup(func() { release(); _ = l.Close() })
	select {
	case <-pipe.entered:
	case <-time.After(pipeDialTimeout):
		t.Fatal("accept did not start")
	}
	if err := l.closeWithin(50 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close while accepting: %v", err)
	}
	var conn net.Conn
	select {
	case conn = <-pipe.connected:
		if conn == nil {
			t.Fatal("no wake connection")
		}
	case <-time.After(pipeDialTimeout):
		t.Fatal("did not retry the failed wake")
	}
	if err := l.closeWithin(50 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close with live wake: %v", err)
	}
	select {
	case <-pipe.closed:
		t.Fatal("closed underlying listener while Accept was pending")
	default:
	}
	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var timeout net.Error
	if _, err := conn.Read(make([]byte, 1)); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("wake must stay open without sending data: %v", err)
	}
	release()
	if err := l.Close(); err != nil {
		t.Fatalf("close after releasing Accept: %v", err)
	}
	select {
	case <-pipe.closed:
	default:
		t.Fatal("listener did not close after Accept returned")
	}
}

func TestWindowsPipeCloseDuringNextAccept(t *testing.T) {
	// SelfTest closes the listener immediately after its first round trip,
	// just as the queue issues a new Accept. Exercise this short race often.
	done := make(chan error, 1)
	go func() {
		for range 64 {
			if err := SelfTest(); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("closing a pipe during the next accept did not finish")
	}
}

func TestWindowsPipeDeadlines(t *testing.T) {
	l, path := listen(t)
	accepted := acceptConnection(l)
	client, err := dial(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	server := <-accepted
	if server.err != nil {
		t.Fatal(server.err)
	}
	t.Cleanup(func() { _ = server.conn.Close() })
	if err := client.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var timeout net.Error
	if _, err := client.Read(make([]byte, 1)); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("Read deadline: %v", err)
	}
	if _, err := client.Write([]byte("late")); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("Write deadline: %v", err)
	}
	if err := SelfTest(); err != nil {
		t.Fatalf("SelfTest: %v", err)
	}
}

type acceptResult struct {
	conn net.Conn
	err  error
}

func acceptConnection(l interface{ Accept() (net.Conn, error) }) <-chan acceptResult {
	accepted := make(chan acceptResult, 1)
	go func() {
		conn, err := l.Accept()
		accepted <- acceptResult{conn, err}
	}()
	return accepted
}
