package api

import (
	"context"
	"time"

	"github.com/leonidas1712/aboard/server/internal/board"
)

func (h *handlers) SearchMessages(ctx context.Context, req SearchMessagesRequestObject) (SearchMessagesResponseObject, error) {
	in := board.MessageSearch{Query: req.Body.Query, Limit: 20}
	if req.Body.Board != nil {
		in.Board = *req.Body.Board
	}
	if req.Body.Cursor != nil {
		in.Cursor = *req.Body.Cursor
	}
	if req.Body.Limit != nil {
		in.Limit = *req.Body.Limit
	}
	page, err := h.svc.SearchMessages(ctx, principal(ctx), in)
	if err != nil {
		return nil, err
	}
	out := SearchMessages200JSONResponse{Items: make([]MessageSearchHit, 0, len(page.Items)), NextCursor: page.NextCursor}
	for _, hit := range page.Items {
		at, err := time.Parse(time.RFC3339Nano, hit.At)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, MessageSearchHit{
			BoardId: hit.BoardID, Board: hit.Board, BoardTitle: hit.BoardTitle, MessageId: hit.MessageID,
			Seq: int(hit.Seq), At: at, Snippet: hit.Snippet,
		})
	}
	return out, nil
}
