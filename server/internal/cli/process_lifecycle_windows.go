package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/leonidas1712/aboard/server/internal/launcher/winlaunch"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/delivery/control"
	"github.com/leonidas1712/aboard/server/internal/filelock"
	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

type processTarget struct {
	record  string
	address string
	lock    string
}

type processIdentity struct {
	PID     int    `json:"pid"`
	Created uint64 `json:"created"`
	Address string `json:"address,omitempty"`
}

type processSnapshot struct {
	target   processTarget
	identity processIdentity
	err      error
}

func daemonStopTarget(p paths) processTarget {
	return processTarget{record: filepath.Join(p.state, "daemon.stop")}
}

func localStopTarget(p paths, address string) processTarget {
	return processTarget{record: filepath.Join(p.state, "server.stop"), address: address, lock: localLock(p)}
}

func prepareProcessDir(path string) error { return control.PrepareDir(path) }

func localLock(p paths) string { return filepath.Join(p.data, "server.lock") }

func localStartReady(p paths) bool { return lockFree(localLock(p)) }

func lockBackgroundStart(ctx context.Context, p paths) (func(), error) {
	return lockUpgrade(ctx, p)
}

func detachedProcessAttrs() *syscall.SysProcAttr {
	// No shell or shared console, so exiting the caller or closing its console
	// doesn't terminate the background Aboard process.
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	// An agent's hook may be first to re-start the shared daemon after a
	// crash. It must survive the end of that agent's private Job Object.
	if winlaunch.CurrentJob() != "" {
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	return &syscall.SysProcAttr{CreationFlags: flags}
}

func manageProcess(ctx context.Context, target processTarget) (context.Context, func(), error) {
	if err := control.PrepareDir(filepath.Dir(target.record)); err != nil {
		return ctx, nil, err
	}
	if target.lock == "" {
		// The daemon already holds its lifetime lock.
		return manageStopEvent(ctx, target)
	}
	// Hold this through database shutdown and pid-file cleanup as well as serving.
	if err := control.PrepareDir(filepath.Dir(target.lock)); err != nil {
		return ctx, nil, err
	}
	lockPath := target.lock
	lock, err := privatefs.OpenNoFollow(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return ctx, nil, err
	}
	if err := filelock.Lock(lock, true); err != nil {
		_ = lock.Close()
		return ctx, nil, fmt.Errorf("lock %s: %w", lockPath, err)
	}
	managed, stop, err := manageStopEvent(ctx, target)
	if err != nil {
		_ = lock.Close()
		return ctx, nil, err
	}
	return managed, func() {
		stop()
		_ = lock.Close()
	}, nil
}

func manageStopEvent(ctx context.Context, target processTarget) (context.Context, func(), error) {
	created, err := processCreated(windows.CurrentProcess())
	if err != nil {
		return ctx, nil, err
	}
	id := processIdentity{PID: os.Getpid(), Created: created, Address: target.address}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ctx, nil, err
	}
	sid := user.User.Sid
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("O:%sD:P(A;;0x%x;;;%s)", sid, windows.EVENT_ALL_ACCESS, sid))
	if err != nil {
		return ctx, nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	eventName, err := target.eventName(id)
	if err != nil {
		return ctx, nil, err
	}
	h, err := windows.CreateEvent(sa, 1, 0, eventName)
	if err != nil {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return ctx, nil, fmt.Errorf("create the private shutdown event: %w", err)
	}
	finished, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return ctx, nil, fmt.Errorf("create the shutdown wait event: %w", err)
	}
	if err := writeJSONFile(target.record, id, 0o600); err != nil {
		_ = windows.CloseHandle(finished)
		_ = windows.CloseHandle(h)
		return ctx, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		_, _ = windows.WaitForMultipleObjects([]windows.Handle{h, finished}, false, windows.INFINITE)
	}()
	return ctx, func() {
		_ = windows.SetEvent(finished)
		<-done
		_ = windows.CloseHandle(finished)
		_ = windows.CloseHandle(h)
		_ = os.Remove(target.record)
	}, nil
}

func captureProcess(target processTarget) processSnapshot {
	snapshot := processSnapshot{target: target}
	if err := control.CheckDir(filepath.Dir(target.record)); err != nil {
		snapshot.err = err
		return snapshot
	}
	// Allow a prior process to remove its record and a successor to replace it
	// while we inspect this snapshot. Pin and verify the actual file handle.
	name, err := windows.UTF16PtrFromString(target.record)
	if err != nil {
		snapshot.err = err
		return snapshot
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		snapshot.err = err
		return snapshot
	}
	f := os.NewFile(uintptr(h), target.record)
	defer func() { _ = f.Close() }()
	if err := privatefs.CheckOpenFile(f, nil); err != nil {
		snapshot.err = err
		return snapshot
	}
	snapshot.err = json.NewDecoder(io.LimitReader(f, 4096)).Decode(&snapshot.identity)
	return snapshot
}

func (snapshot processSnapshot) stop(ctx context.Context, pid int, _ func() bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if snapshot.err != nil {
		return fmt.Errorf("read the private shutdown record: %w", snapshot.err)
	}
	id := snapshot.identity
	if pid <= 0 || uint64(pid) > math.MaxUint32 || id.PID != pid || id.Created == 0 || id.Address != snapshot.target.address {
		return fmt.Errorf("no matching shutdown record for process %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	created, err := processCreated(h)
	if err != nil {
		return fmt.Errorf("check process %d creation time: %w", pid, err)
	}
	if created != id.Created {
		return fmt.Errorf("process %d no longer matches the shutdown record", pid)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid
	eventName, err := snapshot.target.eventName(id)
	if err != nil {
		return err
	}
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE|windows.READ_CONTROL, false, eventName)
	if err != nil {
		return fmt.Errorf("open the private shutdown event for process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(event) }()
	if err := checkStopEvent(event, sid); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := windows.SetEvent(event); err != nil {
		return fmt.Errorf("request shutdown of process %d: %w", pid, err)
	}
	wait, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	for wait.Err() == nil {
		status, err := windows.WaitForSingleObject(h, 50)
		if err != nil {
			return fmt.Errorf("wait for process %d to stop: %w", pid, err)
		}
		if status == windows.WAIT_OBJECT_0 {
			return nil
		}
	}
	return fmt.Errorf("wait for process %d to stop: %w", pid, wait.Err())
}

func (target processTarget) eventName(id processIdentity) (*uint16, error) {
	// Match the daemon even when another shell uses an alias for the profile.
	endpoint, err := control.Identity(filepath.Dir(target.record))
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(endpoint + "\x00" + filepath.Base(target.record) + "\x00" + target.address))
	return windows.UTF16PtrFromString(fmt.Sprintf("Global\\aboard-stop-%x-%d-%016x", key, id.PID, id.Created))
}

func processCreated(handle windows.Handle) (uint64, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), nil
}

func checkStopEvent(event windows.Handle, sid *windows.SID) error {
	sd, err := windows.GetSecurityInfo(event, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read the shutdown event security: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(sid) {
		return fmt.Errorf("the shutdown event belongs to another user")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		return fmt.Errorf("the shutdown event permissions are not private")
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return fmt.Errorf("read the shutdown event permissions: %w", err)
	}
	if ace.Header.AceFlags != 0 || ace.Mask != windows.EVENT_ALL_ACCESS || !privatefs.AllowsSID(ace, sid) {
		return fmt.Errorf("the shutdown event permissions do not match the current user")
	}
	return nil
}

func watchProcess(pid int) (runs func() bool, closeWatch func()) {
	if pid <= 0 || uint64(pid) > math.MaxUint32 {
		return func() bool { return false }, func() {}
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return func() bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }, func() {}
	}
	// The handle stays tied to this process even when its pid is reused, and waiting
	// distinguishes a live process from one that exited with STILL_ACTIVE (259).
	return func() bool {
		status, err := windows.WaitForSingleObject(h, 0)
		return err == nil && status == uint32(windows.WAIT_TIMEOUT)
	}, func() { _ = windows.CloseHandle(h) }
}

// The launch handle is a unique, verified nonce. A stale record for an older
// launch cannot signal the new runner or another profile.
func runnerTarget(p paths, handle string) processTarget {
	return processTarget{record: filepath.Join(p.state, handle+".stop"), address: handle}
}

func (a *app) watchRunner(ctx context.Context) (context.Context, func(), error) {
	handle := winlaunch.CurrentJob()
	if handle == "" {
		return ctx, func() {}, nil
	}
	p, err := a.paths()
	if err != nil {
		return ctx, nil, err
	}
	return manageStopEvent(ctx, runnerTarget(p, handle))
}

func (p paths) requestRunnerStop(ctx context.Context, handle string, pid int, created uint64) {
	snap := captureProcess(runnerTarget(p, handle))
	if snap.err == nil && snap.identity.Created == created {
		_ = snap.stop(ctx, pid, nil)
	}
}
