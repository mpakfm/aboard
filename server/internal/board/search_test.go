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
