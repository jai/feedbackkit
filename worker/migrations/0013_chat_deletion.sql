-- A chat stays intact for undo. Times are epoch milliseconds, logins are lower-case.
ALTER TABLE chats ADD COLUMN deleted_at INTEGER;
ALTER TABLE chats ADD COLUMN deleted_by TEXT;
-- Reserve expired chats before removing any bytes. A retry can finish an interrupted purge.
ALTER TABLE chats ADD COLUMN purge_started_at INTEGER;
CREATE INDEX chats_by_deletion ON chats (deleted_at) WHERE deleted_at IS NOT NULL;

-- Ordinary reads, including runner and dashboard reads, share the same visibility rule.
CREATE VIEW active_chats AS SELECT * FROM chats WHERE deleted_at IS NULL;
CREATE INDEX images_by_key ON images (r2_key);
