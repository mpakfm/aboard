-- Keep message ids stable for threads, file references and cursors.
CREATE TABLE IF NOT EXISTS message_deletions (
    message_id TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE
) WITHOUT ROWID;
