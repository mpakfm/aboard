package board

import (
	"context"
	"slices"
)

// PushTarget is the routing snapshot kept while a post waits for dispatch.
// Only the board service resolves it to text, for a specific browser login.
type PushTarget struct {
	id, boardID, senderID string
	recipients            []string
}

// PushTarget keeps recipient and human mention ids without the message text.
func (m Message) PushTarget() PushTarget {
	ids := slices.Clone(m.Recipients)
	for _, mention := range m.Mentions {
		if mention.Kind == "human" {
			ids = append(ids, mention.MemberID)
		}
	}
	return PushTarget{m.ID, m.BoardID, m.SenderID, ids}
}

func (t PushTarget) addresses(id string) bool {
	return id != t.senderID && slices.Contains(t.recipients, id)
}

// PushMessage is the current message projected for one eligible person.
// The transport owns formatting and the device's choice of preview.
type PushMessage struct {
	Board, ID, Sender, Body string
	Seq                     int64
}

// PreparePush rechecks the session and recipient in the same snapshot used
// to read the text. No cookie, access key or body is held in the queue.
func (s *Service) PreparePush(ctx context.Context, sid, uid string, target PushTarget) (PushMessage, bool) {
	var out PushMessage
	err := s.st.Read(ctx, func(tx ReadTx) error {
		l, e := tx.BrowserLoginByID(sid)
		now := stamp(s.clk.Now())
		if e != nil || l.HumanID != uid || l.ExpiresAt <= now {
			return e
		}
		h, e := tx.HumanByID(uid)
		if e != nil || h.RemovedAt != nil {
			return e
		}
		if err := stillValid(tx, Principal{Human: &h, KeyID: l.KeyID, Browser: true, browserDigest: l.TokenDigest}, now); err != nil {
			return err
		}
		who, e := tx.HumanMember(target.boardID, uid)
		if e != nil || who.Status != StatusActive || !target.addresses(who.ID) {
			return e
		}
		// Deletion or withdrawal may have happened while the push was queued.
		current, err := tx.MessageByID(target.id)
		if err != nil {
			return err
		}
		if current.BoardID != target.boardID || current.Deleted || !current.PushTarget().addresses(who.ID) {
			return nil
		}
		if current.Private != nil && current.Ask != nil {
			if err := projectAsk(tx, who, &current, s.clk.Now()); err != nil {
				return err
			}
			if current.Ask.State != "open" {
				return nil
			}
		}
		b, e := tx.BoardByID(target.boardID)
		if e == nil && current.canReadPayload(b, who) {
			out = PushMessage{Board: b.Name, ID: current.ID, Seq: current.Seq, Sender: current.SenderName, Body: current.Body}
		}
		return e
	})
	if err != nil {
		return PushMessage{}, false
	}
	return out, out.ID != ""
}
