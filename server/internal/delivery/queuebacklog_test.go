package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

type wakeProbe struct {
	delivery.Adapter
	attempts chan map[string]bool
}

func (p wakeProbe) ResumeQueued(_ context.Context, _, _ string, hashes map[string]bool) error {
	p.attempts <- hashes
	return nil
}

func TestCodexResumeKeepsAcceptedHead(t *testing.T) {
	for _, tc := range []struct {
		name               string
		seen, end, restart bool
	}{
		{"unloaded after acceptance", true, true, false},
		{"before first turn", false, false, false},
		{"unloaded before first turn and restarted", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.status()
			probe := wakeProbe{Adapter: r.codex, attempts: make(chan map[string]bool, 2)}
			r.configure = func(cfg *delivery.Config) {
				cfg.CodexResume = []string{"t1"}
				cfg.Adapters = []delivery.Adapter{probe}
			}
			r.restart()
			req := delivery.Request{Op: delivery.OpRegister, Harness: "codex", Session: "t1", Boot: "b1"}
			r.ok(req)
			r.bind("codex", "t1", reviewer)
			if tc.seen {
				req.Op = delivery.OpPrompt
				r.ok(req)
				req.Op = delivery.OpTurnEnd
				r.ok(req)
			}
			first := r.post(reviewer, "first wake", false)
			r.eventually("first accepted", delivery.QueueGather, func() bool { return len(probe.attempts) == 1 })
			r.eventually("first acknowledged", 0, func() bool { return r.server.Cursor(reviewer) == first })
			if tc.end {
				req.Op = delivery.OpEnd
				r.ok(req)
			}
			if tc.restart {
				r.restart()
				r.status()
			}
			r.clock.Advance(2 * delivery.StallAfter)
			r.post(reviewer, "second wake", false)
			r.eventually("second accepted", delivery.QueueGather, func() bool { return len(probe.attempts) == 2 })
			got := r.codex.Handed("t1")
			if len(got) != 2 || strings.Contains(got[1], "first wake") || !strings.Contains(got[1], "second wake") {
				t.Fatalf("unexpected replay: %q", got)
			}
			<-probe.attempts
			hashes := <-probe.attempts
			if !hashes[delivery.BundleHash(got[0])] || !hashes[delivery.BundleHash(got[1])] {
				t.Fatal("the first accepted input can still be at the head of the queue")
			}
			if !tc.seen && len(r.stalledSeqs()) != 0 {
				t.Fatal("reported a stall before observing any turns")
			}
			req.Op = delivery.OpPrompt
			r.ok(req)
			if len(r.stalledSeqs()) != 0 {
				t.Fatal("still stalled after the turn started")
			}
		})
	}
}

func TestCodexResumeRestoresStallDeadline(t *testing.T) {
	proc := &delivery.Process{PID: 7123, Start: 1}
	for _, tc := range []struct {
		name     string
		downtime time.Duration
		process  *delivery.Process
		busy     bool
	}{
		{"expired", 2 * delivery.StallAfter, nil, false},
		{"remaining", delivery.StallAfter / 2, nil, false},
		{"process exited", 2 * delivery.StallAfter, proc, false},
		{"process exited before deadline", delivery.StallAfter / 2, proc, false},
		{"busy after process exit", 2 * delivery.StallAfter, proc, true},
	} {
		t.Run(tc.name, func(t *testing.T) { testResumeAfterRestart(t, tc.downtime, tc.process, tc.busy) })
	}
}

func testResumeAfterRestart(t *testing.T, downtime time.Duration, proc *delivery.Process, busy bool) {
	r := newRig(t)
	r.status()
	probe := wakeProbe{Adapter: r.codex, attempts: make(chan map[string]bool, 2)}
	r.configure = func(cfg *delivery.Config) {
		cfg.CodexResume = []string{"t1"}
		cfg.Adapters = []delivery.Adapter{probe}
	}
	r.restart()
	req := delivery.Request{Op: delivery.OpRegister, Harness: "codex", Session: "t1", Boot: "b1", Process: proc}
	r.ok(req)
	r.bind("codex", "t1", reviewer)
	req.Op = delivery.OpPrompt
	r.ok(req)
	req.Op = delivery.OpTurnEnd
	r.ok(req)
	first := r.post(reviewer, "first wake", false)
	r.eventually("first accepted", delivery.QueueGather, func() bool { return len(probe.attempts) == 1 })
	r.eventually("first acknowledged", 0, func() bool { return r.server.Cursor(reviewer) == first })
	if len(r.stalledSeqs()) != 0 {
		t.Fatal("first delivery already stalled before restart")
	}
	r.stop()
	if proc != nil {
		r.procs.Kill(*proc) // No SessionEnd while the daemon is down.
	}
	r.clock.Advance(downtime)
	r.start()
	r.status()
	if proc != nil {
		r.eventually("dead process closed", 0, func() bool { return r.status().OpenSessions == 0 })
	}
	if downtime < delivery.StallAfter {
		if len(r.stalledSeqs()) != 0 {
			t.Fatal("delivery stalled too early on restart")
		}
		r.clock.Advance(delivery.StallAfter - downtime)
		r.eventually("original stall deadline", 0, func() bool { return len(r.stalledSeqs()) == 1 })
	}
	r.codex.SetBusy(busy)
	r.post(reviewer, "second wake", false)
	if busy {
		r.eventually("busy handoff", delivery.QueueGather, func() bool { return r.codex.Attempts() >= 2 })
		r.codex.SetBusy(false)
	}
	r.eventually("wake after restart", delivery.QueueGather, func() bool { return len(probe.attempts) == 2 })
	got := r.codex.Handed("t1")
	if len(got) != 2 || !strings.Contains(got[0], "first wake") || strings.Contains(got[1], "first wake") || !strings.Contains(got[1], "second wake") {
		t.Fatalf("unexpected replay: %q", got)
	}
	<-probe.attempts
	hashes := <-probe.attempts
	if !hashes[delivery.BundleHash(got[0])] || !hashes[delivery.BundleHash(got[1])] {
		t.Fatal("lost the accepted queue head across restart")
	}
}

type delayedWake struct {
	delivery.Adapter
	started chan context.Context
}

func (p delayedWake) ResumeQueued(ctx context.Context, _, _ string, _ map[string]bool) error {
	p.started <- ctx
	<-ctx.Done()
	return ctx.Err()
}

func TestCodexResumeCancelsObsoleteWriter(t *testing.T) {
	for _, change := range []string{"move", "boot", "replace"} {
		t.Run(change, func(t *testing.T) {
			r := newRig(t)
			r.status()
			probe := delayedWake{Adapter: r.codex, started: make(chan context.Context, 1)}
			r.configure = func(cfg *delivery.Config) {
				cfg.CodexResume = []string{"t1"}
				cfg.Adapters = []delivery.Adapter{probe}
			}
			r.restart()
			req := delivery.Request{Op: delivery.OpRegister, Harness: "codex", Session: "t1", Boot: "b1"}
			r.ok(req)
			r.bind("codex", "t1", reviewer)
			r.post(reviewer, "wait to resume", false)
			r.eventually("private writer waiting", delivery.QueueGather, func() bool { return len(probe.started) > 0 })
			wake := <-probe.started
			switch change {
			case "move":
				r.bind("codex", "t2", reviewer)
				req.Op = delivery.OpBoundary
				r.ok(req) // Barrier after the old session handles release.
			case "boot":
				req.Boot = "b2"
				r.ok(req)
			case "replace":
				next := reviewer
				next.Name, next.MemberID = "new", "mem_new"
				r.bind("codex", "t1", next)
			}
			if wake.Err() == nil {
				t.Fatal("old resume still allowed")
			}
		})
	}
}

func TestCodexResumeAfterCrashAndStall(t *testing.T) {
	r := newRig(t)
	proc := delivery.Process{PID: 7123, Start: 1}
	req := delivery.Request{Op: delivery.OpRegister, Harness: "codex", Session: "t1", Boot: "b1", Process: &proc}
	r.ok(req)
	r.bind("codex", "t1", reviewer)
	req.Op = delivery.OpPrompt
	r.ok(req)
	r.procs.Kill(proc)
	r.eventually("closed during turn", delivery.LivenessCheck, func() bool { return r.status().OpenSessions == 0 })
	probe := wakeProbe{Adapter: r.codex, attempts: make(chan map[string]bool, 2)}
	r.configure = func(cfg *delivery.Config) {
		cfg.CodexResume = []string{"t1"}
		cfg.Adapters = []delivery.Adapter{probe}
	}
	r.restart()
	r.status()
	r.clock.Advance(2 * delivery.IdleExit)
	r.post(reviewer, "first wake", false)
	r.eventually("accepted but stalled", time.Second, func() bool { return len(r.stalledSeqs()) == 1 })
	r.post(reviewer, "second wake", false)
	r.eventually("another wake", delivery.QueueGather, func() bool { return len(r.codex.Handed("t1")) >= 2 })
	got := r.codex.Handed("t1")
	if len(got) != 2 || !strings.Contains(got[0], "first wake") || strings.Contains(got[1], "first wake") || !strings.Contains(got[1], "second wake") {
		t.Fatalf("unexpected wake bundles: %q", got)
	}
	r.eventually("both resume attempts", 0, func() bool { return len(probe.attempts) == 2 })
	first, second := <-probe.attempts, <-probe.attempts
	if len(first) != 1 || len(second) != 2 {
		t.Fatal("the stalled bundle must still be eligible at the queue head")
	}
	for hash := range first {
		if !second[hash] {
			t.Fatal("the second wake forgot the first bundle")
		}
	}
}

func TestBusyQueueWaitsAndCoalescesOnlyUnreadMessagesAtTurnEnd(t *testing.T) {
	r := newRig(t)
	req := func(op string) delivery.Request {
		return delivery.Request{Op: op, Harness: "codex", Session: "busy-backlog", Boot: "b1"}
	}
	r.ok(req(delivery.OpRegister))
	r.bind("codex", "busy-backlog", reviewer)
	r.ok(req(delivery.OpPrompt))

	postWhileBusy := func(body string) int {
		t.Helper()
		seq := r.post(reviewer, body, false)
		r.eventually("message observed during the busy turn", 0, func() bool {
			return len(r.codex.Handed("busy-backlog")) > 0 ||
				strings.Contains(r.ok(req(delivery.OpBoundary)).Notice, fmt.Sprintf("#%d ", seq))
		})
		r.clock.Advance(2 * delivery.QueueGather)
		r.ok(req(delivery.OpBoundary))
		r.ok(req(delivery.OpBoundary))
		if got := r.codex.Handed("busy-backlog"); len(got) != 0 {
			t.Fatalf("busy-turn messages became separate external queue entries: %q", got)
		}
		return seq
	}

	old := postWhileBusy("already read elsewhere")
	if err := r.server.Ack(context.Background(), reviewer, old); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Hour)
	postWhileBusy("remaining first")
	r.clock.Advance(time.Hour)
	last := postWhileBusy("remaining second")
	r.ok(req(delivery.OpTurnEnd))
	r.eventually("one coalesced turn-end bundle", delivery.QueueGather, func() bool {
		return len(r.codex.Handed("busy-backlog")) > 0
	})
	got := r.codex.Handed("busy-backlog")
	if len(got) != 1 || strings.Contains(got[0], "already read elsewhere") ||
		!strings.Contains(got[0], "remaining first") || !strings.Contains(got[0], "remaining second") {
		t.Fatalf("want one bundle with only both unread messages: %q", got)
	}
	r.eventually("coalesced acknowledgement", 0, func() bool {
		return r.server.Cursor(reviewer) == last
	})
}

func TestCodexStopTakesCombinedBundleWithoutExternalQueue(t *testing.T) {
	r := newRig(t)
	req := func(op string) delivery.Request {
		return delivery.Request{Op: op, Harness: "codex", Session: "stop-bundle", Boot: "b1"}
	}
	r.ok(req(delivery.OpRegister))
	r.bind("codex", "stop-bundle", reviewer)
	r.ok(req(delivery.OpPrompt))
	r.post(reviewer, "first at stop", false)
	r.post(reviewer, "second at stop", false)
	h := r.wait("stop-bundle", "b1", false, "codex")
	got := h.bundle()
	if !strings.Contains(got, "first at stop") || !strings.Contains(got, "second at stop") {
		t.Fatalf("missing combined Stop context: %q", got)
	}
	if queued := r.codex.Handed("stop-bundle"); len(queued) != 0 {
		t.Fatalf("Stop delivery used external queue: %q", queued)
	}
}

type failingRefresh struct {
	delivery.Server
	fail      atomic.Bool
	attempted chan struct{}
}

func (s *failingRefresh) Inbox(ctx context.Context, ref delivery.AgentRef) (msgs []delivery.Message, cursor int, mode *delivery.HeldMode, err error) {
	if s.fail.Load() {
		select {
		case s.attempted <- struct{}{}:
		default:
		}
		return nil, 0, nil, errors.New("temporary inbox failure")
	}
	return s.Server.Inbox(ctx, ref)
}

func TestHooksDoNotHandCachedMessagesWhenFreshReadFails(t *testing.T) {
	for _, op := range []string{delivery.OpBoundary, delivery.OpTurnStart} {
		t.Run(op, func(t *testing.T) {
			var remote *failingRefresh
			r := newRigWithServer(t, func(s delivery.Server) delivery.Server {
				remote = &failingRefresh{Server: s, attempted: make(chan struct{}, 20)}
				return remote
			})
			req := func(operation string) delivery.Request {
				return delivery.Request{Op: operation, Harness: "codex", Session: "hook-refresh", Boot: "b1"}
			}
			r.ok(req(delivery.OpRegister))
			r.bind("codex", "hook-refresh", reviewer)
			r.ok(req(delivery.OpPrompt))
			seq := r.post(reviewer, "unread peer", false)
			r.eventually("peer cached during busy turn", 0, func() bool {
				return strings.Contains(r.ok(req(delivery.OpBoundary)).Notice, fmt.Sprintf("#%d ", seq))
			})
			if op == delivery.OpBoundary {
				r.postFromOwner(reviewer, "unread owner")
			}
			remote.fail.Store(true)
			r.eventually("hook attempts fresh read", 0, func() bool {
				got := r.ok(req(op))
				if strings.Contains(got.Bundle, "unread peer") || strings.Contains(got.Bundle, "unread owner") {
					t.Fatalf("failed fresh read handed cached text: %q", got.Bundle)
				}
				select {
				case <-remote.attempted:
					return true
				default:
					return false
				}
			})
			if r.server.Cursor(reviewer) != 0 {
				t.Fatal("failed read moved the cursor")
			}
		})
	}
}

func TestTurnEndDoesNotHandCachedMessagesWhenFreshReadFails(t *testing.T) {
	var remote *failingRefresh
	r := newRigWithServer(t, func(s delivery.Server) delivery.Server {
		remote = &failingRefresh{Server: s, attempted: make(chan struct{}, 20)}
		return remote
	})
	req := func(op string) delivery.Request {
		return delivery.Request{Op: op, Harness: "codex", Session: "failed-refresh", Boot: "b1"}
	}
	r.ok(req(delivery.OpRegister))
	r.bind("codex", "failed-refresh", reviewer)
	r.ok(req(delivery.OpPrompt))
	seq := r.post(reviewer, "now read elsewhere", false)
	r.eventually("initial message observed", 0, func() bool { return strings.Contains(r.ok(req(delivery.OpBoundary)).Notice, fmt.Sprintf("#%d ", seq)) })
	// Fail reads before the message is read elsewhere, so the daemon can't learn of the
	// read through a refresh in between: its cache still holds the message at turn end.
	remote.fail.Store(true)
	if err := r.server.Ack(context.Background(), reviewer, seq); err != nil {
		t.Fatal(err)
	}
	r.ok(req(delivery.OpTurnEnd))
	// Advance on each poll: the gather timer may be armed after a single advance.
	r.eventually("fresh read attempted", delivery.QueueGather, func() bool {
		select {
		case <-remote.attempted:
			return true
		default:
			return false
		}
	})
	r.ok(req(delivery.OpAgents))
	if got := r.codex.Handed("failed-refresh"); len(got) != 0 {
		t.Fatalf("failed fresh read handed stale cached text: %q", got)
	}
	remote.fail.Store(false)
	r.clock.Advance(2 * delivery.QueueGather)
	r.ok(req(delivery.OpAgents))
	if got := r.codex.Handed("failed-refresh"); len(got) != 0 {
		t.Fatalf("already-read text was handed after recovery: %q", got)
	}
}

func TestCodexStopOversizedMessageStaysUnreadAndGetsReadHint(t *testing.T) {
	r := newRig(t)
	req := func(op string) delivery.Request {
		return delivery.Request{Op: op, Harness: "codex", Session: "large-stop", Boot: "b1"}
	}
	r.ok(req(delivery.OpRegister))
	r.bind("codex", "large-stop", reviewer)
	r.ok(req(delivery.OpPrompt))
	r.post(reviewer, strings.Repeat("large body ", 1000), false)
	got := r.wait("large-stop", "b1", false, "codex").bundle()
	if len(got) > 2000 || !strings.Contains(got, "aboard inbox") {
		t.Fatalf("Stop must return a bounded read hint: %d bytes %q", len(got), got)
	}
	if r.server.Cursor(reviewer) != 0 || len(r.codex.Handed("large-stop")) != 0 {
		t.Fatal("oversized Stop context was acknowledged or queued externally")
	}
}

func TestBusyCodexTurnDoesNotQueueBacklogAfterDaemonRestart(t *testing.T) {
	r := newRig(t)
	req := func(op string) delivery.Request {
		return delivery.Request{Op: op, Harness: "codex", Session: "restart-busy", Boot: "b1"}
	}
	r.ok(req(delivery.OpRegister))
	r.bind("codex", "restart-busy", reviewer)
	r.ok(req(delivery.OpPrompt))
	seq := r.post(reviewer, "waiting across daemon restart", false)
	r.eventually("initial message observed", 0, func() bool { return strings.Contains(r.ok(req(delivery.OpBoundary)).Notice, fmt.Sprintf("#%d ", seq)) })
	r.stop()
	r.start()
	r.eventually("restart observed pending message", 0, func() bool {
		return strings.Contains(r.ok(req(delivery.OpBoundary)).Notice, fmt.Sprintf("#%d ", seq)) || len(r.codex.Handed("restart-busy")) > 0
	})
	r.clock.Advance(2 * delivery.QueueGather)
	r.ok(req(delivery.OpAgents))
	if got := r.codex.Handed("restart-busy"); len(got) != 0 {
		t.Fatalf("daemon restart queued a known busy turn: %q", got)
	}
	if got := r.wait("restart-busy", "b1", false, "codex").bundle(); !strings.Contains(got, "waiting across daemon restart") {
		t.Fatalf("Stop lost pending message: %q", got)
	}
}
