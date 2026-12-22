package winlaunch

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// KeeperArg selects the launcher-internal helper that holds a job open after
// the creating CLI exits. It accepts only handles inherited in this process.
const KeeperArg = "__windows-launcher-keeper"

// RunKeeper holds the job until its original main process leaves. It never
// opens a PID by number or acquires permission to modify a job or process.
func RunKeeper(args []string) int {
	if len(args) != 3 {
		return 1
	}
	var handles [3]windows.Handle
	for i, arg := range args {
		raw, err := strconv.ParseUint(arg, 10, strconv.IntSize)
		if err != nil || raw == 0 {
			return 1
		}
		handles[i] = windows.Handle(raw)
	}
	job, process, ready := handles[0], handles[1], handles[2]
	if job == process || ready == process || ready == job {
		return 1
	}
	if _, err := windows.GetProcessId(process); err != nil {
		return 1
	}
	if _, err := activeProcesses(job); err != nil {
		return 1
	}
	if member, err := inJob(process, job); err != nil || !member {
		return 1
	}
	if kind, err := windows.GetFileType(windows.Handle(os.Stdin.Fd())); err != nil || kind != windows.FILE_TYPE_PIPE {
		return 1
	}
	if err := windows.SetEvent(ready); err != nil {
		return 1
	}
	_ = windows.CloseHandle(ready)
	var handoff [1]byte
	if _, err := io.ReadFull(os.Stdin, handoff[:]); err != nil || handoff[0] != 1 {
		return 1
	}
	_, err := windows.WaitForSingleObject(process, windows.INFINITE)
	_ = windows.CloseHandle(process)
	_ = windows.CloseHandle(job)
	if err != nil {
		return 1
	}
	return 0
}

func startKeeper(ctx context.Context, job, process, ready windows.Handle) (*os.File, error) {
	jobIn, err := duplicateForChild(job, jobQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(jobIn) }()
	processIn, err := duplicateForChild(process, processIdentityAccess)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(processIn) }()
	readyIn, err := duplicateForChild(ready, windows.EVENT_MODIFY_STATE)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(readyIn) }()
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = read.Close() }()
	exe, err := os.Executable()
	if err != nil {
		_ = write.Close()
		return nil, err
	}
	// Re-exec this binary with exactly three inherited handles.
	//nolint:gosec
	cmd := exec.CommandContext(context.WithoutCancel(ctx), exe, KeeperArg,
		strconv.FormatUint(uint64(jobIn), 10),
		strconv.FormatUint(uint64(processIn), 10),
		strconv.FormatUint(uint64(readyIn), 10))
	cmd.Stdin = read
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags:              windows.CREATE_NO_WINDOW,
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(jobIn), syscall.Handle(processIn), syscall.Handle(readyIn)},
	}
	if err := cmd.Start(); err != nil {
		_ = write.Close()
		return nil, err
	}
	_ = cmd.Process.Release()
	return write, nil
}

func waitKeeper(ctx context.Context, ready windows.Handle) error {
	deadline := time.Now().Add(5 * time.Second)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		state, err := windows.WaitForSingleObject(ready, 20)
		if err != nil || state == windows.WAIT_OBJECT_0 {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("the Windows launcher keeper did not acknowledge the job")
}
