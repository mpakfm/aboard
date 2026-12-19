package board

import (
	"context"
	"github.com/leonidas1712/aboard/server/internal/rules"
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
		b, e := tx.BoardByID(m.BoardID)
		if e == nil {
			ok = rules.CanRead(b.Policy, m.To, m.SenderID, who.Rules(), m.Recipients)
		}
		return nil
	})
	return err == nil && ok
}
