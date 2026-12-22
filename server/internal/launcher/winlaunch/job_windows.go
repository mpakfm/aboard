package winlaunch

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/launcher"
)

const (
	jobQuery              = 0x0004
	jobTerminate          = 0x0008
	processIdentityAccess = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE
)

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	createJobProc      = kernel32.NewProc("CreateJobObjectW")
	openJobProc        = kernel32.NewProc("OpenJobObjectW")
	isProcessInJobProc = kernel32.NewProc("IsProcessInJob")
)

func jobName(handle string) *uint16 {
	// Handles are generated locally or validated strictly before this call.
	return windows.StringToUTF16Ptr(`Local\AboardLauncher-` + handle)
}

func createJob(handle string) (windows.Handle, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return 0, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;GA;;;" + sid + ")")
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	// The x/sys wrapper suppresses ERROR_ALREADY_EXISTS on success. Never
	// assign our process to an existing job, even in the event of a collision.
	raw, _, lastErr := createJobProc.Call(uintptr(unsafe.Pointer(&sa)), uintptr(unsafe.Pointer(jobName(handle)))) //nolint:gosec // Win32 keeps these arguments only for this call.
	job := windows.Handle(raw)
	if job == 0 {
		return 0, lastErr
	}
	if errors.Is(lastErr, windows.ERROR_ALREADY_EXISTS) {
		_ = windows.CloseHandle(job)
		return 0, lastErr
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	// Only an explicit breakaway can detach shared services. Ordinary
	// children, including shell commands, remain part of the launch.
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil { //nolint:gosec // Native Job Object information buffer.
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func openJob(handle string, access uint32) (windows.Handle, error) {
	raw, _, err := openJobProc.Call(uintptr(access|windows.READ_CONTROL), 0, uintptr(unsafe.Pointer(jobName(handle)))) //nolint:gosec // The name is a UTF-16 Win32 argument.
	if raw == 0 {
		return 0, err
	}
	job := windows.Handle(raw)
	err = checkJobOwner(job)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func checkJobOwner(job windows.Handle) error {
	sd, err := windows.GetSecurityInfo(job, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if owner == nil || !owner.Equals(user.User.Sid) {
		return errors.New("the Windows launcher job belongs to another account")
	}
	return nil
}

func inJob(process, job windows.Handle) (bool, error) {
	var member int32
	ok, _, err := isProcessInJobProc.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member))) //nolint:gosec // IsProcessInJob writes a Win32 BOOL.
	if ok == 0 {
		return false, err
	}
	return member != 0, nil
}

func birth(process windows.Handle) (uint64, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), nil
}

func activeProcesses(job windows.Handle) (uint32, error) {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION, including its native alignment.
	var info struct {
		totalUser, totalKernel, periodUser, periodKernel int64
		pageFaults, assigned, active, terminated         uint32
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil) //nolint:gosec // Native Job Object information buffer.
	return info.active, err
}

// inspect returns a job handle only after authenticating the recorded main
// process against both its creation time and the job's membership.
func inspect(rec record, access uint32) (launcher.State, windows.Handle, error) {
	job, jobErr := openJob(rec.Handle, access|jobQuery)
	if jobErr != nil && !errors.Is(jobErr, windows.ERROR_FILE_NOT_FOUND) {
		return launcher.Unknown, 0, fmt.Errorf("open Windows launcher job: %w", jobErr)
	}
	var missing bool
	if job == 0 {
		missing = true
	} else {
		active, err := activeProcesses(job)
		if err != nil || active == 0 {
			_ = windows.CloseHandle(job)
			if err != nil {
				return launcher.Unknown, 0, err
			}
			return launcher.Exited, 0, nil
		}
	}
	process, err := windows.OpenProcess(processIdentityAccess, false, rec.PID)
	if err != nil {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		if missing && errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return launcher.Exited, 0, nil
		}
		return launcher.Unknown, 0, err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	created, err := birth(process)
	if err != nil || created != rec.Born || missing {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		if err == nil && missing {
			wait, waitErr := windows.WaitForSingleObject(process, 0)
			if created != rec.Born || (waitErr == nil && wait == windows.WAIT_OBJECT_0) {
				return launcher.Exited, 0, nil
			}
		}
		return launcher.Unknown, 0, errors.Join(err, errors.New("the Windows launcher process identity is unverified"))
	}
	member, err := inJob(process, job)
	if err != nil || !member {
		_ = windows.CloseHandle(job)
		return launcher.Unknown, 0, errors.Join(err, errors.New("the Windows launcher process is not verified in the job"))
	}
	return launcher.Running, job, nil
}

// CurrentJob returns the private launcher handle only when the caller really
// belongs to this user's Job Object. An inherited variable alone is insufficient.
func CurrentJob() string {
	handle := os.Getenv(jobEnv)
	if !validHandle(handle) {
		return ""
	}
	job, err := openJob(handle, jobQuery)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(job) }()
	if member, err := inJob(windows.CurrentProcess(), job); err == nil && member {
		return handle
	}
	return ""
}
