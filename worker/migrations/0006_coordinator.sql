-- Pinned Coordinator chat: marks an app's persistent coordinator conversation for a sender so the Worker can reuse it
-- and the SDK / web board can pin and badge it separately from individual feedback threads.

ALTER TABLE chats ADD COLUMN is_coordinator INTEGER NOT NULL DEFAULT 0;
CREATE INDEX chats_coordinator ON chats (app, login, is_coordinator) WHERE is_coordinator = 1;
