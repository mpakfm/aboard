package sqlite

import (
	"database/sql"

	"github.com/leonidas1712/aboard/server/internal/board"
)

func (t *tx) HasMessageRead(memberID string, seq int64) (bool, error) {
	var read bool
	err := t.tx.QueryRowContext(t.ctx, "SELECT EXISTS(SELECT 1 FROM message_reads WHERE member_id=? AND seq=?)", memberID, seq).Scan(&read)
	return read, err
}

func (t *tx) MarkMessageRead(memberID string, seq int64) (bool, error) {
	res, err := t.tx.ExecContext(t.ctx, "INSERT INTO message_reads(member_id, seq) VALUES (?, ?) ON CONFLICT DO NOTHING", memberID, seq)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n != 0, err
}

// MergeMessageReads only considers the stretch ending at the last individual
// read. Use the same definition of an unread row as the board list and stream.
func (t *tx) MergeMessageReads(reader board.Member) (int64, error) {
	var last sql.NullInt64
	err := t.tx.QueryRowContext(t.ctx, "SELECT MAX(seq) FROM message_reads WHERE member_id=?", reader.ID).Scan(&last)
	if err != nil || !last.Valid {
		return reader.Cursor, err
	}
	through := reader.Cursor
	if last.Int64 > through {
		where, args := unreadWhere(reader, false, false)
		var gap sql.NullInt64
		err = t.tx.QueryRowContext(t.ctx, "SELECT MIN(m.seq) FROM messages m WHERE "+where+" AND m.seq <= ?", append(args, last.Int64)...).Scan(&gap)
		if err != nil {
			return 0, err
		}
		if gap.Valid {
			err = t.tx.QueryRowContext(t.ctx, "SELECT MAX(seq) FROM message_reads WHERE member_id=? AND seq < ?", reader.ID, gap.Int64).Scan(&last)
			if err != nil {
				return 0, err
			}
		}
		if last.Valid && last.Int64 > through {
			through = last.Int64
			if err := t.SetCursor(reader.ID, through); err != nil {
				return 0, err
			}
		}
	}
	return through, t.exec("DELETE FROM message_reads WHERE member_id=? AND seq<=?", reader.ID, through)
}
