package board

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/events"
)

// PinRef identifies the original message and the event that pinned it.
type PinRef struct {
	Seq, PinnedSeq int64
	PinnedAt       string
}

// PinnedMessage previews the current text the reader can see.
type PinnedMessage struct {
	PinRef
	MessageID, At, Snippet string
}

// PinPage continues before the last visible pin only if another one is visible.
type PinPage struct {
	Items      []PinnedMessage
	NextBefore *int
}

func (m Message) pinnable() bool {
	return !m.Deleted && m.Private == nil && m.Ask == nil && m.Answer == nil &&
		(m.ReplyTo == nil || m.ThreadRootSeq != nil)
}

// ListPins reads references and original messages in one snapshot. Never use a
// hidden pin to decide the continuation or move a reader's position.
func (s *Service) ListPins(ctx context.Context, p Principal, name string, before *int, limit int) (PinPage, error) {
	var page PinPage
	if limit < 1 || limit > 50 || before != nil && *before < 1 {
		return page, invalid("The pin page size or position is invalid.", "Use a limit from 1 to 50 and a positive pin event number for before.")
	}
	var cursor int64
	if before != nil {
		cursor = int64(*before)
	}
	err := s.st.Read(ctx, func(tx ReadTx) error {
		b, me, err := s.access(tx, p, name)
		if err != nil {
			return err
		}
		for {
			refs, err := tx.PinRefs(b.ID, me, readsAll(b, me), cursor, limit+1)
			if err != nil {
				return err
			}
			seqs := make([]int64, len(refs))
			for i, ref := range refs {
				seqs[i] = ref.Seq
			}
			msgs, err := tx.MessagesBySeq(b.ID, seqs)
			if err != nil {
				return err
			}
			for _, ref := range refs {
				m, ok := msgs[ref.Seq]
				if !ok || !m.pinnable() || !m.canReadPayload(b, me) {
					continue
				}
				if len(page.Items) == limit {
					page.NextBefore = ptr(int(page.Items[limit-1].PinnedSeq))
					return nil
				}
				page.Items = append(page.Items, PinnedMessage{PinRef: ref, MessageID: m.ID, At: m.At, Snippet: searchSnippet(m.Body, 0, 0)})
			}
			if len(refs) <= limit {
				return nil
			}
			cursor = refs[len(refs)-1].PinnedSeq
		}
	})
	return page, err
}

// Check the target before the role so even a failed write cannot distinguish
// another board's message or an unreadable thread from a missing message.
func (s *Service) pinTarget(tx ReadTx, p Principal, name, id string) (Board, Member, error) {
	b, me, err := s.access(tx, p, name)
	if err != nil {
		return Board{}, Member{}, err
	}
	m, err := tx.MessageByID(id)
	if errors.Is(err, ErrNotFound) || err == nil && (m.BoardID != b.ID || !m.canRead(b, me)) {
		return Board{}, Member{}, messageNotFound()
	}
	if err != nil {
		return Board{}, Member{}, err
	}
	if err := requireHuman(p); err != nil {
		return Board{}, Member{}, err
	}
	if err := requireActive(b); err != nil {
		return Board{}, Member{}, err
	}
	if me.PersonRole == ServerGuest {
		return Board{}, Member{}, guestNotAllowed("change pins")
	}
	if err := requireOwner(tx, b, me, "change its pins"); err != nil {
		return Board{}, Member{}, err
	}
	if !m.pinnable() {
		return Board{}, Member{}, apierr.New(http.StatusConflict, "message_not_pinnable", "This message can't be pinned.", "Choose an ordinary message or reply outside a private thread.")
	}
	return b, me, nil
}

// CheckPinReplay reauthorizes the saved receipt without repeating a change.
func (s *Service) CheckPinReplay(ctx context.Context, p Principal, name, id string) error {
	return s.st.Read(ctx, func(tx ReadTx) error {
		_, _, err := s.pinTarget(tx, p, name, id)
		return err
	})
}

// SetPin changes a message's pin only when the requested state differs.
func (s *Service) SetPin(ctx context.Context, p Principal, name, id string, pin bool) error {
	var changed string
	err := s.writeAs(ctx, p, func(tx Tx) error {
		b, me, err := s.pinTarget(tx, p, name, id)
		if err != nil {
			return err
		}
		pinned, err := tx.IsPinned(b.ID, id)
		if err != nil || pinned == pin {
			return err
		}
		kind := events.MessageUnpinned
		if pin {
			kind = events.MessagePinned
		}
		e, err := s.append(tx, &b, kind, actorOf(me), s.clk.Now(), map[string]any{"message_id": id})
		if err != nil {
			return err
		}
		changed = b.ID
		return ProjectPin(tx, e)
	})
	if err == nil && changed != "" {
		s.notify.Changed(changed)
	}
	return err
}

// ProjectPin applies an original event in the append transaction. Replaying a
// board's unfiltered log in sequence restores its pins from an empty projection.
func ProjectPin(tx Tx, e events.Event) error {
	if e.Type != events.MessagePinned && e.Type != events.MessageUnpinned && e.Type != events.MessageDeleted {
		return nil
	}
	id, err := messageTarget(e)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("pin event %d has no message", e.Seq)
	}
	if e.Type != events.MessagePinned {
		return tx.DeletePin(e.BoardID, id)
	}
	if e.Actor.MemberID == nil || e.Actor.Kind != "human" {
		return fmt.Errorf("pin event %d has no human owner", e.Seq)
	}
	return tx.InsertPin(e.BoardID, id, *e.Actor.MemberID, e.Seq, e.At)
}
