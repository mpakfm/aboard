-- One short-lived permission per seat. No agent or browser token is stored.
CREATE TABLE IF NOT EXISTS agent_restores (
    member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
    key_id TEXT NOT NULL REFERENCES access_keys(id) ON DELETE CASCADE,
    expires_at TEXT NOT NULL
) WITHOUT ROWID;
