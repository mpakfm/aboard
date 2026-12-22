package delivery

import (
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/clock"
)

func TestAgentRenameFocusedWake(t *testing.T) {
	ref := AgentRef{Name: "alpha", Board: "demo", Server: "https://example.invalid", MemberID: "mem_1"}
	s := &session{
		d:       &Daemon{cfg: Config{Clock: clock.NewFake(time.Unix(1000, 0))}, held: map[AgentKey]HeldMode{}},
		adapter: timerTestAdapter{}, restored: true,
		agents: map[AgentKey]*agentState{ref.Key(): newAgentState(ref, false)},
	}
	s.onInbox(t.Context(), inboxResult{agent: ref, mode: &HeldMode{Mode: ModeFocused, AgentName: "blue"}, msgs: []Message{
		{Seq: 1, To: []string{"all"}, Mentions: []string{"blue"}},
	}})
	offers := s.offers(s.queueFilter())
	if len(offers) != 1 || offers[0].agent.Name != "blue" || offers[0].agent.Key() != ref.Key() {
		t.Fatal("focused mode missed a mention on the renamed seat")
	}
}
