package winlaunch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/launcher"
	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

// ProcThreadAttributeJobList (13) with PROC_THREAD_ATTRIBUTE_INPUT. Windows 10+
// can attach the new process before exposing a runnable or orphaned child.
const procThreadAttributeJobList = 0x0002000d

func createProcess(req launcher.StartRequest, job windows.Handle, logPath string) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation
	path, err := exec.LookPath(req.Argv[0])
	if err != nil {
		return pi, fmt.Errorf("locate the executable: %w", err)
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".exe" && ext != ".com" {
		return pi, errors.New("the Windows launcher needs a native executable, not a shell script")
	}
	app, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return pi, err
	}
	argv := append([]string{path}, req.Argv[1:]...)
	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return pi, err
	}
	cwd, err := windows.UTF16PtrFromString(req.Dir)
	if err != nil {
		return pi, err
	}
	env, err := environment(req.Env)
	if err != nil {
		return pi, err
	}
	const flags = windows.CREATE_SUSPENDED | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT
	headless := req.Mode == launcher.ModeHeadless
	attrCount := uint32(1)
	if headless {
		attrCount++
	}
	attrs, err := windows.NewProcThreadAttributeList(attrCount)
	if err != nil {
		return pi, err
	}
	defer attrs.Delete()
	if err := attrs.Update(procThreadAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil { //nolint:gosec // Typed job handle as a one-entry native attribute list.
		return pi, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	createFlags := uint32(flags | windows.CREATE_NEW_CONSOLE)
	if headless {
		createFlags = flags | windows.CREATE_NO_WINDOW
		in, out, err := headlessFiles(logPath)
		if err != nil {
			return pi, err
		}
		defer func() { _ = windows.CloseHandle(in); _ = windows.CloseHandle(out) }()
		si.Flags = windows.STARTF_USESTDHANDLES
		si.StdInput, si.StdOutput, si.StdErr = in, out, out
		files := [2]windows.Handle{in, out}
		if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&files[0]), unsafe.Sizeof(files)); err != nil { //nolint:gosec // These two handles are the entire inheritance list.
			return pi, err
		}
	}
	err = windows.CreateProcess(app, commandLine, nil, nil, headless, createFlags, &env[0], cwd, &si.StartupInfo, &pi)
	return pi, err
}

func headlessFiles(logPath string) (windows.Handle, windows.Handle, error) {
	log, err := privatefs.OpenNoFollow(logPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = log.Close() }()
	null, err := os.Open("NUL")
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = null.Close() }()
	in, err := duplicateForChild(windows.Handle(null.Fd()), windows.FILE_GENERIC_READ)
	if err != nil {
		return 0, 0, err
	}
	// The child can only append; it cannot overwrite an older turn's output.
	out, err := duplicateForChild(windows.Handle(log.Fd()), windows.FILE_APPEND_DATA|windows.SYNCHRONIZE)
	if err != nil {
		_ = windows.CloseHandle(in)
		return 0, 0, err
	}
	return in, out, nil
}

func duplicateForChild(source windows.Handle, access uint32) (windows.Handle, error) {
	current := windows.CurrentProcess()
	var child windows.Handle
	err := windows.DuplicateHandle(current, source, current, &child, access, true, 0)
	return child, err
}

func environment(overrides map[string]string) ([]uint16, error) {
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		if len(entry) == 0 {
			continue
		}
		// Drive-specific Windows entries can start with '='.
		if idx := strings.IndexByte(entry[1:], '='); idx >= 0 {
			values[strings.ToUpper(entry[:idx+1])] = entry
		}
	}
	overridden := make(map[string]bool, len(overrides))
	for key, value := range overrides {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return nil, errors.New("invalid launcher environment entry")
		}
		fold := strings.ToUpper(key)
		if overridden[fold] {
			return nil, errors.New("ambiguous case-insensitive launcher environment entry")
		}
		overridden[fold] = true
		values[fold] = key + "=" + value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var block []uint16
	for _, key := range keys {
		units, err := windows.UTF16FromString(values[key])
		if err != nil {
			return nil, err
		}
		block = append(block, units...)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0), nil
}
