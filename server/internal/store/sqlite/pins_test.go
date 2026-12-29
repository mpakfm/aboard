package sqlite

import (
	"crypto/rand"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
	"github.com/leonidas1712/aboard/server/internal/events"
	"github.com/leonidas1712/aboard/server/internal/ids"
	"github.com/leonidas1712/aboard/server/internal/notify"
)

func TestPinsUpgradeAndReopen(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pins.db")
	old := databaseAt(t, path, 43)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	open := func() (*Store, *board.Service) {
		t.Helper()
		st, err := Open(ctx, path, clk)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		svc := board.New(st, notify.NewInProcess(), clk, ids.New(rand.Reader), []byte("test digest key"),
			board.Config{ServerID: "srv_TEST", Mode: "local"}, slog.New(slog.DiscardHandler))
		return st, svc
	}
	st, svc := open()
	token, err := svc.BootstrapOwner(ctx, "alex", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := svc.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	v, err := svc.CreateBoard(ctx, owner, board.NewBoard{Name: "docs"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := svc.PostMessage(ctx, owner, "docs", board.NewMessage{Body: "root"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := svc.PostMessage(ctx, owner, "docs", board.NewMessage{Body: "reply", ReplyTo: &root.ID, To: []string{"all"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{reply.ID, root.ID} {
		clk.Advance(time.Minute)
		if err := svc.SetPin(ctx, owner, "docs", id, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, svc = open()
	owner, err = svc.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	page, err := svc.ListPins(ctx, owner, "docs", nil, 50)
	if err != nil || page.NextBefore != nil || len(page.Items) != 2 || page.Items[0].MessageID != root.ID || page.Items[1].MessageID != reply.ID {
		t.Fatalf("reopened pins: %+v, %v", page, err)
	}
	log, err := svc.Events(ctx, owner, "docs", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if p := events.NewVerifier().Add(log.Events); p != nil {
		t.Fatalf("invalid record: %+v", p)
	}
	for _, item := range page.Items {
		e := log.Events[item.PinnedSeq-1]
		var actor string
		if err := st.db.QueryRowContext(ctx, `SELECT actor_member_id FROM message_pins
            WHERE board_id=? AND message_id=? AND pinned_seq=? AND pinned_at=?`,
			v.Board.ID, item.MessageID, e.Seq, e.At).Scan(&actor); err != nil {
			t.Fatal(err)
		}
		if e.Type != events.MessagePinned || e.Actor.MemberID == nil || actor != *e.Actor.MemberID || actor != v.Creator.ID || item.PinnedAt != e.At {
			t.Fatal("pin attribution changed after reopening")
		}
	}
}
