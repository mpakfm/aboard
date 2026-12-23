-- A membership belongs to one board. Sequence numbers are unique on that board.
CREATE TABLE IF NOT EXISTS message_reads (
    member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    PRIMARY KEY (member_id, seq)
) WITHOUT ROWID;
