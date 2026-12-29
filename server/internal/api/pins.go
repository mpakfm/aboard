package api

import "context"

func (h *handlers) ListPins(context.Context, ListPinsRequestObject) (ListPinsResponseObject, error) {
	return nil, notProvided("pinned messages")
}

func (h *handlers) PinMessage(context.Context, PinMessageRequestObject) (PinMessageResponseObject, error) {
	return nil, notProvided("pinned messages")
}

func (h *handlers) UnpinMessage(context.Context, UnpinMessageRequestObject) (UnpinMessageResponseObject, error) {
	return nil, notProvided("pinned messages")
}
