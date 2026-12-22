package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func runAgentRename(ctx context.Context, a *app, args []string) error {
	fs := a.flags("agent")
	board := fs.String("board", "", "the board containing this agent")
	server := fs.String("server", "", "the server of this board")
	pos, err := a.parse(fs, args, agentUsage, 2, 2)
	if err != nil {
		return err
	}
	if *board == "" {
		return usageError("Name the board with --board.", agentUsage)
	}
	from, to := strings.TrimPrefix(pos[0], "@"), strings.TrimPrefix(pos[1], "@")
	a.agentServerFlag, a.boardServerFlag = *server, *server
	var t target
	var c *client
	if a.agentSelected("") {
		var seat agentCredential
		t, seat, err = a.agentTarget(ctx, *board, "")
		if err == nil {
			c, err = a.client(ctx, t.server, seat.Token, requestTimeout)
		}
	} else {
		t, err = a.humanBoard(ctx, *board)
		if err == nil {
			c, err = a.humanClient(ctx, t)
		}
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	list, err := c.api.ListMembersWithResponse(ctx, t.board, nil)
	if err != nil {
		return c.unreachable(err)
	}
	if list.JSON200 == nil {
		return apiError(list.StatusCode(), list.Body)
	}
	var id string
	for _, m := range list.JSON200.Members {
		if m.Name == from && m.Kind == api.MemberKindAgent {
			id = m.Id
			break
		}
	}
	if id == "" {
		return newError("agent_not_found", "No current agent has that name here.", "Run aboard board people --board "+commandWord(t.board)+".")
	}
	r, err := c.api.RenameAgentWithResponse(ctx, t.board, id, nil, api.AgentRename{ExpectedName: from, Name: to})
	if err != nil {
		return c.unreachable(err)
	}
	if r.JSON200 == nil {
		return apiError(r.StatusCode(), r.Body)
	}
	out := *r.JSON200
	if out.MemberId != id || out.Board != t.board || out.Name != to || out.Before != from {
		return newError("unexpected_response", "The rename receipt does not match the requested seat.", "Check aboard board people before retrying.")
	}
	// The write is committed. A missing or unwritable cache must not invite
	// another write. The next status or reconnect can refresh it from the server.
	a.refreshAgentNames(t, []api.Member{{Kind: api.MemberKindAgent, Id: id, Name: out.Name}})
	text := fmt.Sprintf("Renamed @%s to @%s on %s. Messages to @%s still reach this agent.\n", from, to, t.board, from)
	if !out.Changed {
		text = fmt.Sprintf("This agent is already @%s on %s.\n", to, t.board)
	}
	a.emit(out, text)
	return nil
}

// refreshAgentNames uses only an issuer's live board membership. In particular,
// a name match can never promote a legacy credential or replace a token.
func (a *app) refreshAgentNames(t target, members []api.Member) {
	p, err := a.paths()
	if err != nil {
		return
	}
	var current credentials
	_ = updateJSONFile(p.credentials(), &current, func() error {
		current.refreshNames(t, members)
		return nil
	})
}

func (c credentials) refreshNames(t target, members []api.Member) bool {
	names := make(map[string]string)
	for _, m := range members {
		if m.Kind == api.MemberKindAgent && m.Id != "" && m.Name != "" {
			names[m.Id] = m.Name
		}
	}
	changed := false
	for i, cred := range c.Agents {
		if cred.Server != t.server.URL || cred.Board != t.board {
			continue
		}
		if name := names[cred.MemberID]; name != "" && name != cred.Name {
			c.Agents[i].Name = name
			changed = true
		}
	}
	return changed
}
