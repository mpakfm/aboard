package delivery_test

import (
	"strings"
	"testing"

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
