package sqlite

import (
	"encoding/json"

	"github.com/leonidas1712/aboard/server/internal/board"
)

// SearchCandidates uses one ordered scan per page. Reapplying a SQL LIMIT in
// batches would sort the same remaining rows repeatedly for a rare phrase.
func (t *tx) SearchCandidates(boardIDs []string, allOrdinary bool, number int64, before board.SearchPosition, visit func(board.SearchCandidate) bool) error {
	if len(boardIDs) == 0 {
		return nil
	}
	list, args := in(boardIDs)
	// A reply inherits the original ask even when the reply named everyone.
	// An unresolved root or either missing membership cannot establish visibility.
	// Skip recipient decoding for readers who see every ordinary post.
	// Private asks and their descendants use the original participants below.
	audience := "m.to_json, m.recipients_json"
	if allOrdinary {
		audience = "'', NULL"
	}
	query := `SELECT m.id, m.board_id, m.seq, m.at, m.sender_id, m.body, ` + audience + `,
		m.thread_root, m.answer_json, COALESCE(r.ask_json, m.ask_json), r.sender_id, target.kind
		FROM messages m
		LEFT JOIN messages r ON r.id = m.thread_root AND r.board_id = m.board_id
		LEFT JOIN members target ON target.id = json_extract(COALESCE(r.ask_json, m.ask_json), '$.to')
			AND target.board_id = m.board_id
		WHERE m.board_id IN ` + list + `
		AND (m.reply_to IS NULL OR r.id IS NOT NULL)
		AND (COALESCE(r.ask_json, m.ask_json) = 'null' OR (target.id IS NOT NULL AND EXISTS (
			SELECT 1 FROM members a WHERE a.id = COALESCE(r.sender_id, m.sender_id) AND a.board_id = m.board_id)))
		AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id = m.id)`
	if number != 0 {
		query += " AND m.seq=?"
		args = append(args, number)
	}
	if before.Seq != 0 {
		query += " AND (m.at,m.board_id,m.seq) < (?,?,?)"
		args = append(args, before.At, before.BoardID, before.Seq)
	}
	rows, err := t.tx.QueryContext(t.ctx, query+" ORDER BY m.at DESC,m.board_id DESC,m.seq DESC", args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	// Scan reuses the same destinations for the whole page. Reset the
	// projection so a private decision cannot carry over to the next row.
	var c board.SearchCandidate
	var to, answer, ask string
	var recipients, rootSender, targetKind *string
	for rows.Next() {
		c = board.SearchCandidate{}
		if err := rows.Scan(&c.ID, &c.BoardID, &c.Seq, &c.At, &c.SenderID, &c.Body, &to, &recipients,
			&c.ThreadRoot, &answer, &ask, &rootSender, &targetKind); err != nil {
			return err
		}
		if !allOrdinary {
			if err := json.Unmarshal([]byte(to), &c.To); err != nil {
				return err
			}
		}
		if recipients != nil {
			if err := json.Unmarshal([]byte(*recipients), &c.Recipients); err != nil {
				return err
			}
		}
		if targetKind != nil && *targetKind == "human" {
			var root board.Ask
			if err := json.Unmarshal([]byte(ask), &root); err != nil {
				return err
			}
			asker := c.SenderID
			if rootSender != nil {
				asker = *rootSender
			}
			c.Private = &board.PrivateAsk{Asker: asker, Person: root.To}
			c.RootOptions = root.Options
			if err := json.Unmarshal([]byte(answer), &c.Answer); err != nil {
				return err
			}
		}
		if !visit(c) {
			break
		}
	}
	return rows.Err()
}
