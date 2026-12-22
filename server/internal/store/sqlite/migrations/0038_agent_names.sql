-- Retired addresses remain reserved to one seat, even after removal.
CREATE TABLE IF NOT EXISTS agent_names (
    board_id TEXT NOT NULL REFERENCES boards(id),
    name TEXT NOT NULL,
    member_id TEXT NOT NULL REFERENCES members(id),
    PRIMARY KEY (board_id, name)
) WITHOUT ROWID;
