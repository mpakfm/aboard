package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func runPins(ctx context.Context, a *app, args []string) error {
	fs := a.flags("pins")
	board := fs.String("board", "", "the board")
	as := fs.String("as", "", "the agent to act as")
	limit := fs.Int("limit", 20, "maximum visible results")
	before := fs.Int("before", 0, "earlier than this pin event")
	usage := usageOf("pins")
	if _, err := a.parse(fs, args, usage, 0, 0); err != nil {
		return err
	}
	if *limit < 1 || *limit > 50 || *before < 0 {
		return usageError("Use a limit from 1 to 50 and a positive pin event number.", usage)
	}
	params := api.ListPinsParams{Limit: limit}
	if *before > 0 {
		params.Before = before
	}
	t, c, err := a.discoveryReader(ctx, *board, *as, false)
	if err != nil {
		return err
	}
	ctx, cancel := a.requestContext(ctx)
	defer cancel()
	r, err := c.api.ListPinsWithResponse(ctx, t.board, &params)
	if err != nil {
		return c.unreachable(err)
	}
	if r.JSON200 == nil {
		return apiError(r.StatusCode(), r.Body)
	}
	page := r.JSON200
	var text strings.Builder
	for _, pin := range page.Items {
		text.WriteString(resultLine(t.board, pin.Seq, pin.At, pin.Snippet))
	}
	if len(page.Items) == 0 {
		text.WriteString("No pinned messages.\n")
	}
	if page.NextBefore != nil {
		fmt.Fprintf(&text, "Earlier pins with --before %d\n", *page.NextBefore)
	}
	return a.emitChecked(page, text.String())
}

func runPin(ctx context.Context, a *app, args []string) error {
	return changePin(ctx, a, args, "pin")
}

func runUnpin(ctx context.Context, a *app, args []string) error {
	return changePin(ctx, a, args, "unpin")
}

func changePin(ctx context.Context, a *app, args []string, command string) error {
	fs := a.flags(command)
	board := fs.String("board", "", "the board")
	as := fs.String("as", "", "agents cannot change pins")
	pos, err := a.parse(fs, args, usageOf(command), 1, 1)
	if err != nil {
		return err
	}
	if a.agentSelected(*as) {
		return newError("human_command_in_session", "Only a human board owner may change pins.", "Ask the board owner to make this change.")
	}
	ref, err := parseMessageRef(pos[0])
	if err != nil {
		return err
	}
	if ref.Board != "" {
		if *board != "" && *board != ref.Board {
			return messageRefError(pos[0])
		}
		*board = ref.Board
	}
	t, c, err := a.personClient(ctx, *board, "Changing pins", "aboard "+command+" "+commandWord(pos[0]))
	if err != nil {
		return err
	}
	ctx, cancel := a.requestContext(ctx)
	defer cancel()
	if ref.ID == "" {
		after, one := ref.Seq-1, 1
		page, err := c.messages(ctx, t.board, api.ListMessagesParams{After: &after, Limit: &one})
		if err != nil {
			return err
		}
		if len(page.Messages) == 0 || page.Messages[0].Seq != ref.Seq {
			return messageRefError(pos[0])
		}
		ref.ID = page.Messages[0].Id
	}
	var (
		receipt *api.PinReceipt
		status  int
		body    []byte
	)
	if command == "pin" {
		r, e := c.api.PinMessageWithResponse(ctx, t.board, ref.ID, nil)
		err = e
		if e == nil {
			receipt, status, body = r.JSON200, r.StatusCode(), r.Body
		}
	} else {
		r, e := c.api.UnpinMessageWithResponse(ctx, t.board, ref.ID, nil)
		err = e
		if e == nil {
			receipt, status, body = r.JSON200, r.StatusCode(), r.Body
		}
	}
	if err != nil || status >= 500 && status != 501 || status == 200 && (receipt == nil || !receipt.Ok) {
		shown := "aboard pins" + boardArg(t.board) + " --server " + commandWord(t.server.URL)
		return newError("internal", "The server did not confirm the change.", "Check the current pins with "+shown+" before deciding whether to try again.")
	}
	if receipt == nil {
		return apiError(status, body)
	}
	action := "Pinned"
	if command == "unpin" {
		action = "Unpinned"
	}
	return a.emitChecked(receipt, fmt.Sprintf("%s %s on %s.\n", action, ref.ID, t.board))
}
