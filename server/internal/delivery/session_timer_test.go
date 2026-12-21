package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/clock"
)

// Like Codex, this adapter can queue work without an idle hook.
type timerTestAdapter struct{ Adapter }

func (timerTestAdapter) WaitsForIdle() bool { return false }

func TestGatherTimerWaitsUntilDeliveryIsPossible(t *testing.T) {
	f := clock.NewFake(time.Unix(1000, 0))
	ref := AgentRef{Name: "alpha", Board: "demo", Server: "https://example.invalid", MemberID: "mem_1"}
	s := &session{
		d:       &Daemon{cfg: Config{Clock: f}},
		adapter: timerTestAdapter{}, restored: true,
		agents: map[AgentKey]*agentState{ref.Key(): newAgentState(ref, false)},
	}
	s.onInbox(context.Background(), inboxResult{agent: ref, msgs: []Message{
		{FromHuman: true, Sender: "owner", Seq: 1, To: []string{"@alpha"}},
	}})
	f.Advance(QueueGather + time.Second)
	if next := s.nextTimer(); !next.IsZero() {
		t.Errorf("closed session armed timer at %v", next)
	}
	s.open = true
	s.refreshing = map[int64]bool{1: true}
	if next := s.nextTimer(); !next.IsZero() {
		t.Errorf("refresh in progress armed timer at %v", next)
	}
	delete(s.refreshing, 1)
	if next := s.nextTimer(); next.IsZero() || next.After(f.Now()) {
		t.Fatalf("expected pending delivery immediately after refresh, got %v", next)
	}
	if len(s.offers(s.queueFilter())) != 1 {
		t.Fatal("lost message on reopen")
	}
}
