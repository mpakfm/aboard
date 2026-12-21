package cli

import (
	"context"
	"strconv"
	"time"
)

// exitWithVar names a process this aboard process must not outlive. Tests set it to
// their own process id, so a local server, delivery daemon or hook they started stops
// when the test process dies, even when it is killed before it can stop them. It is
// unset for everyone else, and then nothing changes.
const exitWithVar = "ABOARD_EXIT_WITH_PID"

// exitWithCheckInterval is how often a process started with exitWithVar checks that the
// process it names still runs.
const exitWithCheckInterval = 200 * time.Millisecond

// exitWith returns a context that is canceled once the process named by value has
// exited, and a function that stops watching it. Canceling the context stops the
// server and the daemon the same way an interrupt does. An empty or malformed value
// watches nothing.
func exitWith(ctx context.Context, value string) (watched context.Context, stop func()) {
	pid, err := strconv.Atoi(value)
	if err != nil || pid <= 0 {
		return ctx, func() {}
	}
	runs, closeWatch := watchProcess(pid)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer closeWatch()
		tick := time.NewTicker(exitWithCheckInterval)
		defer tick.Stop()
		for runs() {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
		cancel()
	}()
	return ctx, func() {
		cancel()
		<-done
	}
}
