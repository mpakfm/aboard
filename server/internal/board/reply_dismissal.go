package board

import (
	"context"
	"slices"
)

func (m Message) hasReplyReminder(me Member) bool {
	return me.Kind == "human" && m.ExpectsReply && m.Ask == nil && m.Answer == nil && m.Private == nil &&
		!m.Deleted && m.SenderID != me.ID && slices.Contains(m.Recipients, me.ID)
}

// DismissReply records a personal preference. Only this person's streams
// need a refresh. There is no board event, receipt or read acknowledgement.
func (s *Service) DismissReply(ctx context.Context, p Principal, id string) error {
	if err := requireHuman(p); err != nil {
		return err
	}
	var changed string
	err := s.writeBookkeepingAs(ctx, p, func(tx Tx) error {
		m, b, me, err := s.visibleMessage(tx, p, id)
		if err != nil {
			return err
		}
		if !m.hasReplyReminder(me) {
			return messageNotFound()
		}
		added, err := tx.DismissReply(me.ID, id)
		if added {
			changed = positionKey(b.ID, me.HumanID)
		}
		return err
	})
	if err == nil && changed != "" {
		s.notify.Changed(changed)
	}
	return err
}
