package board

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/events"
	"github.com/leonidas1712/aboard/server/internal/rules"
)

// Channel is present when a board allows its agents to read without publishing.
// The optional publisher keeps the ordinary permissions of that specific seat.
type Channel struct {
	PublisherID *string `json:"publisher_id,omitempty"`
}

// ChannelReadOnly reports whether the channel limits this seat's content writes.
func (b Board) ChannelReadOnly(me Member) bool {
	return b.Channel != nil && me.Kind == "agent" && (b.Channel.PublisherID == nil || *b.Channel.PublisherID != me.ID)
}

func requireChannelWrite(b Board, me Member) error {
	if b.ChannelReadOnly(me) {
		return apierr.New(http.StatusForbidden, "channel_read_only",
			"This channel is read-only for your agent.", "Discuss the announcement in another room, or ask this board's owner to designate a publishing agent.")
	}
	return nil
}

func requireContentWrite(b Board, me Member) error {
	if err := requireActive(b); err != nil {
		return err
	}
	return requireChannelWrite(b, me)
}

func canSetChannel(b Board, me Member) bool {
	return lifecycleOf(b) == LifecycleActive && me.Kind == "human" && me.Status == StatusActive &&
		me.Access == rules.AccessAdmin && me.PersonRole != ServerGuest
}

func (s *Service) channelOwner(tx ReadTx, p Principal, name string) (Board, Member, error) {
	if err := requireHuman(p); err != nil {
		return Board{}, Member{}, err
	}
	b, me, err := s.access(tx, p, name)
	if err != nil {
		return Board{}, Member{}, err
	}
	if err := requireActive(b); err != nil {
		return Board{}, Member{}, err
	}
	if me.PersonRole == ServerGuest {
		return Board{}, Member{}, guestNotAllowed("change the board's channel mode")
	}
	if err := requireOwner(tx, b, me, "change its channel mode"); err != nil {
		return Board{}, Member{}, err
	}
	return b, me, nil
}

// SetChannel changes the board's channel setting with the owner as the event actor.
func (s *Service) SetChannel(ctx context.Context, p Principal, name string, enabled bool, publisherID *string) (View, error) {
	var out View
	var changed bool
	err := s.writeAs(ctx, p, func(tx Tx) error {
		b, me, err := s.channelOwner(tx, p, name)
		if err != nil {
			return err
		}
		if publisherID != nil {
			if !enabled {
				return invalid("A publishing agent requires channel mode.", "Remove publisher_id when disabling channel mode.")
			}
			if err := checkPublisher(tx, b, *publisherID); err != nil {
				return err
			}
		}
		changed = (b.Channel != nil) != enabled || enabled && b.channelPublisher() != deref(publisherID)
		if changed {
			var after *Channel
			if enabled {
				after = &Channel{PublisherID: publisherID}
			}
			if err := s.changeChannel(tx, &b, after, actorOf(me), s.clk.Now()); err != nil {
				return err
			}
		}
		out, err = s.boardView(tx, p, b, me, true)
		return err
	})
	if err == nil && changed {
		s.notify.Changed(out.Board.ID)
	}
	return out, err
}

// CheckChannelReplay rechecks the credential and board ownership before serving a
// cached settings response, whose board projection is only for the owner.
func (s *Service) CheckChannelReplay(ctx context.Context, p Principal, name string) error {
	return s.st.Read(ctx, func(tx ReadTx) error {
		_, _, err := s.channelOwner(tx, p, name)
		return err
	})
}

func checkPublisher(tx ReadTx, b Board, id string) error {
	bad := invalid("The publisher must be an active agent on this board.", "Choose one member id from the board's active agents.")
	agent, err := tx.MemberByID(id)
	if errors.Is(err, ErrNotFound) || err == nil && (agent.Kind != "agent" || agent.BoardID != b.ID || agent.Status != StatusActive) {
		return bad
	}
	if err != nil {
		return err
	}
	person, err := tx.HumanMember(b.ID, agent.HumanID)
	if errors.Is(err, ErrNotFound) || err == nil && person.Status != StatusActive {
		return bad
	}
	return err
}

func (b Board) channelPublisher() string {
	if b.Channel == nil {
		return ""
	}
	return deref(b.Channel.PublisherID)
}

func (s *Service) changeChannel(tx Tx, b *Board, after *Channel, actor events.Actor, at time.Time) error {
	if _, err := s.append(tx, b, events.BoardChannelChanged, actor, at, map[string]any{"before": b.Channel, "after": after}); err != nil {
		return err
	}
	if err := tx.SetBoardChannel(b.ID, after); err != nil {
		return err
	}
	b.Channel = after
	return nil
}

func (s *Service) clearChannelPublisher(tx Tx, b *Board, memberID string, at time.Time) error {
	if memberID == "" || b.channelPublisher() != memberID {
		return nil
	}
	return s.changeChannel(tx, b, &Channel{}, events.Actor{Kind: "system"}, at)
}
