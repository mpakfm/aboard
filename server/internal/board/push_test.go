package board_test

import (
	"context"
	"github.com/leonidas1712/aboard/server/internal/board"
	"testing"
)

func TestPushEligibility(t *testing.T) {
	w := newKeyWorld(t)
	ctx := context.Background()
	s, err := w.svc.StartBrowserSession(ctx, board.SessionStart{Key: w.owner})
	if err != nil {
		t.Fatal(err)
	}
	send := func(actor, to, body string) board.Message {
		m, e := w.svc.PostMessage(ctx, w.auth(t, actor), w.board, board.NewMessage{To: []string{to}, Body: body})
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	can := func(m board.Message) bool { return w.svc.PushEligible(ctx, s.Session.ID, s.Person.ID, m) }
	direct := send(w.agent, "@alex", "direct")
	if !can(direct) || !can(send(w.agent, "all", "hello @alex")) {
		t.Fatal("missing directed notification")
	}
	if can(send(w.agent, "all", "general")) || can(send(w.owner, "all", "@alex own")) || w.svc.PushEligible(ctx, s.Session.ID, "wrong", direct) {
		t.Fatal("false notification")
	}
	if _, err = w.svc.SignOut(ctx, w.auth(t, s.Token)); err != nil {
		t.Fatal(err)
	}
	if can(direct) {
		t.Fatal("signed out")
	}
}
