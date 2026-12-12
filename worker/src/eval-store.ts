import { aggregateBuilderRunEvals } from "./eval-aggregate.ts";
import type {
  BuilderEffort,
  BuilderEvalOutcome,
  BuilderRunEval,
  BuilderRunEvalInput,
  CiFailureRecord,
  EvalFilter,
  EvalSummary,
  ModelFuckupRecord,
  RubricScore,
} from "./eval-domain.ts";
import { parseBuilderRunEvalInput, parseEvalFilter } from "./eval-parser.ts";
import type { FeatureKitEnv } from "./featurekit.ts";

interface BuilderRunEvalRow {
  run_id: string;
  chat_id: string;
  app: string;
  repo: string;
  requested_agent: string | null;
  requested_model: string | null;
  actual_agent: string;
  actual_model: string;
  requested_effort: BuilderEffort | null;
  actual_effort: BuilderEffort | null;
  overridden_by_agent: number;
  override_reason: string | null;
  outcome: BuilderEvalOutcome;
  lead_time_seconds: number | null;
  first_pass_ci: number;
  bounce_count: number;
  ci_failures_json: string;
  model_fuckups_json: string;
  code_quality: RubricScore;
  spec_fit: RubricScore;
  proof_quality: RubricScore;
  shipped_refs_json: string;
  reviewer_notes: string | null;
  created_at: number;
  updated_at: number;
}

export interface EvalQueryResponse {
  now_ms: number;
  filters: EvalFilter;
  summary: EvalSummary;
  evals: BuilderRunEval[];
}

function parseStoredJsonArray<T>(raw: string): T[] {
  try {
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? (parsed as T[]) : [];
  } catch {
    return [];
  }
}

function rowToEval(row: BuilderRunEvalRow): BuilderRunEval {
  return {
    run_id: row.run_id,
    chat_id: row.chat_id,
    app: row.app,
    repo: row.repo,
    requested_agent: row.requested_agent,
    requested_model: row.requested_model,
    actual_agent: row.actual_agent,
    actual_model: row.actual_model,
    requested_effort: row.requested_effort ?? null,
    actual_effort: row.actual_effort ?? null,
    overridden_by_agent: row.overridden_by_agent === 1,
    override_reason: row.override_reason,
    outcome: row.outcome,
    lead_time_seconds: row.lead_time_seconds,
    first_pass_ci: row.first_pass_ci === 1,
    bounce_count: row.bounce_count,
    ci_failures: parseStoredJsonArray<CiFailureRecord>(row.ci_failures_json),
    model_fuckups: parseStoredJsonArray<ModelFuckupRecord>(row.model_fuckups_json),
    code_quality: row.code_quality,
    spec_fit: row.spec_fit,
    proof_quality: row.proof_quality,
    shipped_refs: parseStoredJsonArray<string>(row.shipped_refs_json),
    reviewer_notes: row.reviewer_notes,
    created_at: row.created_at,
    updated_at: row.updated_at,
  };
}

/** Inserts or updates a validated `BuilderRunEval` keyed by `run_id`. */
export async function upsertBuilderRunEval(
  db: D1Database,
  input: BuilderRunEvalInput,
  nowMs: number,
): Promise<BuilderRunEval> {
  await db
    .prepare(
      "INSERT INTO builder_run_evals (" +
        "run_id, chat_id, app, repo, requested_agent, requested_model, actual_agent, actual_model," +
        " overridden_by_agent, override_reason, outcome, lead_time_seconds, first_pass_ci, bounce_count," +
        " ci_failures_json, model_fuckups_json, code_quality, spec_fit, proof_quality," +
        " shipped_refs_json, reviewer_notes, requested_effort, actual_effort, created_at, updated_at" +
        ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)" +
        " ON CONFLICT (run_id) DO UPDATE SET" +
        " chat_id = excluded.chat_id," +
        " app = excluded.app," +
        " repo = excluded.repo," +
        " requested_agent = excluded.requested_agent," +
        " requested_model = excluded.requested_model," +
        " actual_agent = excluded.actual_agent," +
        " actual_model = excluded.actual_model," +
        " overridden_by_agent = excluded.overridden_by_agent," +
        " override_reason = excluded.override_reason," +
        " outcome = excluded.outcome," +
        " lead_time_seconds = excluded.lead_time_seconds," +
        " first_pass_ci = excluded.first_pass_ci," +
        " bounce_count = excluded.bounce_count," +
        " ci_failures_json = excluded.ci_failures_json," +
        " model_fuckups_json = excluded.model_fuckups_json," +
        " code_quality = excluded.code_quality," +
        " spec_fit = excluded.spec_fit," +
        " proof_quality = excluded.proof_quality," +
        " shipped_refs_json = excluded.shipped_refs_json," +
        " reviewer_notes = excluded.reviewer_notes," +
        " requested_effort = excluded.requested_effort," +
        " actual_effort = excluded.actual_effort," +
        " updated_at = excluded.updated_at",
    )
    .bind(
      input.run_id,
      input.chat_id,
      input.app,
      input.repo,
      input.requested_agent,
      input.requested_model,
      input.actual_agent,
      input.actual_model,
      input.overridden_by_agent ? 1 : 0,
      input.override_reason,
      input.outcome,
      input.lead_time_seconds,
      input.first_pass_ci ? 1 : 0,
      input.bounce_count,
      JSON.stringify(input.ci_failures),
      JSON.stringify(input.model_fuckups),
      input.code_quality,
      input.spec_fit,
      input.proof_quality,
      JSON.stringify(input.shipped_refs),
      input.reviewer_notes,
      input.requested_effort,
      input.actual_effort,
      nowMs,
      nowMs,
    )
    .run();

  const stored = await db
    .prepare("SELECT * FROM builder_run_evals WHERE run_id = ?")
    .bind(input.run_id)
    .first<BuilderRunEvalRow>();
  if (!stored) {
    throw new Error("EVAL_UPSERT_MISSING_ROW: stored builder_run_eval row could not be reloaded");
  }
  return rowToEval(stored);
}

/** Queries filtered builder run evaluations and computes summary aggregates plus global filter facets. */
export async function queryBuilderRunEvals(
  db: D1Database,
  filter: EvalFilter,
  nowMs: number,
): Promise<EvalQueryResponse> {
  const { results } = await db
    .prepare(
      "SELECT * FROM builder_run_evals WHERE NOT EXISTS (SELECT 1 FROM chats WHERE id = chat_id AND deleted_at IS NOT NULL) ORDER BY created_at DESC, run_id DESC",
    )
    .all<BuilderRunEvalRow>();
  const all = (results ?? []).map(rowToEval);
  const matched = all.filter((item) => {
    if (filter.agent && item.actual_agent !== filter.agent) {
      return false;
    }
    if (filter.model && item.actual_model !== filter.model) {
      return false;
    }
    if (filter.app && item.app !== filter.app) {
      return false;
    }
    if (filter.outcome && item.outcome !== filter.outcome) {
      return false;
    }
    return true;
  });
  const summary = aggregateBuilderRunEvals(matched, all);
  return {
    now_ms: nowMs,
    filters: filter,
    summary,
    evals: matched.slice(0, filter.limit),
  };
}

/** Handles authenticated `POST /evals` requests with strict schema validation. */
export async function postEvalResponse(request: Request, env: FeatureKitEnv, nowMs: number): Promise<Response> {
  let raw: unknown;
  try {
    raw = await request.json();
  } catch {
    return Response.json({ error: "Invalid JSON body." }, { status: 400 });
  }
  const parsed = parseBuilderRunEvalInput(raw);
  if (!parsed.ok) {
    return Response.json({ error: "Invalid builder run evaluation payload.", details: parsed.errors }, { status: 400 });
  }
  const saved = await upsertBuilderRunEval(env.DB, parsed.value, nowMs);
  return Response.json({ ok: true, eval: saved }, { status: 200, headers: { "Cache-Control": "no-store" } });
}

/** Handles authenticated `GET /evals` requests with optional model, agent, app, and outcome filters. */
export async function getEvalsResponse(request: Request, env: FeatureKitEnv, nowMs: number): Promise<Response> {
  const url = new URL(request.url);
  const parsedFilter = parseEvalFilter(url.searchParams);
  if (!parsedFilter.ok) {
    return Response.json({ error: "Invalid query parameters.", details: parsedFilter.errors }, { status: 400 });
  }
  const payload = await queryBuilderRunEvals(env.DB, parsedFilter.value, nowMs);
  return Response.json(payload, { status: 200, headers: { "Cache-Control": "no-store" } });
}
