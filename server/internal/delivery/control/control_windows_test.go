package control

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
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
	name, _, err := endpoint(alias)
	if err != nil {
		t.Fatalf("resolve alternate spelling: %v", err)
	}
	if name != l.l.Addr().String() {
		t.Fatal("an alternate spelling resolved to a different pipe")
	}
	_, other := listen(t)
	otherName, _, err := endpoint(other)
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
	// The first instance exists, but an Accept call has not made it available.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Dial(ctx, Path(state)); !errors.Is(err, context.DeadlineExceeded) || IsAbsent(err) {
		t.Fatalf("Dial busy pipe: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(Path(state)); !IsAbsent(err) {
		t.Fatalf("Dial closed pipe: %v", err)
	}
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
	l, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid.String() + "D:P(A;;GA;;;WD)",
	})
	if err != nil {
		t.Fatal(err)
	}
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
