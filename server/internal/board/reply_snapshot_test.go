package board_test

import (
	"context"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
)

// A second tab commits a dismissal while the first is reading reminders.
// Let the real store execute both transactions in a deterministic order.
type reminderReads struct {
	board.Store
	dismiss func() error
}

type reminderReadTx struct {
	board.ReadTx
	reads *reminderReads
}

func (s *reminderReads) Read(ctx context.Context, fn func(board.ReadTx) error) error {
	return s.Store.Read(ctx, func(tx board.ReadTx) error { return fn(reminderReadTx{tx, s}) })
}

func (tx reminderReadTx) CountNeedsReply(me board.Member) (int64, error) {
	n, err := tx.ReadTx.CountNeedsReply(me)
	if err == nil && tx.reads.dismiss != nil {
		dismiss := tx.reads.dismiss
		tx.reads.dismiss = nil
		err = dismiss()
	}
	return n, err
}

func TestReplyRevisionAndCountShareOneSnapshot(t *testing.T) {
	w := newKeyWorld(t)
	ctx := t.Context()
	person, writer := w.auth(t, w.owner), w.auth(t, w.agent)
	reads := &reminderReads{Store: w.gate.Store}
	w.gate.Store = reads
	detail := func() board.View {
		t.Helper()
		v, err := w.svc.GetBoard(ctx, person, w.board)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	list := func() board.View {
		t.Helper()
		got, err := w.svc.ListBoards(ctx, person, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Boards) != 1 {
			t.Fatalf("boards: %d", len(got.Boards))
		}
		return got.Boards[0]
	}
	check := func(v board.View, revision, count int64) {
		t.Helper()
		if v.ReplyRevision == nil || *v.ReplyRevision != revision || v.NeedsReply == nil || *v.NeedsReply != count {
			t.Fatalf("want revision %d with %d reminders", revision, count)
		}
	}
	for i, load := range []func() board.View{detail, list} {
		m, err := w.svc.PostMessage(ctx, writer, w.board, board.NewMessage{Body: "Review?", To: []string{"@alex"}, ExpectsReply: true})
		if err != nil {
			t.Fatal(err)
		}
		reads.dismiss = func() error { return w.svc.DismissReply(ctx, person, m.ID) }
		check(load(), int64(i), 1)
		if reads.dismiss != nil {
			t.Fatal("the dismissal did not run during the read")
		}
		check(load(), int64(i+1), 0)
	}
}
