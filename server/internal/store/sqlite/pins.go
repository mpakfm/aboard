package sqlite

import "github.com/leonidas1712/aboard/server/internal/board"

func (t *tx) IsPinned(boardID, messageID string) (bool, error) {
	var pinned bool
	err := t.tx.QueryRowContext(t.ctx, "SELECT EXISTS(SELECT 1 FROM message_pins WHERE board_id=? AND message_id=?)", boardID, messageID).Scan(&pinned)
	return pinned, err
}

func (t *tx) InsertPin(boardID, messageID, actorID string, seq int64, at string) error {
	return t.exec(`INSERT INTO message_pins(board_id,message_id,actor_member_id,pinned_seq,pinned_at)
        VALUES (?,?,?,?,?)`, boardID, messageID, actorID, seq, at)
}

func (t *tx) DeletePin(boardID, messageID string) error {
	return t.exec("DELETE FROM message_pins WHERE board_id=? AND message_id=?", boardID, messageID)
}

func (t *tx) PinRefs(boardID string, reader board.Member, readAll bool, before int64, limit int) ([]board.PinRef, error) {
	visible, params := visibleTo(reader, readAll)
	where := "p.board_id=?"
	args := []any{boardID}
	if before > 0 {
		where += " AND p.pinned_seq<?"
		args = append(args, before)
	}
	args = append(args, params...)
	rows, err := t.queryWhere(`SELECT p.pinned_seq, p.pinned_at, m.seq
        FROM message_pins p JOIN messages m ON m.id=p.message_id AND m.board_id=p.board_id`,
		where+" AND "+visible, "ORDER BY p.pinned_seq DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var refs []board.PinRef
	for rows.Next() {
		var r board.PinRef
		if err := rows.Scan(&r.PinnedSeq, &r.PinnedAt, &r.Seq); err != nil {
			return nil, err
		}
		refs = append(refs, r)
	}
	return refs, rows.Err()
}
