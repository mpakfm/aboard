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
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

const pipeDialTimeout = 2 * time.Second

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
type Listener struct{ l net.Listener }

// Accept waits for a new control connection.
func (l *Listener) Accept() (net.Conn, error) { return l.l.Accept() }

// Close stops listening and unblocks Accept.
func (l *Listener) Close() error { return l.l.Close() }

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
	l, err := winio.ListenPipe(name, config)
	if err != nil {
		return nil, fmt.Errorf("listen on delivery pipe: %w", err)
	}
	return &Listener{l: l}, nil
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
	// FILE_GENERIC_READ includes READ_CONTROL for checking the descriptor.
	// FILE_WRITE_DATA sends frames without requesting pipe-instance creation rights.
	const access = windows.FILE_GENERIC_READ | windows.FILE_WRITE_DATA
	conn, err := winio.DialPipeAccess(ctx, name, access)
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
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return errors.New("the pipe ACL entry must grant access to its owner")
	}
	grantee := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // GetAce embeds the SID at SidStart.
	if !grantee.Equals(sid) {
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
	type result struct {
		conn net.Conn
		err  error
	}
	accepted := make(chan result, 1)
	go func() {
		conn, err := l.Accept()
		accepted <- result{conn, err}
	}()
	client, dialErr := Dial(context.Background(), Path(stateDir))
	if dialErr != nil {
		// A failed dial can leave Accept waiting for a client.
		_ = l.Close()
	} else {
		defer func() { _ = client.Close() }()
	}
	server := <-accepted
	if server.conn != nil {
		_ = server.conn.Close()
	}
	if dialErr != nil {
		return dialErr
	}
	return server.err
}
