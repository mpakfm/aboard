package api

import (
	"context"
	"time"

	"github.com/leonidas1712/aboard/server/internal/board"
)

// unreadEvent is the data of one `unread` event, the UnreadEvent schema.
type unreadEvent struct {
	ReplyRevision int64  `json:"reply_revision,omitempty"`
	Board         string `json:"board"`
	BoardID       string `json:"board_id"`
	ReadUpTo      int64  `json:"read_up_to"`
	Unread        int64  `json:"unread"`
}

func (h *handlers) AckBoard(ctx context.Context, req AckBoardRequestObject) (AckBoardResponseObject, error) {
	pos, err := h.svc.AckBoard(ctx, principal(ctx), req.Board, int64(req.Body.UpTo))
	if err != nil {
		return nil, err
	}
	return convert[AckBoard200JSONResponse](map[string]any{
		"board": pos.Board, "read_up_to": pos.Position.ReadUpTo, "unread": pos.Position.Unread,
	})
}

func (h *handlers) MarkMessageRead(ctx context.Context, req MarkMessageReadRequestObject) (MarkMessageReadResponseObject, error) {
	pos, err := h.svc.MarkMessageRead(ctx, principal(ctx), req.Message)
	if err != nil {
		return nil, err
	}
	return MarkMessageRead200JSONResponse{Board: pos.Board, ReadUpTo: int(pos.Position.ReadUpTo), Unread: int(pos.Position.Unread)}, nil
}

type wireReceipt struct {
	MidturnHint *string        `json:"midturn_hint,omitempty"`
	Queued      *QueuedReceipt `json:"queued,omitempty"`
	Member      wireMemberRef  `json:"member"`
	State       string         `json:"state"`
	Presence    *string        `json:"presence"`
	ReplySeq    *int64         `json:"reply_seq,omitempty"`
}

func (h *handlers) GetReceipts(ctx context.Context, req GetReceiptsRequestObject) (GetReceiptsResponseObject, error) {
	r, err := h.svc.Receipts(ctx, principal(ctx), req.Board, int64(req.Seq))
	if err != nil {
		return nil, err
	}
	recipients := make([]wireReceipt, 0, len(r.Recipients))
	for _, rc := range r.Recipients {
		w := wireReceipt{Member: refOf(rc.Member), State: rc.State, MidturnHint: rc.MidturnHint, ReplySeq: rc.ReplySeq}
		if at, err := time.Parse(time.RFC3339Nano, rc.QueuedUntil); err == nil {
			w.Queued = &QueuedReceipt{Boundary: QueuedReceiptBoundary("turn_end"), ExpiresAt: at}
		}
		if rc.Presence != nil {
			w.Presence = &rc.Presence.State
		}
		recipients = append(recipients, w)
	}
	return convert[GetReceipts200JSONResponse](struct {
		Board      string        `json:"board"`
		Seq        int64         `json:"seq"`
		MessageID  string        `json:"message_id"`
		To         []string      `json:"to"`
		ToEveryone bool          `json:"to_everyone"`
		Available  bool          `json:"available"`
		Recipients []wireReceipt `json:"recipients"`
	}{r.Board.Name, r.Message.Seq, r.Message.ID, r.Message.To, r.ToEveryone, r.Available, recipients})
}

// withPosition adds the caller's read position to a board's wire form, when the read
// reported one.
func withPosition(w wireBoard, v board.View) wireBoard {
	if v.Position != nil {
		w.ReadUpTo, w.Unread = &v.Position.ReadUpTo, &v.Position.Unread
	}
	w.NeedsReply = v.NeedsReply
	return w
}
