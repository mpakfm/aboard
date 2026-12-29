package api

import "context"

func (h *handlers) SetBoardChannel(ctx context.Context, req SetBoardChannelRequestObject) (SetBoardChannelResponseObject, error) {
	p := principal(ctx)
	v, err := h.svc.SetChannel(ctx, p, req.Board, req.Body.Enabled, req.Body.PublisherId)
	if err != nil {
		return nil, err
	}
	return convert[SetBoardChannel200JSONResponse](boardOf(v, p))
}
