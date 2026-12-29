package api

import "context"

func (h *handlers) SearchMessages(context.Context, SearchMessagesRequestObject) (SearchMessagesResponseObject, error) {
	return nil, notProvided("message search")
}
