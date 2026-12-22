package delivery_test

import (
	"bufio"
	"strings"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

func TestClaudeResumedBootIgnoresOldHooks(t *testing.T) {
	r := newRig(t)
	// Model a reused OS PID. The creation time distinguishes the processes
	// when a hook lacks the boot environment.
	old := delivery.Process{PID: 7104, Start: 100}
	current := delivery.Process{PID: 7104, Start: 200}
	request := func(op, boot string, proc *delivery.Process) delivery.Request {
		return delivery.Request{Op: op, Harness: "claude-code", Session: "s1", Boot: boot, Process: proc}
	}
	r.ok(request(delivery.OpRegister, "b1", &old))
	r.bind("claude-code", "s1", reviewer)
	oldWait := r.wait("s1", "b1", false)

	r.ok(request(delivery.OpRegister, "b2", &current))
	if got := oldWait.next(); got.Event != delivery.EventRelease {
		t.Fatalf("new boot did not release the original wait: %+v", got)
	}
	newWait := r.wait("s1", "b2", false)

	for _, identity := range []struct {
		boot string
		proc *delivery.Process
	}{{"b1", nil}, {"", &old}, {"b2", &old}} {
		r.ok(request(delivery.OpEnd, identity.boot, identity.proc))
		r.ok(request(delivery.OpPrompt, identity.boot, identity.proc))
		if got := r.ok(request(delivery.OpTurnStartReceipted, identity.boot, identity.proc)); got.Bundle != "" || got.HandoffID != "" {
			t.Fatalf("old prompt received delivery data: %+v", got)
		}
		for _, resumed := range []bool{false, true} {
			wait := request(delivery.OpWait, identity.boot, identity.proc)
			wait.Resumed = resumed
			if got := r.ok(wait); got.Event != delivery.EventRelease || got.Bundle != "" {
				t.Fatalf("old wait (resumed %t) was not released: %+v", resumed, got)
			}
		}
	}
	if got := r.ok(request(delivery.OpAgents, "", nil)); got.Boot != "b2" || len(got.Agents) != 1 || got.Agents[0] != reviewer {
		t.Fatalf("late hooks changed the current boot or seat: %+v", got)
	}
	if st := r.status(); st.OpenSessions != 1 {
		t.Fatalf("late hooks closed the current session: %+v", st)
	}
	r.post(reviewer, "only the current boot should get this", false)
	if body := newWait.bundle(); !strings.Contains(body, "only the current boot should get this") {
		t.Fatalf("wrong delivery to current boot: %q", body)
	}
	r.ok(request(delivery.OpEnd, "b2", &current))
	if st := r.status(); st.OpenSessions != 0 {
		t.Fatalf("current end hook did not close the session: %+v", st)
	}
}

func TestClaudeSwarmEndChecksTheRegisteredProcess(t *testing.T) {
	r := newRig(t)
	current := delivery.Process{PID: 7104, Start: 200}
	launcher := delivery.Process{PID: 8200, Start: 300}
	r.ok(delivery.Request{Op: delivery.OpRegister, Harness: "claude-code", Session: "s1", Boot: "b2", Process: &current})
	end := delivery.Request{Op: delivery.OpEnd, Harness: "claude-code", Session: "s1", Process: &launcher}
	r.ok(end)
	if r.status().OpenSessions != 1 {
		t.Fatal("a different process closed the live session")
	}
	r.procs.Kill(current)
	r.ok(end)
	if r.status().OpenSessions != 0 {
		t.Fatal("the exited harness still appears seated before the next swarm up")
	}
}

func TestClaudeResumeWaitRetriesUntilItsProcessRegisters(t *testing.T) {
	for _, oldClosed := range []bool{true, false} {
		name := "old-registration-still-open"
		if oldClosed {
			name = "old-session-closed"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			old := delivery.Process{PID: 7104, Start: 100}
			current := delivery.Process{PID: 7104, Start: 200}
			register := delivery.Request{Op: delivery.OpRegister, Harness: "claude-code", Session: "s1", Boot: "b1", Process: &old}
			r.ok(register)
			r.bind("claude-code", "s1", reviewer)
			if oldClosed {
				r.ok(delivery.Request{Op: delivery.OpEnd, Harness: "claude-code", Session: "s1", Boot: "b1", Process: &old})
			}
			r.post(reviewer, "wake the resumed session", false)
			r.clock.Advance(time.Second)
			wait := delivery.Request{
				V: delivery.ProtocolVersion, Op: delivery.OpWait, Harness: "claude-code",
				Session: "s1", Source: "resume", Started: r.clock.Now(), Process: &current,
			}
			if got := r.call(wait); got.Error == nil || got.Error.Code != delivery.CodeSessionStarting {
				t.Fatalf("resume wait must retry until its registration: %+v", got)
			}
			if got := r.ok(delivery.Request{Op: delivery.OpAgents, Harness: "claude-code", Session: "s1"}); got.Boot != "b1" {
				t.Fatalf("early wait changed the registered boot: %+v", got)
			}
			register.Source, register.Boot, register.Process = "resume", "b2", &current
			r.ok(register)

			conn := r.dial()
			defer func() { _ = conn.Close() }()
			if err := conn.SetDeadline(time.Now().Add(within)); err != nil {
				t.Fatal(err)
			}
			if err := delivery.WriteFrame(conn, wait); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(conn)
			var waiting delivery.Response
			if err := delivery.ReadFrame(reader, &waiting); err != nil || waiting.Event != delivery.EventWaiting || waiting.Boot != "b2" {
				t.Fatalf("retry didn't attach to the new boot: %+v, %v", waiting, err)
			}
			bundles := make(chan delivery.Response, 1)
			go func() {
				defer close(bundles)
				var resp delivery.Response
				if delivery.ReadFrame(reader, &resp) == nil {
					bundles <- resp
				}
			}()
			got, ok := await(t, r.clock, bundles, "delivery before the first prompt")
			if !ok || got.Event != delivery.EventDeliver || !strings.Contains(got.Bundle, "wake the resumed session") {
				t.Fatalf("the resumed session didn't receive the message: %+v", got)
			}
		})
	}
}
