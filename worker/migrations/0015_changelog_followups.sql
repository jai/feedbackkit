-- The full run ID keys the entry and its proof. The parent owns both for deletion.
-- Copy every writable column, including release milestones and dependency hops.

CREATE TABLE changelog_entries_new (
  chat_id TEXT PRIMARY KEY,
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
  updated_at INTEGER NOT NULL,
  opened_at INTEGER,
  merged_at INTEGER,
  released_at INTEGER,
  builder_agent TEXT,
  builder_model TEXT,
  source_repo TEXT,
  downstream_repo TEXT,
  downstream_commit_sha TEXT,
  downstream_commit_url TEXT,
  downstream_merged_at INTEGER,
  downstream_release_tag TEXT,
  downstream_release_url TEXT,
  downstream_released_at INTEGER,
  parent_chat_id TEXT GENERATED ALWAYS AS (substr(chat_id, 1, 19)) VIRTUAL
    REFERENCES chats (id) ON DELETE CASCADE
);
INSERT INTO changelog_entries_new (chat_id, app, headline, summary, category, area, release_tag, release_name, release_url, release_published_at, track, verified_sha, platform, grade, hidden, shipped_at, updated_at, opened_at, merged_at, released_at, builder_agent, builder_model, source_repo, downstream_repo, downstream_commit_sha, downstream_commit_url, downstream_merged_at, downstream_release_tag, downstream_release_url, downstream_released_at)
SELECT chat_id, app, headline, summary, category, area, release_tag, release_name, release_url, release_published_at, track, verified_sha, platform, grade, hidden, shipped_at, updated_at, opened_at, merged_at, released_at, builder_agent, builder_model, source_repo, downstream_repo, downstream_commit_sha, downstream_commit_url, downstream_merged_at, downstream_release_tag, downstream_release_url, downstream_released_at FROM changelog_entries;
DROP TABLE changelog_entries;
ALTER TABLE changelog_entries_new RENAME TO changelog_entries;
CREATE INDEX changelog_entries_feed ON changelog_entries (app, hidden, release_published_at DESC, shipped_at DESC);
CREATE INDEX changelog_entries_release ON changelog_entries (app, release_tag, shipped_at DESC);
CREATE INDEX changelog_entries_area ON changelog_entries (app, area, shipped_at DESC) WHERE area IS NOT NULL;
CREATE INDEX changelog_entries_metrics ON changelog_entries (hidden, app, released_at, merged_at);
CREATE INDEX changelog_entries_dep_hops ON changelog_entries (hidden, source_repo, downstream_released_at);
CREATE INDEX changelog_entries_parent ON changelog_entries (parent_chat_id);

CREATE TABLE changelog_media_new (
  id TEXT PRIMARY KEY,
  chat_id TEXT NOT NULL,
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
  created_at INTEGER NOT NULL,
  parent_chat_id TEXT GENERATED ALWAYS AS (substr(chat_id, 1, 19)) VIRTUAL
    REFERENCES chats (id) ON DELETE CASCADE
);
INSERT INTO changelog_media_new (id, chat_id, side, kind, r2_key, media_type, size, width, height, duration_ms, caption, idx, created_at)
SELECT id, chat_id, side, kind, r2_key, media_type, size, width, height, duration_ms, caption, idx, created_at FROM changelog_media;
DROP TABLE changelog_media;
ALTER TABLE changelog_media_new RENAME TO changelog_media;
CREATE INDEX changelog_media_by_chat ON changelog_media (chat_id, side, idx, created_at);
CREATE INDEX changelog_media_parent ON changelog_media (parent_chat_id);
