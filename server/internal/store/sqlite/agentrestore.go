package sqlite

import (
	"database/sql"
	"errors"

	"github.com/leonidas1712/aboard/server/internal/board"
)

// AgentRestore returns an empty permission for a seat without a pending reconnect.
func (t *tx) AgentRestore(id string) (board.AgentRestore, error) {
	var r board.AgentRestore
	err := t.queryRow("SELECT key_id,expires_at FROM agent_restores WHERE member_id=?", id).Scan(&r.KeyID, &r.Until)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	return r, err
}

func (t *tx) SetAgentRestore(id string, r board.AgentRestore) error {
	if r.Until == "" {
		return t.exec("DELETE FROM agent_restores WHERE member_id=?", id)
	}
	return t.exec(`INSERT INTO agent_restores(member_id,key_id,expires_at) VALUES (?,?,?)
 ON CONFLICT(member_id) DO UPDATE SET key_id=excluded.key_id,expires_at=excluded.expires_at`, id, r.KeyID, r.Until)
}

// RestoreAgent keeps the identity, read position and owner settings. Discard
// transient reports and pending approvals tied to the previous session.
func (t *tx) RestoreAgent(id, digest, keyID, session, harness, now string) error {
	if err := t.SetAgentRestore(id, board.AgentRestore{}); err != nil {
		return err
	}
	if err := t.exec("DELETE FROM agent_locations WHERE member_id=?", id); err != nil {
		return err
	}
	if err := t.exec("DELETE FROM delivery_queue_reports WHERE member_id=?", id); err != nil {
		return err
	}
	if err := t.exec("UPDATE admin_approvals SET state='expired',decided_at=? WHERE agent_id=? AND state='pending'", now, id); err != nil {
		return err
	}
	// In older databases these invitations were blocked only by the
	// issuer's inactive status. Preserve that boundary across reactivation.
	if err := t.exec("UPDATE server_invites SET revoked_at=? WHERE issuing_agent_id=? AND revoked_at IS NULL AND used_at IS NULL", now, id); err != nil {
		return err
	}
	return t.exec(`UPDATE members SET status='active',removed_by=NULL,removed_at=NULL,
 token_digest=?,key_id=?,session=NULLIF(?,''),harness=NULLIF(?,''),
 presence=NULL,presence_since=NULL,presence_at=NULL,delivery=NULL,delivery_warning=NULL
 WHERE id=? AND kind='agent' AND status IN ('left','removed')`, digest, keyID, session, harness, id)
}
