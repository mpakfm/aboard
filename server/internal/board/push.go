package board

import (
	"context"
	"slices"
)

// PushEligible rechecks the exact session and board membership just before delivery.
// No cookie or access key is held by the notification service.
func (s *Service) PushEligible(ctx context.Context, sid, uid string, m Message) bool {
	ok := false
	err := s.st.Read(ctx, func(tx ReadTx) error {
		l, e := tx.BrowserLoginByID(sid)
		now := stamp(s.clk.Now())
		if e != nil || l.HumanID != uid || l.ExpiresAt <= now {
			return nil
		}
		h, e := tx.HumanByID(uid)
		if e != nil || h.RemovedAt != nil {
			return nil
		}
		if stillValid(tx, Principal{Human: &h, KeyID: l.KeyID, Browser: true, browserDigest: l.TokenDigest}, now) != nil {
			return nil
		}
		who, e := tx.HumanMember(m.BoardID, uid)
		if e != nil || who.Status != StatusActive || who.ID == m.SenderID {
			return nil
		}
		if !slices.Contains(m.Recipients, who.ID) && !slices.ContainsFunc(m.Mentions, func(x Mention) bool { return x.Kind == "human" && x.MemberID == who.ID }) {
			return nil
		}
		if m.Private != nil {
			current, err := tx.MessageByID(m.ID)
			if err != nil {
				return err
			}
			if current.BoardID != m.BoardID || current.Private == nil {
				return nil
			}
			m = current
			if m.Ask != nil {
				if err := projectAsk(tx, who, &m, s.clk.Now()); err != nil {
					return err
				}
				if m.Ask.State != "open" {
					return nil
				}
			}
		}
		b, e := tx.BoardByID(m.BoardID)
		if e == nil {
			ok = m.canRead(b, who)
		}
		return nil
	})
	return err == nil && ok
}
