package api

import (
	"context"
	"time"
)

func (h *handlers) ListPins(ctx context.Context, req ListPinsRequestObject) (ListPinsResponseObject, error) {
	limit := 20
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	page, err := h.svc.ListPins(ctx, principal(ctx), req.Board, req.Params.Before, limit)
	if err != nil {
		return nil, err
	}
	out := ListPins200JSONResponse{Items: make([]PinnedMessage, 0, len(page.Items)), NextBefore: page.NextBefore}
	for _, m := range page.Items {
		at, err := time.Parse(time.RFC3339Nano, m.At)
		if err != nil {
			return nil, err
		}
		pinnedAt, err := time.Parse(time.RFC3339Nano, m.PinnedAt)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, PinnedMessage{
			MessageId: m.MessageID, Seq: int(m.Seq), At: at, Snippet: m.Snippet,
			PinnedAt: pinnedAt, PinnedSeq: int(m.PinnedSeq),
		})
	}
	return out, nil
}

func (h *handlers) PinMessage(ctx context.Context, req PinMessageRequestObject) (PinMessageResponseObject, error) {
	if err := h.svc.SetPin(ctx, principal(ctx), req.Board, req.Message, true); err != nil {
		return nil, err
	}
	return PinMessage200JSONResponse{Ok: true}, nil
}

func (h *handlers) UnpinMessage(ctx context.Context, req UnpinMessageRequestObject) (UnpinMessageResponseObject, error) {
	if err := h.svc.SetPin(ctx, principal(ctx), req.Board, req.Message, false); err != nil {
		return nil, err
	}
	return UnpinMessage200JSONResponse{Ok: true}, nil
}
