-- The reasoning effort a builder was asked for (`feedbackkit-runner spawn --effort`) and the one its command line
-- carried; null when the spawn named none and the agent used its own default.
ALTER TABLE builder_run_evals ADD COLUMN requested_effort TEXT
  CHECK (requested_effort IS NULL OR requested_effort IN ('low', 'medium', 'high', 'xhigh'));
ALTER TABLE builder_run_evals ADD COLUMN actual_effort TEXT
  CHECK (actual_effort IS NULL OR actual_effort IN ('low', 'medium', 'high', 'xhigh'));
