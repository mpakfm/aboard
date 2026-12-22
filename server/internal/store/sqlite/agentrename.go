package sqlite

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/leonidas1712/aboard/server/internal/apierr"
	"github.com/leonidas1712/aboard/server/internal/board"
)

// MemberByAddress also resolves a retired agent name. Administrative selectors
// use MemberByName so a stale command cannot modify a renamed member.
func (t *tx) MemberByAddress(boardID, name string) (board.Member, error) {
	m, err := t.MemberByName(boardID, name)
	if !errors.Is(err, board.ErrNotFound) {
		return m, err
	}
	return scanMember(t.queryRow("SELECT "+memberColumns+" FROM members WHERE board_id = ? AND id = (SELECT member_id FROM agent_names WHERE board_id = ? AND name = ?)", boardID, boardID, name))
}

// RenameAgent updates the address projection only. The original targets, text
// and actor remain in the sealed events. Quoted targets match complete JSON
// strings because member names contain only lower-case letters, digits and '-'.
func (t *tx) RenameAgent(m board.Member, name string) error {
	other, err := t.MemberByAddress(m.BoardID, name)
	if err != nil && !errors.Is(err, board.ErrNotFound) {
		return err
	}
	var reserved bool
	if err := t.queryRow(`SELECT EXISTS(SELECT 1 FROM person_handles h JOIN members p ON p.human_id = h.human_id
 WHERE p.board_id = ? AND p.kind = 'human' AND h.handle = ?)`, m.BoardID, name).Scan(&reserved); err != nil {
		return err
	}
	if reserved || err == nil && other.ID != m.ID {
		return apierr.New(http.StatusConflict, "name_taken", "That name is taken or reserved on this board.", "Choose another name.")
	}
	if err := t.exec("INSERT INTO agent_names(board_id, name, member_id) VALUES (?, ?, ?) ON CONFLICT(board_id, name) DO NOTHING", m.BoardID, m.Name, m.ID); err != nil {
		return err
	}
	if err := t.exec("UPDATE members SET name = ? WHERE id = ?", name, m.ID); err != nil {
		return err
	}
	before, after := `"@`+m.Name+`"`, `"@`+name+`"`
	return t.exec("UPDATE messages SET to_json = replace(to_json, ?, ?) WHERE board_id = ? AND instr(to_json, ?) > 0", before, after, m.BoardID, before)
}

// AgentAliases looks up only the candidate names in a message. Repeated or
// unknown mentions do not turn one post into thousands of individual queries.
func (t *tx) AgentAliases(boardID string, names []string) (map[string]string, error) {
	raw, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT a.name, m.name FROM agent_names a
 JOIN members m ON m.id = a.member_id AND m.board_id = a.board_id
 WHERE a.board_id = ? AND a.name IN (SELECT value FROM json_each(?))`, boardID, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var before, now string
		if err := rows.Scan(&before, &now); err != nil {
			return nil, err
		}
		out[before] = now
	}
	return out, rows.Err()
}
