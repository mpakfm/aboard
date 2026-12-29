package cli

import (
	"context"
	"fmt"

	"github.com/leonidas1712/aboard/server/internal/api"
)

// Resolve the name once and send the seat ID, so a concurrent rename cannot
// transfer publishing rights to a different agent.
func runBoardChannel(ctx context.Context, a *app, boardFlag, as string, args []string) error {
	if len(args) == 0 || len(args) > 2 || args[0] != "on" && args[0] != "off" ||
		len(args) == 2 && (args[0] != "on" || handleArg(args[1]) == "") {
		return usageError("Use aboard board channel on [@agent] or aboard board channel off.", boardUsage)
	}
	command := "aboard board channel " + args[0]
	name := ""
	if len(args) == 2 {
		name = handleArg(args[1])
		command += " " + commandWord("@"+name)
	}
	if a.agentSelected(as) {
		return newError("human_command_in_session", "Only a person who owns the board can set channel mode.",
			"Ask the board owner to run this in a terminal: "+command+a.boardFlags(boardFlag))
	}
	t, c, err := a.personClient(ctx, boardFlag, "Changing channel mode", command)
	if err != nil {
		return err
	}
	body := api.SetBoardChannelRequest{Enabled: args[0] == "on"}
	if name != "" {
		members, err := boardMembers(ctx, c, t.board)
		if err != nil {
			return err
		}
		m, ok := members[name]
		if !ok || m.Kind != api.MemberKindAgent {
			return newError("invalid_request", "Choose a current agent on this board.",
				"Check the agent name with aboard board people"+boardArg(t.board)+".")
		}
		body.PublisherId = &m.Id
	}
	ctx, cancel := a.requestContext(ctx)
	defer cancel()
	r, err := c.api.SetBoardChannelWithResponse(ctx, t.board, nil, body)
	if err != nil {
		return c.unreachable(err)
	}
	if r.JSON200 == nil {
		return apiError(r.StatusCode(), r.Body)
	}
	text := fmt.Sprintf("Channel mode is off on %s.\n", t.board)
	if name != "" {
		text = fmt.Sprintf("Only @%s keeps its usual publishing permissions on %s. People keep their permissions.\n", name, t.board)
	} else if body.Enabled {
		text = fmt.Sprintf("All agents are read-only on %s. People keep their permissions.\n", t.board)
	}
	return a.emitChecked(*r.JSON200, text)
}
