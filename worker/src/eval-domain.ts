export const BuilderEvalOutcome = {
  Shipped: "shipped",
  Blocked: "blocked",
  Abandoned: "abandoned",
} as const;

export type BuilderEvalOutcome = (typeof BuilderEvalOutcome)[keyof typeof BuilderEvalOutcome];

export const BUILDER_EVAL_OUTCOMES: readonly BuilderEvalOutcome[] = [
  BuilderEvalOutcome.Shipped,
  BuilderEvalOutcome.Blocked,
  BuilderEvalOutcome.Abandoned,
];

export const CiFailureCategory = {
  Lint: "lint",
  Unit: "unit",
  Integration: "integration",
  Ui: "ui",
  InfraFlake: "infra_flake",
  Timeout: "timeout",
  Release: "release",
  Deploy: "deploy",
  Other: "other",
} as const;

export type CiFailureCategory = (typeof CiFailureCategory)[keyof typeof CiFailureCategory];

export const CI_FAILURE_CATEGORIES: readonly CiFailureCategory[] = [
  CiFailureCategory.Lint,
  CiFailureCategory.Unit,
  CiFailureCategory.Integration,
  CiFailureCategory.Ui,
  CiFailureCategory.InfraFlake,
  CiFailureCategory.Timeout,
  CiFailureCategory.Release,
  CiFailureCategory.Deploy,
  CiFailureCategory.Other,
];

export const ModelFuckupKind = {
  HallucinatedApi: "hallucinated_api",
  MissedSpec: "missed_spec",
  BrokeUnrelatedTest: "broke_unrelated_test",
  PublicHygieneLeak: "public_hygiene_leak",
  SkippedVerification: "skipped_verification",
  OverEngineered: "over_engineered",
  LoopStall: "loop_stall",
  WrongScope: "wrong_scope",
  UiRegression: "ui_regression",
} as const;

export type ModelFuckupKind = (typeof ModelFuckupKind)[keyof typeof ModelFuckupKind];

export const MODEL_FUCKUP_KINDS: readonly ModelFuckupKind[] = [
  ModelFuckupKind.HallucinatedApi,
  ModelFuckupKind.MissedSpec,
  ModelFuckupKind.BrokeUnrelatedTest,
  ModelFuckupKind.PublicHygieneLeak,
  ModelFuckupKind.SkippedVerification,
  ModelFuckupKind.OverEngineered,
  ModelFuckupKind.LoopStall,
  ModelFuckupKind.WrongScope,
  ModelFuckupKind.UiRegression,
];

export const ModelFuckupSeverity = {
  Low: "low",
  Medium: "medium",
  High: "high",
  Critical: "critical",
} as const;

export type ModelFuckupSeverity = (typeof ModelFuckupSeverity)[keyof typeof ModelFuckupSeverity];

export const MODEL_FUCKUP_SEVERITIES: readonly ModelFuckupSeverity[] = [
  ModelFuckupSeverity.Low,
  ModelFuckupSeverity.Medium,
  ModelFuckupSeverity.High,
  ModelFuckupSeverity.Critical,
];

export type RubricScore = 1 | 2 | 3 | 4 | 5;

export interface CiFailureRecord {
  workflow: string;
  job: string;
  category: CiFailureCategory;
  recovered_in_bounces: number;
  note: string | null;
}

export interface ModelFuckupRecord {
  kind: ModelFuckupKind;
  severity: ModelFuckupSeverity;
  note: string | null;
}

/** A builder's reasoning effort (`feedbackkit-runner spawn --effort`). */
export const BUILDER_EFFORTS = ["low", "medium", "high", "xhigh"] as const;
export type BuilderEffort = (typeof BUILDER_EFFORTS)[number];

export interface BuilderRunEvalInput {
  chat_id: string;
  run_id: string;
  app: string;
  repo: string;
  requested_agent: string | null;
  requested_model: string | null;
  actual_agent: string;
  actual_model: string;
  /** The effort the spawn asked for; null when it named none. */
  requested_effort: BuilderEffort | null;
  /** The effort the builder's command line carried; null when it ran at the agent's default. */
  actual_effort: BuilderEffort | null;
  overridden_by_agent: boolean;
  override_reason: string | null;
  outcome: BuilderEvalOutcome;
  lead_time_seconds: number | null;
  first_pass_ci: boolean;
  bounce_count: number;
  ci_failures: CiFailureRecord[];
  model_fuckups: ModelFuckupRecord[];
  code_quality: RubricScore;
  spec_fit: RubricScore;
  proof_quality: RubricScore;
  shipped_refs: string[];
  reviewer_notes: string | null;
}

export interface BuilderRunEval extends BuilderRunEvalInput {
  created_at: number;
  updated_at: number;
}

export interface EvalFilter {
  agent: string | null;
  model: string | null;
  app: string | null;
  outcome: BuilderEvalOutcome | null;
  limit: number;
}

export interface ModelPairSummary {
  actual_agent: string;
  actual_model: string;
  runs: number;
  shipped_count: number;
  blocked_count: number;
  abandoned_count: number;
  shipped_rate_pct: number;
  first_pass_ci_count: number;
  first_pass_ci_pct: number;
  avg_bounces: number;
  avg_code_quality: number;
  avg_spec_fit: number;
  avg_proof_quality: number;
  lead_time_p50_seconds: number | null;
  override_count: number;
  override_rate_pct: number;
  ci_failure_count: number;
  fuckup_count: number;
  critical_fuckup_count: number;
}

export interface CiFailureBreakdownRow {
  workflow: string;
  category: CiFailureCategory;
  count: number;
  avg_recovery_bounces: number;
  models: Array<{ label: string; count: number }>;
}

export interface ModelFuckupBreakdownRow {
  actual_agent: string;
  actual_model: string;
  total: number;
  by_kind: Record<ModelFuckupKind, number>;
  by_severity: Record<ModelFuckupSeverity, number>;
}

export interface EvalSummary {
  totals: {
    runs: number;
    shipped_count: number;
    blocked_count: number;
    abandoned_count: number;
    shipped_rate_pct: number;
    first_pass_ci_pct: number;
    avg_bounces: number;
    avg_code_quality: number | null;
    avg_spec_fit: number | null;
    avg_proof_quality: number | null;
    lead_time_p50_seconds: number | null;
    override_rate_pct: number;
    ci_failure_count: number;
    fuckup_count: number;
  };
  by_model: ModelPairSummary[];
  ci_failures: CiFailureBreakdownRow[];
  model_fuckups: {
    by_model: ModelFuckupBreakdownRow[];
    by_kind: Record<ModelFuckupKind, number>;
    by_severity: Record<ModelFuckupSeverity, number>;
  };
  facets: {
    agents: Array<{ value: string; count: number }>;
    models: Array<{ value: string; count: number }>;
    apps: Array<{ value: string; count: number }>;
    outcomes: Array<{ value: BuilderEvalOutcome; count: number }>;
  };
}

export type EvalParseResult<T> = { ok: true; value: T } | { ok: false; errors: string[] };
