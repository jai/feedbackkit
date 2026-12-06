ALTER TABLE chats ADD COLUMN preferred_agent TEXT;
ALTER TABLE chats ADD COLUMN preferred_model TEXT;
ALTER TABLE messages ADD COLUMN preferred_agent TEXT;
ALTER TABLE messages ADD COLUMN preferred_model TEXT;

CREATE TABLE builder_run_evals (
  run_id TEXT PRIMARY KEY,
  chat_id TEXT NOT NULL,
  app TEXT NOT NULL,
  repo TEXT NOT NULL,
  requested_agent TEXT,
  requested_model TEXT,
  actual_agent TEXT NOT NULL,
  actual_model TEXT NOT NULL,
  overridden_by_agent INTEGER NOT NULL DEFAULT 0 CHECK (overridden_by_agent IN (0, 1)),
  override_reason TEXT,
  outcome TEXT NOT NULL CHECK (outcome IN ('shipped', 'blocked', 'abandoned')),
  lead_time_seconds INTEGER CHECK (lead_time_seconds IS NULL OR lead_time_seconds >= 0),
  first_pass_ci INTEGER NOT NULL DEFAULT 0 CHECK (first_pass_ci IN (0, 1)),
  bounce_count INTEGER NOT NULL DEFAULT 0 CHECK (bounce_count >= 0),
  ci_failures_json TEXT NOT NULL DEFAULT '[]',
  model_fuckups_json TEXT NOT NULL DEFAULT '[]',
  code_quality INTEGER NOT NULL CHECK (code_quality BETWEEN 1 AND 5),
  spec_fit INTEGER NOT NULL CHECK (spec_fit BETWEEN 1 AND 5),
  proof_quality INTEGER NOT NULL CHECK (proof_quality BETWEEN 1 AND 5),
  shipped_refs_json TEXT NOT NULL DEFAULT '[]',
  reviewer_notes TEXT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX builder_run_evals_by_model ON builder_run_evals (actual_agent, actual_model, created_at DESC);
CREATE INDEX builder_run_evals_by_app ON builder_run_evals (app, outcome, created_at DESC);
CREATE INDEX builder_run_evals_by_chat ON builder_run_evals (chat_id, created_at DESC);
