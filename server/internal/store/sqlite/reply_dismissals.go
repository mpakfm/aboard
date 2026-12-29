package sqlite

func (t *tx) DismissReply(memberID, messageID string) (bool, error) {
	res, err := t.tx.ExecContext(t.ctx, `INSERT INTO reply_dismissals(member_id, message_id, revision)
		VALUES (?, ?, (SELECT COALESCE(MAX(revision), 0)+1 FROM reply_dismissals WHERE member_id=?))
		ON CONFLICT(member_id, message_id) DO NOTHING`, memberID, messageID, memberID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n != 0, err
}

func (t *tx) ReplyRevision(memberID string) (int64, error) {
	var revision int64
	err := t.tx.QueryRowContext(t.ctx, "SELECT COALESCE(MAX(revision), 0) FROM reply_dismissals WHERE member_id=?", memberID).Scan(&revision)
	return revision, err
}

func (t *tx) DismissedReplies(memberID string, messageIDs []string) (map[string]bool, error) {
	if len(messageIDs) == 0 {
		return nil, nil
	}
	list, args := in(messageIDs)
	rows, err := t.queryWhere("SELECT message_id FROM reply_dismissals", "message_id IN "+list+" AND member_id=?", "", append(args, memberID)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
