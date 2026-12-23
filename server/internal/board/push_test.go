package board_test

import (
	"context"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
)

func TestPushEligibility(t *testing.T) {
	w := newKeyWorld(t)
	ctx := context.Background()
	s, err := w.svc.StartBrowserSession(ctx, board.SessionStart{Key: w.owner})
	if err != nil {
		t.Fatal(err)
	}
	send := func(actor, to, body string) board.Message {
		p, e := w.svc.Authenticate(ctx, actor)
		if e != nil {
			t.Fatal(e)
		}
		m, e := w.svc.PostMessage(ctx, p, w.board, board.NewMessage{To: []string{to}, Body: body})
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

func TestPrivateAskPushOnlyWhileWaitingForItsAddressee(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newTeamWorld(t)
	browser := func(p board.Principal) board.StartedSession {
		code, err := w.svc.CreateLoginCode(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		s, err := w.svc.StartBrowserSession(ctx, board.SessionStart{Code: code.Code})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	sam, maya := browser(w.sam), browser(w.maya)
	m, err := w.svc.PostMessage(ctx, w.samAgent, w.board, board.NewMessage{To: []string{"@maya"}, Body: "Question @sam", Ask: &board.NewAsk{}})
	if err != nil {
		t.Fatal(err)
	}
	can := func(s board.StartedSession) bool { return w.svc.PushEligible(ctx, s.Session.ID, s.Person.ID, m) }
	if !can(maya) || can(sam) || len(m.Mentions) != 0 {
		t.Fatal("private mention changed push delivery")
	}
	_, err = w.svc.PostMessage(ctx, w.maya, w.board, board.NewMessage{Body: "No", ReplyTo: &m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if can(maya) {
		t.Fatal("queued push woke recipient after answer")
	}
}

func TestDeletedMessageDoesNotSendQueuedPush(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newTeamWorld(t)
	code, err := w.svc.CreateLoginCode(ctx, w.maya)
	if err != nil {
		t.Fatal(err)
	}
	s, err := w.svc.StartBrowserSession(ctx, board.SessionStart{Code: code.Code})
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.svc.PostMessage(ctx, w.sam, w.board, board.NewMessage{To: []string{"@maya"}, Body: "Wrong board"})
	if err != nil {
		t.Fatal(err)
	}
	eligible := func() bool { return w.svc.PushEligible(ctx, s.Session.ID, s.Person.ID, m) }
	if !eligible() {
		t.Fatal("missing direct notification")
	}
	if _, err := w.svc.DeleteMessage(ctx, w.sam, m.ID); err != nil {
		t.Fatal(err)
	}
	if eligible() {
		t.Fatal("queued push survived deletion")
	}
}
