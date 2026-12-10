import {
  BUILDER_EVAL_OUTCOMES,
  BuilderEvalOutcome,
  BUILDER_EFFORTS,
  type BuilderEffort,
  type BuilderRunEvalInput,
  CI_FAILURE_CATEGORIES,
  type CiFailureCategory,
  type CiFailureRecord,
  type EvalFilter,
  type EvalParseResult,
  MODEL_FUCKUP_KINDS,
  MODEL_FUCKUP_SEVERITIES,
  type ModelFuckupKind,
  type ModelFuckupRecord,
  type ModelFuckupSeverity,
  type RubricScore,
} from "./eval-domain.ts";

const OUTCOME_SET = new Set<string>(BUILDER_EVAL_OUTCOMES);
const CI_CATEGORY_SET = new Set<string>(CI_FAILURE_CATEGORIES);
const FUCKUP_KIND_SET = new Set<string>(MODEL_FUCKUP_KINDS);
const FUCKUP_SEVERITY_SET = new Set<string>(MODEL_FUCKUP_SEVERITIES);

const RUN_OR_CHAT_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{1,99}$/;
const APP_SLUG_RE = /^[a-z][a-z0-9-]{0,39}$/;
const REPO_SLUG_RE = /^[\w.-]+\/[\w.-]+$/;
const AGENT_SLUG_RE = /^[a-z0-9][a-z0-9._-]{0,39}$/i;
const MODEL_SLUG_RE = /^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}$/;

const MAX_CI_FAILURES = 40;
const MAX_FUCKUPS = 40;
const MAX_SHIPPED_REFS = 20;
const MAX_BOUNCES = 50;
const MAX_LEAD_TIME_SECONDS = 365 * 86_400;
const DEFAULT_EVAL_LIMIT = 100;
const MAX_EVAL_LIMIT = 500;

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Validates an optional preferred agent slug (`null` or omitted returns `undefined`; invalid returns `null`). */
export function parsePreferredAgent(value: unknown): string | undefined | null {
  if (value === undefined || value === null) {
    return undefined;
  }
  if (typeof value !== "string") {
    return null;
  }
  const clean = value.trim().toLowerCase();
  return clean.length > 0 && AGENT_SLUG_RE.test(clean) ? clean : null;
}

/** Validates an optional preferred model identifier (`null` or omitted returns `undefined`; invalid returns `null`). */
export function parsePreferredModel(value: unknown): string | undefined | null {
  if (value === undefined || value === null) {
    return undefined;
  }
  if (typeof value !== "string") {
    return null;
  }
  const clean = value.trim();
  return clean.length > 0 && MODEL_SLUG_RE.test(clean) ? clean : null;
}

function parseRequiredPattern(value: unknown, pattern: RegExp, field: string, errors: string[]): string {
  if (typeof value !== "string") {
    errors.push(`${field} must be a non-empty string`);
    return "";
  }
  const clean = value.trim();
  if (!pattern.test(clean)) {
    errors.push(`${field} has invalid format`);
    return "";
  }
  return clean;
}

function parseOptionalText(value: unknown, maxLength: number, field: string, errors: string[]): string | null {
  if (value === undefined || value === null) {
    return null;
  }
  if (typeof value !== "string") {
    errors.push(`${field} must be a string or null`);
    return null;
  }
  const clean = value.replace(/\s+/g, " ").trim();
  if (clean.length === 0) {
    return null;
  }
  if (clean.length > maxLength) {
    errors.push(`${field} exceeds ${maxLength} characters`);
    return null;
  }
  return clean;
}

function parseRubricScore(value: unknown, field: string, errors: string[]): RubricScore {
  if (typeof value !== "number" || !Number.isInteger(value) || value < 1 || value > 5) {
    errors.push(`${field} must be an integer between 1 and 5`);
    return 1;
  }
  return value as RubricScore;
}

function parseOutcome(value: unknown, field: string, errors: string[]): BuilderEvalOutcome {
  if (typeof value !== "string" || !OUTCOME_SET.has(value)) {
    errors.push(`${field} must be one of: ${BUILDER_EVAL_OUTCOMES.join(", ")}`);
    return BuilderEvalOutcome.Blocked;
  }
  return value as BuilderEvalOutcome;
}

function parseCiFailures(value: unknown, errors: string[]): CiFailureRecord[] {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value)) {
    errors.push("ci_failures must be an array");
    return [];
  }
  if (value.length > MAX_CI_FAILURES) {
    errors.push(`ci_failures exceeds ${MAX_CI_FAILURES} entries`);
    return [];
  }
  const parsed: CiFailureRecord[] = [];
  for (let i = 0; i < value.length; i += 1) {
    const item = value[i];
    const prefix = `ci_failures[${i}]`;
    if (!isPlainObject(item)) {
      errors.push(`${prefix} must be an object`);
      continue;
    }
    const workflow = typeof item.workflow === "string" ? item.workflow.trim() : "";
    const job = typeof item.job === "string" ? item.job.trim() : "";
    if (!workflow || workflow.length > 120) {
      errors.push(`${prefix}.workflow must be 1..120 characters`);
    }
    if (!job || job.length > 120) {
      errors.push(`${prefix}.job must be 1..120 characters`);
    }
    if (typeof item.category !== "string" || !CI_CATEGORY_SET.has(item.category)) {
      errors.push(`${prefix}.category must be one of: ${CI_FAILURE_CATEGORIES.join(", ")}`);
    }
    const bounces = item.recovered_in_bounces;
    if (typeof bounces !== "number" || !Number.isInteger(bounces) || bounces < 0 || bounces > MAX_BOUNCES) {
      errors.push(`${prefix}.recovered_in_bounces must be an integer between 0 and ${MAX_BOUNCES}`);
    }
    const note = parseOptionalText(item.note, 400, `${prefix}.note`, errors);
    if (
      workflow &&
      workflow.length <= 120 &&
      job &&
      job.length <= 120 &&
      typeof item.category === "string" &&
      CI_CATEGORY_SET.has(item.category) &&
      typeof bounces === "number" &&
      Number.isInteger(bounces) &&
      bounces >= 0 &&
      bounces <= MAX_BOUNCES
    ) {
      parsed.push({
        workflow,
        job,
        category: item.category as CiFailureCategory,
        recovered_in_bounces: bounces,
        note,
      });
    }
  }
  return parsed;
}

function parseModelFuckups(value: unknown, errors: string[]): ModelFuckupRecord[] {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value)) {
    errors.push("model_fuckups must be an array");
    return [];
  }
  if (value.length > MAX_FUCKUPS) {
    errors.push(`model_fuckups exceeds ${MAX_FUCKUPS} entries`);
    return [];
  }
  const parsed: ModelFuckupRecord[] = [];
  for (let i = 0; i < value.length; i += 1) {
    const item = value[i];
    const prefix = `model_fuckups[${i}]`;
    if (!isPlainObject(item)) {
      errors.push(`${prefix} must be an object`);
      continue;
    }
    if (typeof item.kind !== "string" || !FUCKUP_KIND_SET.has(item.kind)) {
      errors.push(`${prefix}.kind must be one of: ${MODEL_FUCKUP_KINDS.join(", ")}`);
    }
    if (typeof item.severity !== "string" || !FUCKUP_SEVERITY_SET.has(item.severity)) {
      errors.push(`${prefix}.severity must be one of: ${MODEL_FUCKUP_SEVERITIES.join(", ")}`);
    }
    const note = parseOptionalText(item.note, 400, `${prefix}.note`, errors);
    if (
      typeof item.kind === "string" &&
      FUCKUP_KIND_SET.has(item.kind) &&
      typeof item.severity === "string" &&
      FUCKUP_SEVERITY_SET.has(item.severity)
    ) {
      parsed.push({
        kind: item.kind as ModelFuckupKind,
        severity: item.severity as ModelFuckupSeverity,
        note,
      });
    }
  }
  return parsed;
}

function parseShippedRefs(value: unknown, errors: string[]): string[] {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value)) {
    errors.push("shipped_refs must be an array of strings");
    return [];
  }
  if (value.length > MAX_SHIPPED_REFS) {
    errors.push(`shipped_refs exceeds ${MAX_SHIPPED_REFS} entries`);
    return [];
  }
  const refs: string[] = [];
  for (let i = 0; i < value.length; i += 1) {
    const item = value[i];
    if (typeof item !== "string") {
      errors.push(`shipped_refs[${i}] must be a string`);
      continue;
    }
    const clean = item.trim();
    if (!clean || clean.length > 240 || /\s/.test(clean)) {
      errors.push(`shipped_refs[${i}] must be a non-empty token up to 240 chars without whitespace`);
      continue;
    }
    refs.push(clean);
  }
  return refs;
}

/** Strictly parses and validates an incoming `POST /evals` request payload. */
/** An optional effort: absent or null is null; anything else must be one of BUILDER_EFFORTS. */
function parseEffort(value: unknown, field: string, errors: string[]): BuilderEffort | null {
  if (value === undefined || value === null) {
    return null;
  }
  if (typeof value === "string" && (BUILDER_EFFORTS as readonly string[]).includes(value)) {
    return value as BuilderEffort;
  }
  errors.push(`${field} must be one of ${BUILDER_EFFORTS.join(", ")}, or null`);
  return null;
}

export function parseBuilderRunEvalInput(body: unknown): EvalParseResult<BuilderRunEvalInput> {
  if (!isPlainObject(body)) {
    return { ok: false, errors: ["request body must be a JSON object"] };
  }
  const errors: string[] = [];
  const chatId = parseRequiredPattern(body.chat_id, RUN_OR_CHAT_ID_RE, "chat_id", errors);
  const runId = parseRequiredPattern(body.run_id, RUN_OR_CHAT_ID_RE, "run_id", errors);
  const app = parseRequiredPattern(body.app, APP_SLUG_RE, "app", errors);
  const repo = parseRequiredPattern(body.repo, REPO_SLUG_RE, "repo", errors);

  const requestedAgent = parsePreferredAgent(body.requested_agent);
  if (requestedAgent === null) {
    errors.push("requested_agent must be a valid agent slug or null");
  }
  const requestedModel = parsePreferredModel(body.requested_model);
  if (requestedModel === null) {
    errors.push("requested_model must be a valid model identifier or null");
  }

  const actualAgentRaw = parseRequiredPattern(body.actual_agent, AGENT_SLUG_RE, "actual_agent", errors);
  const actualAgent = actualAgentRaw.toLowerCase();
  const actualModel = parseRequiredPattern(body.actual_model, MODEL_SLUG_RE, "actual_model", errors);

  const requestedEffort = parseEffort(body.requested_effort, "requested_effort", errors);
  const actualEffort = parseEffort(body.actual_effort, "actual_effort", errors);

  if (typeof body.overridden_by_agent !== "boolean") {
    errors.push("overridden_by_agent must be a boolean");
  }
  const overriddenByAgent = body.overridden_by_agent === true;
  const overrideReason = parseOptionalText(body.override_reason, 400, "override_reason", errors);
  if (overriddenByAgent && overrideReason === null) {
    errors.push("override_reason is required when overridden_by_agent is true");
  }
  if (!overriddenByAgent && overrideReason !== null) {
    errors.push("override_reason must be omitted or null when overridden_by_agent is false");
  }

  const outcome = parseOutcome(body.outcome, "outcome", errors);

  let leadTimeSeconds: number | null = null;
  if (body.lead_time_seconds !== undefined && body.lead_time_seconds !== null) {
    if (
      typeof body.lead_time_seconds !== "number" ||
      !Number.isInteger(body.lead_time_seconds) ||
      body.lead_time_seconds < 0 ||
      body.lead_time_seconds > MAX_LEAD_TIME_SECONDS
    ) {
      errors.push(`lead_time_seconds must be an integer between 0 and ${MAX_LEAD_TIME_SECONDS}, or null`);
    } else {
      leadTimeSeconds = body.lead_time_seconds;
    }
  }

  if (typeof body.first_pass_ci !== "boolean") {
    errors.push("first_pass_ci must be a boolean");
  }
  const firstPassCi = body.first_pass_ci === true;

  if (
    typeof body.bounce_count !== "number" ||
    !Number.isInteger(body.bounce_count) ||
    body.bounce_count < 0 ||
    body.bounce_count > MAX_BOUNCES
  ) {
    errors.push(`bounce_count must be an integer between 0 and ${MAX_BOUNCES}`);
  }
  const bounceCount = typeof body.bounce_count === "number" ? body.bounce_count : 0;

  const ciFailures = parseCiFailures(body.ci_failures, errors);
  const modelFuckups = parseModelFuckups(body.model_fuckups, errors);
  const codeQuality = parseRubricScore(body.code_quality, "code_quality", errors);
  const specFit = parseRubricScore(body.spec_fit, "spec_fit", errors);
  const proofQuality = parseRubricScore(body.proof_quality, "proof_quality", errors);
  const shippedRefs = parseShippedRefs(body.shipped_refs, errors);
  const reviewerNotes = parseOptionalText(body.reviewer_notes, 2000, "reviewer_notes", errors);

  if (errors.length > 0) {
    return { ok: false, errors };
  }

  return {
    ok: true,
    value: {
      chat_id: chatId,
      run_id: runId,
      app,
      repo,
      requested_agent: requestedAgent ?? null,
      requested_model: requestedModel ?? null,
      actual_agent: actualAgent,
      actual_model: actualModel,
      requested_effort: requestedEffort,
      actual_effort: actualEffort,
      overridden_by_agent: overriddenByAgent,
      override_reason: overrideReason,
      outcome,
      lead_time_seconds: leadTimeSeconds,
      first_pass_ci: firstPassCi,
      bounce_count: bounceCount,
      ci_failures: ciFailures,
      model_fuckups: modelFuckups,
      code_quality: codeQuality,
      spec_fit: specFit,
      proof_quality: proofQuality,
      shipped_refs: shippedRefs,
      reviewer_notes: reviewerNotes,
    },
  };
}

/** Parses and validates `GET /evals` and `GET /models` filter query parameters. */
export function parseEvalFilter(params: URLSearchParams): EvalParseResult<EvalFilter> {
  const errors: string[] = [];
  const rawAgent = params.get("agent")?.trim() ?? "";
  const rawModel = params.get("model")?.trim() ?? "";
  const rawApp = params.get("app")?.trim() ?? "";
  const rawOutcome = params.get("outcome")?.trim() ?? "";
  const rawLimit = params.get("limit")?.trim() ?? "";

  let agent: string | null = null;
  if (rawAgent) {
    if (!AGENT_SLUG_RE.test(rawAgent)) {
      errors.push("agent filter has invalid format");
    } else {
      agent = rawAgent.toLowerCase();
    }
  }

  let model: string | null = null;
  if (rawModel) {
    if (!MODEL_SLUG_RE.test(rawModel)) {
      errors.push("model filter has invalid format");
    } else {
      model = rawModel;
    }
  }

  let app: string | null = null;
  if (rawApp) {
    if (!APP_SLUG_RE.test(rawApp)) {
      errors.push("app filter has invalid format");
    } else {
      app = rawApp;
    }
  }

  let outcome: BuilderEvalOutcome | null = null;
  if (rawOutcome) {
    if (!OUTCOME_SET.has(rawOutcome)) {
      errors.push(`outcome filter must be one of: ${BUILDER_EVAL_OUTCOMES.join(", ")}`);
    } else {
      outcome = rawOutcome as BuilderEvalOutcome;
    }
  }

  let limit = DEFAULT_EVAL_LIMIT;
  if (rawLimit) {
    const parsed = Number(rawLimit);
    if (!Number.isInteger(parsed) || parsed < 1 || parsed > MAX_EVAL_LIMIT) {
      errors.push(`limit must be an integer between 1 and ${MAX_EVAL_LIMIT}`);
    } else {
      limit = parsed;
    }
  }

  if (errors.length > 0) {
    return { ok: false, errors };
  }
  return { ok: true, value: { agent, model, app, outcome, limit } };
}
