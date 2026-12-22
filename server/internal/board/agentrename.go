package board

import (
	"context"
	"errors"
	"net/http"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/events"
)

// AgentRename is a receipt for a single membership, including a no-op.
type AgentRename struct {
	Board, MemberID, Before, Name string
	Changed                       bool
}

func (s *Service) renameTarget(tx ReadTx, p Principal, room, id string) (active Board, actor, target Member, err error) {
	if p.Delegation != nil || p.Pairing != nil || (p.Human == nil && p.Agent == nil) {
		return Board{}, Member{}, Member{}, apierr.New(http.StatusForbidden, "forbidden", "This credential cannot rename an agent.", "Use the agent or its owner.")
	}
	b, me, err := s.access(tx, p, room)
	if err != nil {
		return Board{}, Member{}, Member{}, err
	}
	if err := requireActive(b); err != nil {
		return Board{}, Member{}, Member{}, err
	}
	m, err := tx.MemberByID(id)
	if errors.Is(err, ErrNotFound) || (err == nil && (m.BoardID != b.ID || m.Kind != "agent" || m.Status != StatusActive)) {
		return Board{}, Member{}, Member{}, agentNotFound(id, b.Name)
	}
	if err != nil {
		return Board{}, Member{}, Member{}, err
	}
	if me.HumanID != m.HumanID || (p.Agent != nil && me.ID != m.ID) {
		return Board{}, Member{}, Member{}, apierr.New(http.StatusForbidden, "agent_owner_required", "Only the agent or its owner can change this name.", "Ask the owner to rename this agent.")
	}
	return b, me, m, nil
}

// CheckAgentRenameReplay checks live membership before returning a cached receipt.
func (s *Service) CheckAgentRenameReplay(ctx context.Context, p Principal, room, id string) error {
	return s.st.Read(ctx, func(tx ReadTx) error {
		_, _, _, err := s.renameTarget(tx, p, room, id)
		return err
	})
}

// RenameAgent checks the expected name and commits the projection and event together.
func (s *Service) RenameAgent(ctx context.Context, p Principal, room, id, from, name string) (AgentRename, error) {
	var out AgentRename
	var boardID, personID string
	err := s.writeAs(ctx, p, func(tx Tx) error {
		b, me, m, err := s.renameTarget(tx, p, room, id)
		if err != nil {
			return err
		}
		if !validName(name) || !validName(from) {
			return invalid("Names use lowercase letters, digits and single dashes, at most 40 characters.", "Pick a name such as reviewer-blue.")
		}
		if m.Name != from {
			return apierr.New(http.StatusConflict, "agent_name_changed", "This agent's name changed.", "Refresh the member list before trying again.")
		}
		out = AgentRename{Board: b.Name, MemberID: m.ID, Before: m.Name, Name: name, Changed: m.Name != name}
		if !out.Changed {
			return nil
		}
		if err := tx.RenameAgent(m, name); err != nil {
			return err
		}
		boardID, personID = b.ID, m.HumanID
		_, err = s.append(tx, &b, events.AgentRenamed, actorOf(me), s.clk.Now(), map[string]any{
			"member_id": m.ID, "person_id": m.HumanID, "before": m.Name, "after": name,
		})
		return err
	})
	if err != nil {
		return AgentRename{}, err
	}
	if out.Changed {
		s.notify.Changed(boardID)
		s.notify.Changed(boardsOfKey(personID))
	}
	return out, nil
}
