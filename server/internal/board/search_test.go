package board_test

import (
	"context"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
)

func TestMessageSearchRechecksCredentials(t *testing.T) {
	for _, agent := range []bool{false, true} {
		revokedWhileReading(t, 1, func(svc *board.Service, person, seat board.Principal, _ string) error {
			if agent {
				person = seat
			}
			_, err := svc.SearchMessages(t.Context(), person, board.MessageSearch{Query: "thread", Limit: 1})
			return err
		})
	}
}

func TestMessageSearchCancellationIsNotAnEmptyPage(t *testing.T) {
	w := newTeamWorld(t)
	w.toSam(t.Context(), t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var page board.SearchPage
	err := w.gatedRead(t, func() error {
		var err error
		page, err = w.svc.SearchMessages(ctx, w.sam, board.MessageSearch{Query: "sam", Limit: 1})
		return err
	}, cancel)
	wantCode(t, "cancelled search", err, "search_timeout")
	if len(page.Items) != 0 || page.NextCursor != nil {
		t.Fatal("cancelled search returned a partial page")
	}
}

type holdSearchReads struct {
	board.Store
	started chan struct{}
	release chan struct{}
}

func (s *holdSearchReads) Read(ctx context.Context, fn func(board.ReadTx) error) error {
	s.started <- struct{}{}
	select {
	case <-s.release:
		return s.Store.Read(ctx, fn)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestMessageSearchLeavesReadersForDelivery(t *testing.T) {
	w := newTeamWorld(t)
	hold := &holdSearchReads{Store: w.gate.Store, started: make(chan struct{}, 4), release: make(chan struct{})}
	w.gate.Store = hold
	search := func(ctx context.Context) error {
		_, err := w.svc.SearchMessages(ctx, w.sam, board.MessageSearch{Query: "report", Limit: 1})
		return err
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- search(t.Context()) }()
		<-hold.started
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := search(ctx)
	queued := len(hold.started)
	close(hold.release)
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	wantCode(t, "cancel while queued", err, "search_timeout")
	if queued != 0 {
		t.Fatal("a third concurrent search reached the store")
	}
	if err := search(t.Context()); err != nil {
		t.Fatalf("slot did not return after cancellation: %v", err)
	}
}
