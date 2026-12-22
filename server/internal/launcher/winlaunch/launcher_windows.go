// Package winlaunch runs Windows harness sessions in private Job Objects.
package winlaunch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"github.com/leonidas1712/aboard/server/internal/launcher"
	"github.com/leonidas1712/aboard/server/internal/privatefs"
)

// Launcher starts an interactive Windows console (windows) or a background
// session (headless). Both modes share the same per-swarm launcher state.
type Launcher struct {
	// RequestStop asks a verified runner to clear its presence before the
	// launcher reaps any children that remain in its job.
	RequestStop func(context.Context, string, int, uint64)
	Dir         string
	Name        string
}

const jobEnv = "ABOARD_WINDOWS_JOB"

var _ launcher.Launcher = Launcher{}

// Info returns the run mode this launcher supports.
func (l Launcher) Info(context.Context) (launcher.Info, error) {
	var mode string
	switch l.Name {
	case "windows":
		mode = launcher.ModeInteractive
	case "headless":
		mode = launcher.ModeHeadless
	default:
		return launcher.Info{}, launcher.Errorf("invalid_request", "Use windows or headless.", "Unknown Windows launcher %q.", l.Name)
	}
	return launcher.Info{Name: l.Name, Modes: []string{mode}}, nil
}

// Start starts a harness suspended in its own job, and publishes its handle
// before resuming it. The private guard serializes launches for the same agent.
func (l Launcher) Start(ctx context.Context, req launcher.StartRequest) (launcher.Started, error) {
	return l.StartRecorded(ctx, req, nil)
}

// StartRecorded commits the swarm handle while the child is still suspended.
// If the caller exits or cannot persist it, no unmanageable session starts.
func (l Launcher) StartRecorded(ctx context.Context, req launcher.StartRequest, publish func(launcher.Started) error) (launcher.Started, error) {
	if !sessionName.MatchString(req.Swarm) || !sessionName.MatchString(req.Agent) || len(req.Argv) == 0 || req.Argv[0] == "" || !filepath.IsAbs(req.Dir) || !filepath.IsAbs(l.Dir) {
		return launcher.Started{}, launcher.Errorf("invalid_request", "Use an absolute directory and send the swarm, agent and command.", "Invalid Windows launcher start request.")
	}
	info, err := l.Info(ctx)
	if err != nil {
		return launcher.Started{}, err
	}
	if !info.Supports(req.Mode) {
		return launcher.Started{}, launcher.Errorf("mode_unsupported", "Use windows for a console or headless for a background session.", "%s cannot run mode %q.", info.Name, req.Mode)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	paths := l.sessionPaths(req.Swarm, req.Agent)
	unlock, err := lockSession(ctx, paths)
	if err != nil {
		return launcher.Started{}, startFailed(err)
	}
	defer unlock()
	rec, err := readRecord(paths.record)
	if err == nil {
		state, job, _ := inspect(rec, 0)
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		if state != launcher.Exited {
			return launcher.Started{}, launcher.Errorf("already_running", "Check this session with aboard swarm ps, or stop it with aboard swarm down.", "%s still runs or could not be verified in swarm %s.", req.Agent, req.Swarm)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return launcher.Started{}, startFailed(err)
	}
	started, err := launch(ctx, req, paths, publish)
	if err != nil {
		return launcher.Started{}, startFailed(err)
	}
	return started, nil
}

func startFailed(err error) error {
	return launcher.Errorf("start_failed", "Check the native executable, working directory and launcher profile.", "Couldn't start the Windows session: %v", err)
}

func launch(ctx context.Context, req launcher.StartRequest, paths sessionPaths, publish func(launcher.Started) error) (launcher.Started, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return launcher.Started{}, err
	}
	handle := handlePrefix + hex.EncodeToString(nonce[:])
	job, err := createJob(handle)
	if err != nil {
		return launcher.Started{}, fmt.Errorf("create job: %w", err)
	}
	defer func() { _ = windows.CloseHandle(job) }()
	env := maps.Clone(req.Env)
	if env == nil {
		env = make(map[string]string)
	}
	env[jobEnv] = handle
	req.Env = env
	pi, err := createProcess(req, job, paths.log)
	if err != nil {
		return launcher.Started{}, fmt.Errorf("create suspended process: %w", err)
	}
	defer func() { _ = windows.CloseHandle(pi.Thread); _ = windows.CloseHandle(pi.Process) }()
	started := false
	defer func() {
		if !started {
			_ = windows.TerminateJobObject(job, 1)
		}
	}()
	born, err := birth(pi.Process)
	if err != nil || born == 0 {
		return launcher.Started{}, fmt.Errorf("read creation time: %w", errors.Join(err, errors.New("unverified Windows process creation time")))
	}
	ready, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return launcher.Started{}, err
	}
	defer func() { _ = windows.CloseHandle(ready) }()
	handoff, err := startKeeper(ctx, job, pi.Process, ready)
	if err != nil {
		return launcher.Started{}, fmt.Errorf("start job keeper: %w", err)
	}
	defer func() { _ = handoff.Close() }()
	if err := waitKeeper(ctx, ready); err != nil {
		return launcher.Started{}, err
	}
	if err := writeRecord(paths.record, record{Handle: handle, PID: pi.ProcessId, Born: born}); err != nil {
		return launcher.Started{}, err
	}
	attach := ""
	if req.Mode == launcher.ModeHeadless {
		attach = "Get-Content -LiteralPath '" + strings.ReplaceAll(paths.log, "'", "''") + "' -Wait"
	}
	result := launcher.Started{Handle: handle, PID: int(pi.ProcessId), Attach: attach}
	if publish != nil {
		if err := publish(result); err != nil {
			return launcher.Started{}, fmt.Errorf("publish the swarm handle: %w", err)
		}
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return launcher.Started{}, fmt.Errorf("resume Windows session: %w", err)
	}
	if _, err := handoff.Write([]byte{1}); err != nil {
		return launcher.Started{}, fmt.Errorf("commit the job handoff: %w", err)
	}
	started = true
	return result, nil
}

func (l Launcher) validateRef(ref launcher.Ref) error {
	if !filepath.IsAbs(l.Dir) || !sessionName.MatchString(ref.Swarm) || !sessionName.MatchString(ref.Agent) || !validHandle(ref.Handle) {
		return launcher.Errorf("invalid_request", "Pass the swarm, agent and handle returned by start.", "Invalid Windows launcher reference.")
	}
	return nil
}

// Status checks the current record in this profile rather than accepting a PID
// or a job name directly from a caller.
func (l Launcher) Status(ctx context.Context, ref launcher.Ref) (launcher.State, error) {
	return l.check(ctx, ref, false)
}

// Stop terminates the verified session tree and waits up to ten seconds.
func (l Launcher) Stop(ctx context.Context, ref launcher.Ref) (launcher.State, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return l.check(ctx, ref, true)
}

func (l Launcher) check(ctx context.Context, ref launcher.Ref, stop bool) (launcher.State, error) {
	if err := l.validateRef(ref); err != nil {
		return "", err
	}
	paths := l.sessionPaths(ref.Swarm, ref.Agent)
	if err := privatefs.CheckDir(paths.dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return launcher.Exited, nil
		}
		return launcher.Unknown, err
	}
	var release func()
	var err error
	if stop {
		release, err = lockSession(ctx, paths)
	} else {
		release, err = privatefs.PinProfile(paths.dir)
	}
	if err != nil {
		return launcher.Unknown, err
	}
	defer release()
	rec, err := readRecord(paths.record)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && rec.Handle != ref.Handle) {
		return launcher.Exited, nil
	}
	if err != nil {
		return launcher.Unknown, err
	}
	var access uint32
	if stop {
		access = jobTerminate
	}
	state, job, err := inspect(rec, access)
	if job != 0 {
		defer func() { _ = windows.CloseHandle(job) }()
	}
	if !stop && state == launcher.Unknown {
		return state, nil
	}
	if err != nil || !stop {
		return state, err
	}
	if state == launcher.Running {
		if l.RequestStop != nil && l.Name == "headless" {
			grace, cancel := context.WithTimeout(ctx, 5*time.Second)
			l.RequestStop(grace, rec.Handle, int(rec.PID), rec.Born)
			cancel()
		}
		if err := terminate(ctx, job); err != nil {
			return launcher.Unknown, err
		}
	}
	if err := os.Remove(paths.record); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return launcher.Exited, err
	}
	return launcher.Exited, nil
}

func terminate(ctx context.Context, job windows.Handle) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := windows.TerminateJobObject(job, 1); err != nil {
		return err
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		active, err := activeProcesses(job)
		if err != nil || active == 0 {
			return err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
