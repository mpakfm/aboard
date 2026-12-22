package api

import "context"

// RenameAgent changes one active seat on the requested board.
func (h *handlers) RenameAgent(ctx context.Context, req RenameAgentRequestObject) (RenameAgentResponseObject, error) {
	r, err := h.svc.RenameAgent(ctx, principal(ctx), req.Board, req.Member, req.Body.ExpectedName, req.Body.Name)
	if err != nil {
		return nil, err
	}
	return RenameAgent200JSONResponse{Board: r.Board, MemberId: r.MemberID, Before: r.Before, Name: r.Name, Changed: r.Changed}, nil
}
