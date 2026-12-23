package board

import (
	"context"
	"fmt"
)

// StartPasskeySession is called only after WebAuthn verification. Use the
// existing key lifecycle, including admin removal and key/session revocation.
func (s *Service) StartPasskeySession(ctx context.Context, humanID, keyID, current string) (out StartedSession, err error) {
	if err = (SessionStart{CurrentPersonID: current}).allowSwitch(humanID); err != nil {
		return
	}
	var used AccessKey
	err = s.st.Write(ctx, func(tx Tx) error {
		now := s.clk.Now()
		k, e := tx.AccessKeyByID(keyID)
		if e != nil || k.HumanID != humanID || !keyWorks(k, stamp(now)) {
			return accessKeyInvalid()
		}
		h, e := tx.HumanByID(humanID)
		if e != nil || h.RemovedAt != nil || h.Role == ServerGuest {
			return accessKeyInvalid()
		}
		if e := stillValid(tx, Principal{Human: &h, KeyID: keyID}, stamp(now)); e != nil {
			return e
		}
		used = k
		out, e = s.insertSession(tx, now, k, SessionFromKey)
		return e
	})
	if err != nil {
		return StartedSession{}, fmt.Errorf("passkey session: %w", err)
	}
	err = s.recordUse(ctx, Principal{Human: &out.Person, KeyID: keyID}, used)
	return
}
