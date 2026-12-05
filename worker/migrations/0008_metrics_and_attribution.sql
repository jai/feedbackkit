-- Exact milestone timestamps for DORA Lead Time for Changes and builder agent/model attribution.

ALTER TABLE changelog_entries ADD COLUMN opened_at INTEGER;
ALTER TABLE changelog_entries ADD COLUMN merged_at INTEGER;
ALTER TABLE changelog_entries ADD COLUMN released_at INTEGER;
ALTER TABLE changelog_entries ADD COLUMN builder_agent TEXT;
ALTER TABLE changelog_entries ADD COLUMN builder_model TEXT;

UPDATE changelog_entries
  SET opened_at = (SELECT c.created_at FROM chats c WHERE c.id = changelog_entries.chat_id)
  WHERE opened_at IS NULL;

UPDATE changelog_entries
  SET merged_at = shipped_at
  WHERE merged_at IS NULL AND shipped_at IS NOT NULL;

UPDATE changelog_entries
  SET released_at = release_published_at
  WHERE released_at IS NULL AND release_tag IS NOT NULL AND release_published_at IS NOT NULL;

CREATE INDEX changelog_entries_metrics ON changelog_entries (hidden, app, released_at, merged_at);
