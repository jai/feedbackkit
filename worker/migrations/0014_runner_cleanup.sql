-- A purge request survives the chat, without retaining its content or sender.
CREATE TABLE runner_cleanup (
  chat TEXT PRIMARY KEY,
  app TEXT NOT NULL,
  deleted_at INTEGER NOT NULL,
  acknowledged_at INTEGER
);
