-- Two-hop dependency release tracking: records upstream library repo and downstream host-app adoption & release milestones.

ALTER TABLE changelog_entries ADD COLUMN source_repo TEXT;
ALTER TABLE changelog_entries ADD COLUMN downstream_repo TEXT;
ALTER TABLE changelog_entries ADD COLUMN downstream_commit_sha TEXT;
ALTER TABLE changelog_entries ADD COLUMN downstream_commit_url TEXT;
ALTER TABLE changelog_entries ADD COLUMN downstream_merged_at INTEGER;
ALTER TABLE changelog_entries ADD COLUMN downstream_release_tag TEXT;
ALTER TABLE changelog_entries ADD COLUMN downstream_release_url TEXT;
ALTER TABLE changelog_entries ADD COLUMN downstream_released_at INTEGER;

CREATE INDEX changelog_entries_dep_hops ON changelog_entries (hidden, source_repo, downstream_released_at);
