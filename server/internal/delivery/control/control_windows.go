package control

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

const (
	pipeDialTimeout = 2 * time.Second
	pipeBacklog     = 16
	// FILE_GENERIC_READ includes READ_CONTROL for checking the descriptor.
	// FILE_WRITE_DATA sends frames without requesting pipe-instance creation rights.
	pipeAccess = windows.FILE_GENERIC_READ | windows.FILE_WRITE_DATA
)

var errEndpointAbsent = errors.New("control endpoint is absent")

// Path returns the logical endpoint. Its pipe name is resolved from the directory
// after its permissions and identity have been verified.
func Path(stateDir string) string { return stateDir }

// Dir returns the directory that holds the state for this control endpoint.
func Dir(stateDir string) string { return stateDir }

// Identity returns the Windows pipe name for a verified state directory.
func Identity(stateDir string) (string, error) {
	name, _, err := endpoint(stateDir)
	return name, err
}

// IsAbsent reports whether the state directory or its pipe does not exist.
func IsAbsent(err error) bool { return errors.Is(err, errEndpointAbsent) }

// PrepareDir creates a private state directory and checks its permissions.
func PrepareDir(dir string) error { return privateDirError(privatefs.EnsureDir(dir)) }

// CheckDir verifies that the state directory is private.
func CheckDir(dir string) error { return privateDirError(privatefs.CheckDir(dir)) }

func privateDirError(err error) error {
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnsafe, err)
}

// Listener accepts local connections only from this Windows user. The kernel
// checks the client's token against the pipe ACL before admitting a connection.
type Listener struct {
	l net.Listener

	mu      sync.Mutex
	changed *sync.Cond
	pending []pipeAccept
	closed  bool

	drained   context.Context
	closeOnce sync.Once
	finished  chan struct{}
	closeErr  error
}

type pipeAccept struct {
	conn net.Conn
	err  error
}

// Accept waits for a new control connection.
func (l *Listener) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.pending) == 0 && !l.closed {
		l.changed.Wait()
	}
	if l.closed {
		return nil, net.ErrClosed
	}
	result := l.pending[0]
	remaining := copy(l.pending, l.pending[1:])
	l.pending[remaining] = pipeAccept{}
	l.pending = l.pending[:remaining]
	l.changed.Broadcast()
	return result.conn, result.err
}

// Close stops listening, unblocks Accept and closes connections still in the queue.
func (l *Listener) Close() error {
	return l.closeWithin(pipeDialTimeout)
}

func (l *Listener) closeWithin(timeout time.Duration) error {
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		pending := l.pending
		l.pending = nil
		l.changed.Broadcast()
		l.mu.Unlock()
		go l.finishClose(pending)
	})
	select {
	case <-l.finished:
		return l.closeErr
	case <-time.After(timeout):
		// Cleanup still owns both handles. A later Close can wait for it.
		return fmt.Errorf("waiting for the delivery pipe to close: %w", context.DeadlineExceeded)
	}
}

func (l *Listener) finishClose(pending []pipeAccept) {
	defer close(l.finished)
	for _, result := range pending {
		if result.conn != nil {
			_ = result.conn.Close()
		}
	}
	// Interrupting a just-issued ConnectNamedPipe in go-winio v0.6.2
	// can consume its close signal while the listener retries Accept.
	// Let the one outstanding Accept finish first. The first instance
	// still reserves the name. This anonymous local client sends no data
	// and the closed queue discards the connection. Keep the client open
	// until the accept loop exits, or Windows can report ERROR_NO_DATA.
	retry := 100 * time.Millisecond
	for l.drained.Err() == nil {
		ctx, cancel := context.WithTimeout(l.drained, pipeDialTimeout)
		wake, err := winio.DialPipeAccess(ctx, l.l.Addr().String(), pipeAccess)
		cancel() // Only bound the dial. The open client stays until Accept exits.
		if err == nil {
			<-l.drained.Done()
			_ = wake.Close()
			break
		}
		// Dial errors do not establish that the pending Accept finished.
		select {
		case <-l.drained.Done():
		case <-time.After(retry):
			retry = min(2*retry, 5*time.Second)
		}
	}
	l.closeErr = l.l.Close()
}

// queue accepts before the daemon starts reading requests. go-winio only makes
// another pipe instance available while Accept is running.
func (l *Listener) queue(finished context.CancelFunc) {
	defer finished()
	l.mu.Lock()
	defer l.mu.Unlock()
	for !l.closed {
		if len(l.pending) == pipeBacklog {
			l.changed.Wait()
			continue
		}
		l.mu.Unlock()
		conn, err := l.l.Accept()
		l.mu.Lock()
		if l.closed {
			if conn != nil {
				_ = conn.Close()
			}
			return
		}
		l.pending = append(l.pending, pipeAccept{conn, err})
		l.changed.Broadcast()
	}
}

// Listen creates a byte-mode named pipe with a protected ACL for the current SID.
// go-winio reserves the first instance and rejects remote clients.
func Listen(stateDir string) (*Listener, error) {
	if err := PrepareDir(stateDir); err != nil {
		return nil, err
	}
	name, sid, err := endpoint(stateDir)
	if err != nil {
		return nil, err
	}
	config := &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid.String() + "D:P(A;;GA;;;" + sid.String() + ")",
	}
	pipe, err := winio.ListenPipe(name, config)
	if err != nil {
		return nil, fmt.Errorf("listen on delivery pipe: %w", err)
	}
	return newPipeListener(pipe), nil
}

func newPipeListener(pipe net.Listener) *Listener {
	drained, finish := context.WithCancel(context.Background())
	l := &Listener{l: pipe, pending: make([]pipeAccept, 0, pipeBacklog), drained: drained, finished: make(chan struct{})}
	l.changed = sync.NewCond(&l.mu)
	go l.queue(finish)
	return l
}

// Dial connects to a verified local pipe, with a bounded wait if it is busy.
func Dial(ctx context.Context, stateDir string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, sid, err := endpoint(stateDir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, pipeDialTimeout)
	defer cancel()
	conn, err := winio.DialPipeAccess(ctx, name, pipeAccess)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, fmt.Errorf("%w: %w", errEndpointAbsent, err)
		}
		return nil, fmt.Errorf("connect to delivery pipe: %w", err)
	}
	if err := checkPipe(conn, sid); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %w", ErrPeerRefused, err)
	}
	return conn, nil
}

// endpoint derives a name from the SID and the volume and file ID of the same handle
// whose ACL is verified. Path aliases to the same directory therefore share a pipe.
func endpoint(stateDir string) (string, *windows.SID, error) {
	// The path check also rejects unsupported volumes and reparse points in ancestors.
	if err := CheckDir(stateDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("%w: %w", errEndpointAbsent, err)
		}
		return "", nil, err
	}
	path, err := windows.UTF16PtrFromString(filepath.Clean(stateDir))
	if err != nil {
		return "", nil, fmt.Errorf("encode state directory: %w", err)
	}
	h, err := windows.CreateFile(path, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", nil, fmt.Errorf("open verified state directory: %w", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := privatefs.CheckDirHandle(h); err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrUnsafe, err)
	}
	// Match FILE_ID_INFO's native layout and alignment. A byte array does not
	// guarantee the alignment required by GetFileInformationByHandleEx.
	var id struct {
		volumeSerialNumber uint64
		fileID             [16]byte
	}
	buf := (*byte)(unsafe.Pointer(&id)) //nolint:gosec // GetFileInformationByHandleEx uses a byte pointer for all information classes.
	if err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, buf, uint32(unsafe.Sizeof(id))); err != nil {
		return "", nil, fmt.Errorf("read state directory identity: %w", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", nil, fmt.Errorf("read delivery pipe user: %w", err)
	}
	key := binary.LittleEndian.AppendUint64([]byte(user.User.Sid.String()+"\x00"), id.volumeSerialNumber)
	key = append(key, id.fileID[:]...)
	return fmt.Sprintf(`\\.\pipe\aboard-delivery-%x`, sha256.Sum256(key)), user.User.Sid, nil
}

func checkPipe(conn net.Conn, sid *windows.SID) error {
	file, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("can't read the pipe handle")
	}
	const security = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, security)
	if err != nil {
		return fmt.Errorf("read the pipe security descriptor: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read the pipe owner: %w", err)
	}
	if owner == nil || !owner.Equals(sid) {
		return errors.New("the pipe belongs to another user")
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read the pipe ACL: %w", err)
	}
	if dacl == nil || dacl.AceCount != 1 {
		return errors.New("the pipe ACL must grant access only to its owner")
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return fmt.Errorf("read the pipe ACL entry: %w", err)
	}
	if !privatefs.AllowsSID(ace, sid) {
		return errors.New("the pipe ACL must grant access only to its owner")
	}
	return nil
}

// SelfTest checks that this user can listen on and verify a local delivery pipe.
func SelfTest() error {
	root, err := os.MkdirTemp("", "aboard-control-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()
	stateDir := filepath.Join(root, "state")
	l, err := Listen(Path(stateDir))
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	client, err := Dial(context.Background(), Path(stateDir))
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	server, err := l.Accept()
	if err != nil {
		return err
	}
	return server.Close()
}
