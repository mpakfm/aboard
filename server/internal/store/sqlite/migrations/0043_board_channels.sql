ALTER TABLE boards ADD COLUMN channel_enabled INTEGER NOT NULL DEFAULT 0 CHECK (channel_enabled IN (0, 1));
ALTER TABLE boards ADD COLUMN channel_publisher_id TEXT CHECK (channel_enabled = 1 OR channel_publisher_id IS NULL);
