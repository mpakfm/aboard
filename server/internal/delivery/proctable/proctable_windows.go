package proctable

import (
	"errors"
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lookup reads metadata from a single process handle. The start time is the raw
// Windows creation time in 100 ns units.
func lookup(pid int) (info, error) {
	if pid <= 0 || uint64(pid) > math.MaxUint32 {
		return info{}, errGone
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return info{}, errGone
	}
	if err != nil {
		return info{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	// A signaled handle means the process has terminated, even if it exited with
	// the same numeric code as STILL_ACTIVE.
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return info{}, fmt.Errorf("wait for process %d: %w", pid, err)
	}
	switch state {
	case windows.WAIT_OBJECT_0:
		return info{}, errGone
	case uint32(windows.WAIT_TIMEOUT):
	default:
		return info{}, fmt.Errorf("wait for process %d: unexpected result %d", pid, state)
	}

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return info{}, fmt.Errorf("read process %d creation time: %w", pid, err)
	}
	start := int64(creation.HighDateTime)<<32 | int64(creation.LowDateTime)

	var basic windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(handle, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), nil); err != nil { //nolint:gosec // Provide the native structure and its exact buffer size.
		return info{}, fmt.Errorf("read process %d parent: %w", pid, err)
	}
	name, err := imageName(handle)
	if err != nil {
		return info{}, fmt.Errorf("read process %d image: %w", pid, err)
	}
	return info{ppid: int(basic.InheritedFromUniqueProcessId), name: name, start: start}, nil
}

func imageName(handle windows.Handle) (string, error) {
	var short [windows.MAX_PATH]uint16
	path := short[:]
	size := uint32(windows.MAX_PATH)
	err := windows.QueryFullProcessImageName(handle, 0, &path[0], &size)
	if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		path = make([]uint16, windows.MAX_LONG_PATH)
		size = windows.MAX_LONG_PATH
		err = windows.QueryFullProcessImageName(handle, 0, &path[0], &size)
	}
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(path[:size]), nil
}
