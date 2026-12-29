package board

import (
	"context"
	"net/http"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/events"
)

func (m Message) ordinaryAuthor(me Member) bool {
	return m.SenderKind == "human" && m.SenderID == me.ID && m.Ask == nil && m.Answer == nil && m.Private == nil
}

// CanDelete reports eligibility on an active board. Recheck inside the write.
func (m Message) CanDelete(me Member) bool {
	return m.ordinaryAuthor(me) && !m.Deleted && !m.HasDirectReply
}

func deletedMessage() error {
	return apierr.New(http.StatusConflict, "message_deleted", "This message was deleted.", "Choose another message.")
}

// DeleteMessage and postMessageTx serialize on the same board write transaction.
func (s *Service) DeleteMessage(ctx context.Context, p Principal, id string) (Reading, error) {
	var r Reading
	changed := false
	err := s.writeAs(ctx, p, func(tx Tx) error {
		m, b, me, err := s.visibleMessage(tx, p, id)
		if err != nil {
			return err
		}
		if err := requireContentWrite(b, me); err != nil {
			return err
		}
		if !m.ordinaryAuthor(me) {
			return apierr.New(http.StatusForbidden, "message_not_deletable", "Only the author can delete an ordinary human message.", "Choose one of your own messages.")
		}
		if m.HasDirectReply {
			return apierr.New(http.StatusConflict, "message_has_replies", "Someone has already replied to this message.", "Post a correction instead.")
		}
		if !m.Deleted {
			e, err := s.append(tx, &b, events.MessageDeleted, actorOf(me), s.clk.Now(), map[string]any{"message_id": id})
			if err != nil {
				return err
			}
			if err := ProjectPin(tx, e); err != nil {
				return err
			}
			if err := tx.DeleteMessageText(id, "Сообщение удалено"); err != nil {
				return err
			}
			m, err = tx.MessageByID(id)
			if err != nil {
				return err
			}
			changed = true
		}
		r = Reading{Board: b, Reader: me, Messages: []Message{m}}
		return s.annotate(tx, b, me, r.Messages)
	})
	if err == nil && changed {
		s.notify.Changed(r.Board.ID)
	}
	return r, err
}
