-- Keep references only. The message and the pin event supply the two sequences.
CREATE TABLE message_pins (
    board_id        TEXT    NOT NULL REFERENCES boards (id),
    message_id      TEXT    NOT NULL REFERENCES messages (id),
    actor_member_id TEXT    NOT NULL REFERENCES members (id),
    pinned_seq      INTEGER NOT NULL,
    pinned_at       TEXT    NOT NULL,
    PRIMARY KEY (board_id, message_id),
    UNIQUE (board_id, pinned_seq),
    FOREIGN KEY (board_id, pinned_seq) REFERENCES events (board_id, seq)
);
