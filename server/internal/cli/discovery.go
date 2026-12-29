package cli

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leonidas1712/aboard/server/internal/api"
)

// Searching without a board uses a person's memberships on one issuer. Never
// expand an agent's authority, even when it happens to be the only saved seat.
func (a *app) discoveryReader(ctx context.Context, board, as string, global bool) (target, *client, error) {
	if a.agentSelected(as) {
		t, cred, err := a.agentTarget(ctx, board, as)
		if err != nil {
			return target{}, nil, err
		}
		c, err := a.client(ctx, t.server, cred.Token, requestTimeout)
		return t, c, err
	}
	var t target
	var err error
	if global {
		t.server, err = a.resolveServer(a.selectedServerFlag())
		t.board = board
	} else {
		t, err = a.humanBoard(ctx, board)
	}
	if err != nil {
		return target{}, nil, err
	}
	c, err := a.humanClient(ctx, t)
	return t, c, err
}

// Snippets are untrusted plain text. Keep a single result on one terminal line.
func resultLine(board string, seq int, at time.Time, snippet string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, snippet)
	return fmt.Sprintf("%s#%d  %s  %s\n", board, seq, at.Local().Format(time.RFC3339), strings.Join(strings.Fields(s), " "))
}

func runSearch(ctx context.Context, a *app, args []string) error {
	const command = "search"
	usage := usageOf(command)
	fs := a.flags(command)
	board := fs.String("board", "", "search this board only")
	as := fs.String("as", "", "the agent to act as")
	limit := fs.Int("limit", 20, "maximum visible results")
	cursor := fs.String("cursor", "", "continue the same search")
	pos, err := a.parse(fs, args, usage, 1, 1)
	if err != nil {
		return err
	}
	if err := a.textFromStdin(&pos[0]); err != nil {
		return err
	}
	query := strings.TrimSpace(pos[0])
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 256 || *limit < 1 || *limit > 50 {
		return usageError("Use 1 to 256 characters and a limit from 1 to 50.", usage)
	}
	t, c, err := a.discoveryReader(ctx, *board, *as, true)
	if err != nil {
		return err
	}
	body := api.MessageSearchRequest{Query: query, Limit: limit}
	if t.board != "" {
		body.Board = &t.board
	}
	if *cursor != "" {
		body.Cursor = cursor
	}
	ctx, cancel := a.requestContext(ctx)
	defer cancel()
	r, err := c.api.SearchMessagesWithResponse(ctx, body)
	if err != nil {
		return c.unreachable(err)
	}
	if r.JSON200 == nil {
		return apiError(r.StatusCode(), r.Body)
	}
	page := r.JSON200
	var text strings.Builder
	for _, hit := range page.Items {
		text.WriteString(resultLine(hit.Board, hit.Seq, hit.At, hit.Snippet))
	}
	if len(page.Items) == 0 {
		text.WriteString("No matching messages.\n")
	}
	if page.NextCursor != nil {
		fmt.Fprintf(&text, "More results with --cursor %s\n", commandWord(*page.NextCursor))
	}
	return a.emitChecked(page, text.String())
}
