package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/leonidas1712/aboard/server/internal/board"
)

// InsertMessage adds a message.
func (t *tx) InsertMessage(m board.Message) error {
	to, err := json.Marshal(m.To)
	if err != nil {
		return fmt.Errorf("encode targets: %w", err)
	}
	if m.Redactions == nil {
		m.Redactions = []board.Redaction{}
	}
	red, err := json.Marshal(m.Redactions)
	if err != nil {
		return fmt.Errorf("encode redactions: %w", err)
	}
	var recipients *string
	if m.Recipients != nil {
		b, err := json.Marshal(m.Recipients)
		if err != nil {
			return fmt.Errorf("encode recipients: %w", err)
		}
		s := string(b)
		recipients = &s
	}
	if m.Mentions == nil {
		m.Mentions = []board.Mention{}
	}
	men, err := json.Marshal(m.Mentions)
	if err != nil {
		return fmt.Errorf("encode mentions: %w", err)
	}
	if m.About == nil {
		m.About = []board.TaskTag{}
	}
	about, err := json.Marshal(m.About)
	if err != nil {
		return fmt.Errorf("encode task tags: %w", err)
	}
	files, err := json.Marshal(m.Files)
	if err != nil {
		return err
	}
	ask, err := json.Marshal(m.Ask)
	if err != nil {
		return err
	}
	answer, err := json.Marshal(m.Answer)
	if err != nil {
		return err
	}
	if err := t.exec("INSERT INTO messages (id, board_id, seq, at, sender_id, to_json, body, reply_to, thread_root, urgent, expects_reply, redactions_json, recipients_json, mentions_json, about_json, ask_json, answer_json, files_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		m.ID, m.BoardID, m.Seq, m.At, m.SenderID, string(to), m.Body, m.ReplyTo, m.ThreadRoot, m.Urgent, m.ExpectsReply, string(red), recipients, string(men), string(about), string(ask), string(answer), string(files)); err != nil {
		return err
	}
	return t.exec("UPDATE boards SET message_count = message_count + 1, last_message_at = ? WHERE id = ?", m.At, m.BoardID)
}

func (t *tx) DeleteMessageText(id, marker string) error {
	if _, err := t.tx.ExecContext(t.ctx, "INSERT INTO message_deletions (message_id) VALUES (?)", id); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, `UPDATE messages SET body=?, mentions_json='[]', redactions_json='[]', urgent=0, expects_reply=0 WHERE id=?`, marker, id)
	return err
}

const threadTarget = ` LEFT JOIN messages tr ON tr.id = m.thread_root
    LEFT JOIN members target ON target.id = json_extract(COALESCE(tr.ask_json,m.ask_json),'$.to')`

const messageSelect = `SELECT m.id, m.board_id, m.seq, m.at, m.sender_id, m.to_json, m.body, m.reply_to,
	m.urgent, m.expects_reply, m.redactions_json, m.mentions_json, s.name, s.kind, s.role, s.owner, s.human_id, s.harness, r.seq,
	m.thread_root, tr.seq, rs.name, m.recipients_json,
	(SELECT COUNT(DISTINCT o.human_id) FROM members o WHERE o.board_id = m.board_id AND o.kind = 'agent'), m.about_json, m.ask_json, m.answer_json, m.files_json,
    COALESCE(tr.sender_id,m.sender_id),
    CASE WHEN target.kind IS NOT 'agent' THEN json_extract(COALESCE(tr.ask_json,m.ask_json), '$.to') END,
    EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id = m.id),
    EXISTS (SELECT 1 FROM messages child WHERE child.reply_to = m.id)
	FROM messages m JOIN members s ON s.id = m.sender_id LEFT JOIN messages r ON r.id = m.reply_to
	LEFT JOIN members rs ON rs.id = r.sender_id` + threadTarget

// addressedTo is a SQL condition matching messages whose targets include all, @name or
// role:R, or owner:handle with its recorded recipient ID. Parameters are @name,
// role:R and the reader ID.
var addressedTo = addressedToAs("m")

// addressedToAs is addressedTo for the messages table under another alias.
func addressedToAs(alias string) string {
	return `(EXISTS (SELECT 1 FROM json_each(` + alias + `.to_json) WHERE value IN ('all', ?, ?)) OR (EXISTS (SELECT 1 FROM json_each(` + alias + `.to_json) WHERE value LIKE 'owner:%') AND EXISTS (SELECT 1 FROM json_each(` + alias + `.recipients_json) WHERE value = ?)))`
}

func (t *tx) queryMessages(where string, args ...any) ([]board.Message, error) {
	rows, err := t.tx.QueryContext(t.ctx, messageSelect+" WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // rows.Err is checked below
	var out []board.Message
	for rows.Next() {
		var m board.Message
		var to, red, men, about, ask, answer, files string
		var recipients, person *string
		var asker string
		if err := rows.Scan(&m.ID, &m.BoardID, &m.Seq, &m.At, &m.SenderID, &to, &m.Body, &m.ReplyTo,
			&m.Urgent, &m.ExpectsReply, &red, &men, &m.SenderName, &m.SenderKind, &m.SenderRole, &m.SenderOwner, &m.SenderHuman, &m.SenderHarness, &m.ReplyToSeq,
			&m.ThreadRoot, &m.ThreadRootSeq, &m.ReplyToFrom, &recipients, &m.AgentOwners, &about, &ask, &answer, &files, &asker, &person, &m.Deleted, &m.HasDirectReply); err != nil {
			return nil, err
		}
		if person != nil {
			m.Private = &board.PrivateAsk{Asker: asker, Person: *person}
		}
		if err := json.Unmarshal([]byte(files), &m.Files); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ask), &m.Ask); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(answer), &m.Answer); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(men), &m.Mentions); err != nil {
			return nil, fmt.Errorf("decode mentions: %w", err)
		}
		if err := json.Unmarshal([]byte(about), &m.About); err != nil {
			return nil, fmt.Errorf("decode task tags: %w", err)
		}
		if recipients != nil {
			if err := json.Unmarshal([]byte(*recipients), &m.Recipients); err != nil {
				return nil, fmt.Errorf("message %s recipients: %w", m.ID, err)
			}
			if m.Recipients == nil {
				m.Recipients = []string{}
			}
		}
		if err := json.Unmarshal([]byte(to), &m.To); err != nil {
			return nil, fmt.Errorf("message %s targets: %w", m.ID, err)
		}
		if err := json.Unmarshal([]byte(red), &m.Redactions); err != nil {
			return nil, fmt.Errorf("message %s redactions: %w", m.ID, err)
		}
		if err := json.Unmarshal([]byte(men), &m.Mentions); err != nil {
			return nil, fmt.Errorf("message %s mentions: %w", m.ID, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func targetsOf(reader board.Member) (name, role string) {
	name = "@" + reader.Name
	if reader.Role != nil && *reader.Role != "" {
		role = "role:" + *reader.Role
	}
	return name, role
}

// Timeline returns messages that reader may see and that match q, oldest first. When
// readAll is true (open visibility, or a human reader) only private threads restrict reads.
func (t *tx) Timeline(boardID string, reader board.Member, readAll bool, q board.TimelineQuery) ([]board.Message, error) {
	name, role := targetsOf(reader)
	where := []string{"m.board_id = ?", "m.seq > ?"}
	args := []any{boardID, q.After}
	if q.TaskID != "" {
		where = append(where, "EXISTS (SELECT 1 FROM json_each(m.about_json) WHERE json_extract(value, '$.id') = ?)")
		args = append(args, q.TaskID)
	}
	if q.Before > 0 {
		where, args = append(where, "m.seq < ?"), append(args, q.Before)
	}
	ordinary, params := ordinaryVisibility("m", reader, readAll)
	visible, vargs := privateVisibility("m", reader, ordinary, params, q.PendingAt, false)
	where, args = append(where, visible), append(args, vargs...)
	if q.FromID != "" {
		where, args = append(where, "m.sender_id = ?"), append(args, q.FromID)
	}
	if q.SenderRole != "" {
		where, args = append(where, "s.role = ?"), append(args, q.SenderRole)
	}
	if q.ToMe {
		where, args = append(where, "m.sender_id <> ? AND "+addressedTo), append(args, reader.ID, name, role, reader.ID)
	}
	order := "m.seq"
	if q.Newest {
		order = "m.seq DESC"
	}
	ms, err := t.queryMessages(strings.Join(where, " AND ")+" ORDER BY "+order+" LIMIT ?", append(args, q.Limit)...)
	if q.Newest {
		slices.Reverse(ms)
	}
	return ms, err
}

// Inbox returns messages after the reader's cursor that it didn't send and that are
// addressed to it or, when mentions is true, mention it with wakes set, oldest first.
func (t *tx) Inbox(reader board.Member, mentions bool, limit int) ([]board.Message, error) {
	where, args := unreadWhere(reader, true, mentions)
	return t.queryMessages(where+" ORDER BY m.seq LIMIT ?", append(args, limit)...)
}

func unreadWhere(reader board.Member, addressedOnly, mentions bool) (where string, values []any) {
	ordinary := "1"
	var params []any
	if addressedOnly {
		name, role := targetsOf(reader)
		ordinary = addressedTo + " OR (? AND EXISTS (SELECT 1 FROM json_each(m.mentions_json) WHERE json_extract(value, '$.id') = ? AND json_extract(value, '$.wakes')))"
		params = []any{name, role, reader.ID, mentions, reader.ID}
	}
	visible, args := privateVisibility("m", reader, ordinary, params, "", addressedOnly)
	if reader.Kind == "human" {
		visible += " AND NOT EXISTS (SELECT 1 FROM message_reads r WHERE r.member_id = ? AND r.seq = m.seq)"
		args = append(args, reader.ID)
	}
	return "m.board_id = ? AND m.seq > ? AND m.sender_id <> ? AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id=m.id) AND " + visible, append([]any{reader.BoardID, reader.Cursor, reader.ID}, args...)
}

// CountUnread counts messages visible after the reader's cursor.
func (t *tx) CountUnread(reader board.Member, addressedOnly, mentions bool) (int64, error) {
	where, args := unreadWhere(reader, addressedOnly, mentions)
	var n int64
	err := t.tx.QueryRowContext(t.ctx, "SELECT COUNT(*) FROM messages m WHERE "+where, args...).Scan(&n)
	return n, err
}

// A private ask makes the whole thread private, including ordinary-looking
// follow-ups. A missing target must not turn it into a public thread.
const privateAskRoots = `FROM messages p LEFT JOIN members person ON person.id = json_extract(p.ask_json, '$.to')
	WHERE p.ask_json <> 'null' AND person.kind IS NOT 'agent' AND p.id = `

// Only ordinary requests to the original recipient can be reminders.
// An answer may carry expects_reply too, but remains a structured decision.
const replyReminder = `m.board_id = ? AND m.expects_reply AND m.ask_json = 'null' AND m.answer_json = 'null'
	AND NOT EXISTS (SELECT 1 ` + privateAskRoots + `m.thread_root)
	AND NOT EXISTS (SELECT 1 FROM reply_dismissals d WHERE d.member_id = ? AND d.message_id = m.id)
	AND EXISTS (SELECT 1 FROM json_each(m.recipients_json) WHERE value = ?)`

func needsReplyCountQuery(reader board.Member) (sqlText string, params []any) {
	query := `SELECT COUNT(*) FROM messages m
		WHERE ` + replyReminder + ` AND m.sender_id <> ?
		AND NOT EXISTS (SELECT 1 FROM messages r WHERE r.reply_to = m.id AND r.sender_id = ? AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id=r.id))`
	return query, []any{reader.BoardID, reader.ID, reader.ID, reader.ID, reader.ID}
}

// CountNeedsReply uses recorded recipient ids so a reused name cannot inherit questions.
func (t *tx) CountNeedsReply(reader board.Member) (int64, error) {
	var n int64
	query, args := needsReplyCountQuery(reader)
	err := t.tx.QueryRowContext(t.ctx, query, args...).Scan(&n)
	return n, err
}

// RepliesWaiting keeps the newest recorded request per sender and thread that the
// addressed person has not answered, irrespective of their read position.
func (t *tx) RepliesWaiting(reader board.Member, limit int) ([]board.Message, int64, error) {
	where := replyReminder + `
		AND NOT EXISTS (SELECT 1 FROM messages r
			WHERE r.thread_root = COALESCE(m.thread_root, m.id) AND r.seq > m.seq AND r.sender_id = ? AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id=r.id))
		AND NOT EXISTS (SELECT 1 FROM messages newer
			WHERE newer.board_id = m.board_id AND newer.sender_id = m.sender_id
			AND newer.expects_reply AND newer.ask_json = 'null' AND newer.answer_json = 'null' AND newer.seq > m.seq
			AND COALESCE(newer.thread_root, newer.id) = COALESCE(m.thread_root, m.id)
			AND EXISTS (SELECT 1 FROM json_each(newer.recipients_json) WHERE value = ?))`
	args := []any{reader.BoardID, reader.ID, reader.ID, reader.ID, reader.ID}
	var count int64
	if err := t.tx.QueryRowContext(t.ctx, "SELECT COUNT(*) FROM messages m WHERE "+where, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	msgs, err := t.queryMessages(where+" ORDER BY m.at DESC, m.id DESC LIMIT ?", append(args, limit)...)
	return msgs, count, err
}

func (t *tx) DirectReplySeqs(messageID string, reader board.Member, readAll bool) (map[string]int64, error) {
	visible, args := visibleAs("r", reader, readAll)
	rows, err := t.queryWhere(`SELECT r.sender_id, MIN(r.seq)
		FROM messages original JOIN json_each(original.recipients_json) recipient
		JOIN messages r ON r.reply_to = original.id AND r.sender_id = recipient.value`,
		`original.id = ? AND r.board_id = original.board_id
		AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id = r.id)
		AND `+visible, "GROUP BY r.sender_id", append([]any{messageID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	replies := make(map[string]int64)
	for rows.Next() {
		var id string
		var seq int64
		if err := rows.Scan(&id, &seq); err != nil {
			return nil, err
		}
		replies[id] = seq
	}
	return replies, rows.Err()
}

// visibleTo returns the condition and arguments that keep the messages reader may see.
func visibleTo(reader board.Member, readAll bool) (cond string, args []any) {
	return visibleAs("m", reader, readAll)
}

// privateVisibility applies the thread root's membership check before pagination
// or aggregation. A missing target fails closed. Never use to_json for privacy:
// old answers may name all, and a member name may have been reused.
//
// Timeline alone may include an open root as a status. Inbox and badge counts
// instead select only actual decisions for the original asking seat.
func privateVisibility(alias string, reader board.Member, fallback string, args []any, pendingAt string, delivery bool) (where string, values []any) {
	eligible := "p.sender_id = ? AND (" + alias + ".sender_id = p.sender_id OR (" + alias + ".sender_id = person.id AND " + alias + ".answer_json <> 'null'))"
	if delivery {
		eligible = "p.sender_id = ? AND " + alias + ".sender_id = person.id AND " + alias + ".answer_json <> 'null'"
	}
	params := []any{reader.ID, reader.ID}
	status := ""
	if pendingAt != "" {
		status = ` OR (p.id = ` + alias + `.id
     AND (json_extract(p.ask_json,'$.going_at') IS NULL OR json_extract(p.ask_json,'$.going_at') > ?)
     AND NOT EXISTS (SELECT 1 FROM messages d
         WHERE json_extract(d.answer_json,'$.ask_id') = p.id AND (d.sender_id = person.id
           OR (d.sender_id = p.sender_id AND json_extract(d.answer_json,'$.withdrawn')))))`
		params = append(params, pendingAt)
	}
	// The target id lives on the root even when this row is a reply to a reply.
	cond := `COALESCE((SELECT CASE WHEN person.id = ? OR (` + eligible + `)` + status + ` THEN 1 ELSE 0 END
    ` + privateAskRoots + `COALESCE(` + alias + `.thread_root, ` + alias + `.id)), (` + fallback + `))`
	return cond, append(params, args...)
}

// visibleAs is visibleTo for the messages table under another alias.
func visibleAs(alias string, reader board.Member, readAll bool) (cond string, args []any) {
	ordinary, params := ordinaryVisibility(alias, reader, readAll)
	return privateVisibility(alias, reader, ordinary, params, "", false)
}

func ordinaryVisibility(alias string, reader board.Member, readAll bool) (cond string, args []any) {
	if readAll {
		return "1", nil
	}
	name, role := targetsOf(reader)
	return "(" + alias + ".sender_id = ? OR " + addressedToAs(alias) + ")", []any{reader.ID, name, role, reader.ID}
}

// in returns "(?, ?, …)" for n parameters, and the values as arguments.
func in(values []string) (list string, args []any) {
	args = make([]any, 0, len(values))
	for _, v := range values {
		args = append(args, v)
	}
	return "(?" + strings.Repeat(", ?", len(values)-1) + ")", args
}

// queryWhere runs from + " WHERE " + where + " " + rest. Every value is a parameter in
// args; the conditions only hold placeholders.
func (t *tx) queryWhere(from, where, rest string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(t.ctx, from+" WHERE "+where+" "+rest, args...)
}

// Threads lists the board's threads with a reply reader may see whose first message it
// may see too, the newest such reply first.
func (t *tx) Threads(boardID string, reader board.Member, readAll bool, limit int) ([]board.ThreadInfo, error) {
	reply, rargs := visibleAs("m", reader, readAll)
	root, oargs := visibleAs("r", reader, readAll)
	rows, err := t.queryWhere("SELECT m.thread_root FROM messages m JOIN messages r ON r.id = m.thread_root",
		"m.board_id = ? AND "+reply+" AND "+root, "GROUP BY m.thread_root ORDER BY MAX(m.seq) DESC LIMIT ?",
		append(append(append([]any{boardID}, rargs...), oargs...), limit)...)
	if err != nil {
		return nil, err
	}
	var out []board.ThreadInfo
	for rows.Next() {
		var info board.ThreadInfo
		if err := rows.Scan(&info.RootID); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, info)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}

	// Who replied in each thread, in the order they first replied.
	ids := make([]string, 0, len(out))
	for _, info := range out {
		ids = append(ids, info.RootID)
	}
	list, args := in(ids)
	rows, err = t.queryWhere("SELECT m.thread_root, s.name FROM messages m JOIN members s ON s.id = m.sender_id",
		"m.thread_root IN "+list+" AND "+reply, "GROUP BY m.thread_root, m.sender_id ORDER BY MIN(m.seq)",
		append(args, rargs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // rows.Err is checked below
	repliers := map[string][]string{}
	for rows.Next() {
		var rootID, name string
		if err := rows.Scan(&rootID, &name); err != nil {
			return nil, err
		}
		repliers[rootID] = append(repliers[rootID], name)
	}
	for i := range out {
		out[i].Repliers = repliers[out[i].RootID]
	}
	return out, rows.Err()
}

// InsertReaction adds a member's reaction to a message.
func (t *tx) InsertReaction(r board.Reaction) error {
	return t.exec("INSERT INTO reactions (message_id, member_id, name, at) VALUES (?, ?, ?, ?)", r.MessageID, r.MemberID, r.Name, r.At)
}

// DeleteReaction removes a member's reaction to a message, if there is one.
func (t *tx) DeleteReaction(messageID, memberID, name string) error {
	return t.exec("DELETE FROM reactions WHERE message_id = ? AND member_id = ? AND name = ?", messageID, memberID, name)
}

// Reactions returns the reactions to each message that has any, oldest first.
func (t *tx) Reactions(messageIDs []string) (map[string][]board.Reaction, error) {
	out := map[string][]board.Reaction{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	list, args := in(messageIDs)
	rows, err := t.queryWhere("SELECT r.message_id, r.member_id, s.name, r.name, r.at FROM reactions r JOIN members s ON s.id = r.member_id",
		"r.message_id IN "+list, "ORDER BY r.at, r.rowid", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // rows.Err is checked below
	for rows.Next() {
		var r board.Reaction
		if err := rows.Scan(&r.MessageID, &r.MemberID, &r.MemberName, &r.Name, &r.At); err != nil {
			return nil, err
		}
		out[r.MessageID] = append(out[r.MessageID], r)
	}
	return out, rows.Err()
}

// countReplies counts the replies matching where in each thread, with the newest time.
func (t *tx) countReplies(where string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(t.ctx, "SELECT m.thread_root, COUNT(*), MAX(m.at) FROM messages m WHERE "+where+" GROUP BY m.thread_root", args...)
}

// Thread returns the replies in a thread that reader may see, oldest first.
func (t *tx) Thread(rootID string, reader board.Member, readAll bool, after int64, limit int) ([]board.Message, error) {
	visible, args := visibleTo(reader, readAll)
	return t.queryMessages("m.thread_root = ? AND m.seq > ? AND "+visible+" ORDER BY m.seq LIMIT ?",
		append(append([]any{rootID, after}, args...), limit)...)
}

// ThreadCounts counts the replies reader may see in each of the threads rootIDs start.
func (t *tx) ThreadCounts(reader board.Member, readAll bool, rootIDs []string) (map[string]board.ThreadCount, error) {
	out := map[string]board.ThreadCount{}
	if len(rootIDs) == 0 {
		return out, nil
	}
	visible, vargs := visibleTo(reader, readAll)
	args := make([]any, 0, len(rootIDs)+len(vargs))
	for _, id := range rootIDs {
		args = append(args, id)
	}
	rows, err := t.countReplies("m.thread_root IN (?"+strings.Repeat(", ?", len(rootIDs)-1)+") AND "+visible, append(args, vargs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // rows.Err is checked below
	for rows.Next() {
		var root string
		var c board.ThreadCount
		if err := rows.Scan(&root, &c.Replies, &c.LastAt); err != nil {
			return nil, err
		}
		out[root] = c
	}
	return out, rows.Err()
}

// MessageByID finds a message.
func (t *tx) MessageByID(id string) (board.Message, error) {
	ms, err := t.queryMessages("m.id = ?", id)
	if err != nil {
		return board.Message{}, err
	}
	if len(ms) == 0 {
		return board.Message{}, board.ErrNotFound
	}
	return ms[0], nil
}

// MessagesBySeq returns the messages among seqs, keyed by seq.
func (t *tx) MessagesBySeq(boardID string, seqs []int64) (map[int64]board.Message, error) {
	out := map[int64]board.Message{}
	if len(seqs) == 0 {
		return out, nil
	}
	args := []any{boardID}
	for _, s := range seqs {
		args = append(args, s)
	}
	ms, err := t.queryMessages("m.board_id = ? AND m.seq IN (?"+strings.Repeat(", ?", len(seqs)-1)+")", args...)
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		out[m.Seq] = m
	}
	return out, nil
}

// Asks returns ask messages by their original sequence.
func (t *tx) Asks(boardID string) ([]board.Message, error) {
	return t.queryMessages("m.board_id = ? AND m.ask_json <> 'null' ORDER BY m.seq", boardID)
}

// For private asks both projections ignore old decisions from anyone
// except the person asked or a withdrawing author.
const recordedDecision = `(target.kind = 'agent' OR m.sender_id = target.id OR
	(m.sender_id = tr.sender_id AND json_extract(m.answer_json,'$.withdrawn')))`

// Unary + strips the TEXT affinity of q.id, letting SQLite seek into
// messages_answers, whose JSON expression has no affinity.
const askStatusesQuery = `SELECT json_extract(q.ask_json,'$.blocking'), json_extract(q.ask_json,'$.going_at'),
	(SELECT COALESCE(json_extract(m.answer_json,'$.withdrawn'),0)
	 FROM messages m` + threadTarget + `
	 WHERE json_extract(m.answer_json,'$.ask_id') = +q.id AND ` + recordedDecision + `
	 ORDER BY m.seq DESC LIMIT 1)
	FROM messages q
	WHERE q.board_id = ? AND q.ask_json <> 'null' AND json_extract(q.ask_json,'$.to') = ?`

func (t *tx) AskStatuses(boardID, memberID string) ([]board.AskStatus, error) {
	rows, err := t.tx.QueryContext(t.ctx, askStatusesQuery, boardID, memberID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []board.AskStatus
	for rows.Next() {
		var a board.AskStatus
		if err := rows.Scan(&a.Blocking, &a.GoingAt, &a.DecisionWithdrawn); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// LatestAnswer reads the last recorded decision or withdrawal.
func (t *tx) LatestAnswer(askID string) (board.Message, error) {
	ms, e := t.queryMessages(`json_extract(m.answer_json, '$.ask_id') = ?
      AND `+recordedDecision+` ORDER BY m.seq DESC LIMIT 1`, askID)
	if e != nil {
		return board.Message{}, e
	}
	if len(ms) == 0 {
		return board.Message{}, board.ErrNotFound
	}
	return ms[0], nil
}
