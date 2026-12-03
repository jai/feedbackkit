-- Changelog entries, before/after visual verification media, and Feature Area tags on chats.

ALTER TABLE chats ADD COLUMN area TEXT;
CREATE INDEX chats_by_area ON chats (app, area) WHERE area IS NOT NULL;

CREATE TABLE changelog_entries (
  chat_id TEXT PRIMARY KEY REFERENCES chats (id) ON DELETE CASCADE,
  app TEXT NOT NULL,
  headline TEXT NOT NULL,
  summary TEXT,
  category TEXT NOT NULL DEFAULT 'fix' CHECK (category IN ('feature', 'fix', 'design', 'perf', 'ops')),
  area TEXT,
  release_tag TEXT,
  release_name TEXT,
  release_url TEXT,
  release_published_at INTEGER,
  track TEXT,
  verified_sha TEXT,
  platform TEXT,
  grade TEXT CHECK (grade IS NULL OR grade IN ('verified', 'partial', 'unverified')),
  hidden INTEGER NOT NULL DEFAULT 0,
  shipped_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX changelog_entries_feed ON changelog_entries (app, hidden, release_published_at DESC, shipped_at DESC);
CREATE INDEX changelog_entries_release ON changelog_entries (app, release_tag, shipped_at DESC);
CREATE INDEX changelog_entries_area ON changelog_entries (app, area, shipped_at DESC) WHERE area IS NOT NULL;

CREATE TABLE changelog_media (
  id TEXT PRIMARY KEY,
  chat_id TEXT NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
  side TEXT NOT NULL CHECK (side IN ('before', 'after')),
  kind TEXT NOT NULL CHECK (kind IN ('image', 'video', 'contact_sheet')),
  r2_key TEXT NOT NULL,
  media_type TEXT NOT NULL,
  size INTEGER NOT NULL,
  width INTEGER,
  height INTEGER,
  duration_ms INTEGER,
  caption TEXT,
  idx INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX changelog_media_by_chat ON changelog_media (chat_id, side, idx, created_at);
