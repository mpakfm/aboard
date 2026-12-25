-- Personal attention state, like message_reads. A revision only orders
-- this membership's changes for its own streams.
CREATE TABLE IF NOT EXISTS reply_dismissals (
    member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
    message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    PRIMARY KEY (member_id, message_id),
    UNIQUE (member_id, revision)
) WITHOUT ROWID;
