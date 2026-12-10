import assert from "node:assert/strict";
import { test } from "node:test";
import { aggregateBuilderRunEvals } from "../../src/eval-aggregate.ts";
import {
  BUILDER_EFFORTS,
  BuilderEvalOutcome,
  type BuilderRunEval,
  CiFailureCategory,
  ModelFuckupKind,
  ModelFuckupSeverity,
} from "../../src/eval-domain.ts";
import { parseBuilderRunEvalInput, parseEvalFilter } from "../../src/eval-parser.ts";
import { parseFeedbackInput } from "../../src/feedback.ts";
import { renderModelsDashboardHtml } from "../../src/models-dashboard.ts";

function validPayload(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    chat_id: "fb_0123456789abcdef",
    run_id: "fb_0123456789abcdef_run1",
    app: "notes",
    repo: "acme/notes",
    requested_agent: "claude",
    requested_model: "claude-sonnet-4-6",
    actual_agent: "claude",
    actual_model: "claude-sonnet-4-6",
    overridden_by_agent: false,
    override_reason: null,
    outcome: BuilderEvalOutcome.Shipped,
    lead_time_seconds: 900,
    first_pass_ci: true,
    bounce_count: 0,
    ci_failures: [],
    model_fuckups: [],
    code_quality: 5,
    spec_fit: 4,
    proof_quality: 5,
    shipped_refs: ["acme/notes@1234567"],
    reviewer_notes: "Clean implementation with full tests.",
    ...overrides,
  };
}

test("parseBuilderRunEvalInput validates complete typed payload and normalizes agent casing", () => {
  const parsed = parseBuilderRunEvalInput(
    validPayload({
      requested_agent: "Claude",
      actual_agent: "Claude",
      overridden_by_agent: true,
      override_reason: "Escalated for multi-platform UI test fix",
      first_pass_ci: false,
      bounce_count: 2,
      ci_failures: [
        {
          workflow: "test-ui-kit",
          job: "ios",
          category: CiFailureCategory.Ui,
          recovered_in_bounces: 1,
          note: "Snapshot frame mismatch",
        },
      ],
      model_fuckups: [
        {
          kind: ModelFuckupKind.UiRegression,
          severity: ModelFuckupSeverity.Medium,
          note: "Clipped chip at AX3",
        },
      ],
    }),
  );

  assert.equal(parsed.ok, true);
  if (!parsed.ok) {
    return;
  }
  assert.equal(parsed.value.requested_agent, "claude");
  assert.equal(parsed.value.actual_agent, "claude");
  assert.equal(parsed.value.overridden_by_agent, true);
  assert.equal(parsed.value.override_reason, "Escalated for multi-platform UI test fix");
  assert.equal(parsed.value.ci_failures.length, 1);
  assert.equal(parsed.value.ci_failures[0].category, CiFailureCategory.Ui);
  assert.equal(parsed.value.model_fuckups.length, 1);
  assert.equal(parsed.value.model_fuckups[0].kind, ModelFuckupKind.UiRegression);
  assert.equal(parsed.value.model_fuckups[0].severity, ModelFuckupSeverity.Medium);
});

test("parseBuilderRunEvalInput rejects invalid enums, rubric bounds, and illegal override states", () => {
  const badOutcome = parseBuilderRunEvalInput(validPayload({ outcome: "merged" }));
  assert.equal(badOutcome.ok, false);

  const badScoreLow = parseBuilderRunEvalInput(validPayload({ code_quality: 0 }));
  assert.equal(badScoreLow.ok, false);

  const badScoreHigh = parseBuilderRunEvalInput(validPayload({ spec_fit: 6 }));
  assert.equal(badScoreHigh.ok, false);

  const badScoreFloat = parseBuilderRunEvalInput(validPayload({ proof_quality: 4.5 }));
  assert.equal(badScoreFloat.ok, false);

  const missingOverrideReason = parseBuilderRunEvalInput(
    validPayload({ overridden_by_agent: true, override_reason: null }),
  );
  assert.equal(missingOverrideReason.ok, false);

  const unexpectedOverrideReason = parseBuilderRunEvalInput(
    validPayload({ overridden_by_agent: false, override_reason: "Should fail" }),
  );
  assert.equal(unexpectedOverrideReason.ok, false);

  const badCiCategory = parseBuilderRunEvalInput(
    validPayload({
      ci_failures: [{ workflow: "ci", job: "test", category: "flake", recovered_in_bounces: 1 }],
    }),
  );
  assert.equal(badCiCategory.ok, false);

  const badFuckupKind = parseBuilderRunEvalInput(
    validPayload({
      model_fuckups: [{ kind: "invented_kind", severity: ModelFuckupSeverity.High }],
    }),
  );
  assert.equal(badFuckupKind.ok, false);

  const badFuckupSeverity = parseBuilderRunEvalInput(
    validPayload({
      model_fuckups: [{ kind: ModelFuckupKind.MissedSpec, severity: "urgent" }],
    }),
  );
  assert.equal(badFuckupSeverity.ok, false);
});

test("parseEvalFilter validates filters and rejects unknown outcome values", () => {
  const valid = parseEvalFilter(
    new URLSearchParams("agent=Claude&model=claude-opus-4-6&app=notes&outcome=shipped&limit=25"),
  );
  assert.equal(valid.ok, true);
  if (valid.ok) {
    assert.deepEqual(valid.value, {
      agent: "claude",
      model: "claude-opus-4-6",
      app: "notes",
      outcome: BuilderEvalOutcome.Shipped,
      limit: 25,
    });
  }

  const bad = parseEvalFilter(new URLSearchParams("outcome=invalid"));
  assert.equal(bad.ok, false);

  const badLimit = parseEvalFilter(new URLSearchParams("limit=9999"));
  assert.equal(badLimit.ok, false);
});

test("parseFeedbackInput validates preferredAgent and preferredModel while distinguishing omitted, null, and invalid", () => {
  const omitted = parseFeedbackInput({ text: "Fix spacing" });
  assert.ok(omitted);
  assert.equal("preferredAgent" in omitted, false);
  assert.equal("preferredModel" in omitted, false);

  const cleared = parseFeedbackInput({ text: "Use auto", preferredAgent: null, preferredModel: null });
  assert.ok(cleared);
  assert.equal(cleared.preferredAgent, null);
  assert.equal(cleared.preferredModel, null);

  const set = parseFeedbackInput({
    text: "Use opus",
    preferredAgent: "Claude",
    preferredModel: "claude-opus-4-6",
  });
  assert.ok(set);
  assert.equal(set.preferredAgent, "claude");
  assert.equal(set.preferredModel, "claude-opus-4-6");

  assert.equal(parseFeedbackInput({ text: "Empty model", preferredModel: "   " }), null);
  assert.equal(parseFeedbackInput({ text: "Bad chars", preferredModel: "bad model with spaces" }), null);
  assert.equal(parseFeedbackInput({ text: "Non-string", preferredAgent: 42 }), null);
});

test("aggregateBuilderRunEvals computes head-to-head model stats, CI breakdown, and fuckup taxonomy", () => {
  const now = Date.UTC(2026, 11, 6, 10, 0, 0);
  const runs: BuilderRunEval[] = [
    {
      chat_id: "fb_0000000000000001",
      run_id: "run_1",
      app: "notes",
      repo: "acme/notes",
      requested_agent: "claude",
      requested_model: "claude-opus-4-6",
      actual_agent: "claude",
      actual_model: "claude-opus-4-6",
      overridden_by_agent: false,
      override_reason: null,
      outcome: BuilderEvalOutcome.Shipped,
      lead_time_seconds: 600,
      first_pass_ci: true,
      bounce_count: 0,
      ci_failures: [],
      model_fuckups: [],
      code_quality: 5,
      spec_fit: 5,
      proof_quality: 5,
      shipped_refs: ["acme/notes@1111111"],
      reviewer_notes: "Clean pass",
      created_at: now - 3000,
      updated_at: now - 3000,
    },
    {
      chat_id: "fb_0000000000000002",
      run_id: "run_2",
      app: "notes",
      repo: "acme/notes",
      requested_agent: "claude",
      requested_model: "claude-sonnet-4-6",
      actual_agent: "claude",
      actual_model: "claude-opus-4-6",
      overridden_by_agent: true,
      override_reason: "Complex migration",
      outcome: BuilderEvalOutcome.Shipped,
      lead_time_seconds: 1200,
      first_pass_ci: false,
      bounce_count: 2,
      ci_failures: [
        {
          workflow: "test-unit-kit",
          job: "unit",
          category: CiFailureCategory.Unit,
          recovered_in_bounces: 1,
          note: "Missing migration guard",
        },
      ],
      model_fuckups: [
        {
          kind: ModelFuckupKind.MissedSpec,
          severity: ModelFuckupSeverity.Medium,
          note: "Missed edge filter",
        },
      ],
      code_quality: 4,
      spec_fit: 4,
      proof_quality: 5,
      shipped_refs: ["acme/notes@2222222"],
      reviewer_notes: "Recovered quickly",
      created_at: now - 2000,
      updated_at: now - 2000,
    },
    {
      chat_id: "fb_0000000000000003",
      run_id: "run_3",
      app: "tasks",
      repo: "acme/tasks",
      requested_agent: null,
      requested_model: null,
      actual_agent: "codex",
      actual_model: "gpt-5-codex",
      overridden_by_agent: false,
      override_reason: null,
      outcome: BuilderEvalOutcome.Blocked,
      lead_time_seconds: 1800,
      first_pass_ci: false,
      bounce_count: 3,
      ci_failures: [
        {
          workflow: "test-unit-kit",
          job: "unit",
          category: CiFailureCategory.Unit,
          recovered_in_bounces: 2,
          note: "Broken fixture",
        },
      ],
      model_fuckups: [
        {
          kind: ModelFuckupKind.HallucinatedApi,
          severity: ModelFuckupSeverity.Critical,
          note: "Invented nonexistent SDK symbol",
        },
      ],
      code_quality: 2,
      spec_fit: 3,
      proof_quality: 2,
      shipped_refs: [],
      reviewer_notes: "Blocked on invalid API usage",
      created_at: now - 1000,
      updated_at: now - 1000,
    },
  ];

  const summary = aggregateBuilderRunEvals(runs);
  assert.equal(summary.totals.runs, 3);
  assert.equal(summary.totals.shipped_count, 2);
  assert.equal(summary.totals.blocked_count, 1);
  assert.equal(summary.totals.first_pass_ci_pct, 33.3);
  assert.equal(summary.totals.lead_time_p50_seconds, 1200);
  assert.equal(summary.totals.override_rate_pct, 33.3);

  assert.equal(summary.by_model.length, 2);
  const opus = summary.by_model[0];
  assert.equal(opus.actual_model, "claude-opus-4-6");
  assert.equal(opus.runs, 2);
  assert.equal(opus.first_pass_ci_pct, 50);
  assert.equal(opus.avg_bounces, 1);
  assert.equal(opus.avg_code_quality, 4.5);
  assert.equal(opus.lead_time_p50_seconds, 900);
  assert.equal(opus.override_rate_pct, 50);

  assert.equal(summary.ci_failures.length, 1);
  assert.equal(summary.ci_failures[0].workflow, "test-unit-kit");
  assert.equal(summary.ci_failures[0].count, 2);
  assert.equal(summary.ci_failures[0].avg_recovery_bounces, 1.5);

  assert.equal(summary.model_fuckups.by_kind[ModelFuckupKind.HallucinatedApi], 1);
  assert.equal(summary.model_fuckups.by_severity[ModelFuckupSeverity.Critical], 1);

  const html = renderModelsDashboardHtml({
    now_ms: now,
    filters: { agent: null, model: null, app: null, outcome: null, limit: 100 },
    summary,
    evals: [
      {
        ...runs[0],
        reviewer_notes: '<script>alert("xss")</script>',
      },
    ],
  });
  assert.match(html, /Head-to-Head Model Quality/);
  assert.match(html, /claude-opus-4-6/);
  assert.match(html, /Hallucinated API/);
  assert.doesNotMatch(html, /<script>alert\("xss"\)<\/script>/);
  assert.match(html, /&lt;script&gt;alert\(&quot;xss&quot;\)&lt;\/script&gt;/);
});

test("parseBuilderRunEvalInput: each effort is optional, one of the four levels, or refused", () => {
  const absent = parseBuilderRunEvalInput(validPayload());
  assert.ok(absent.ok);
  assert.equal(absent.value.requested_effort, null);
  assert.equal(absent.value.actual_effort, null);
  for (const field of ["requested_effort", "actual_effort"] as const) {
    for (const level of BUILDER_EFFORTS) {
      const parsed = parseBuilderRunEvalInput(validPayload({ [field]: level }));
      assert.ok(parsed.ok, `${field}=${level}`);
      assert.equal(parsed.value[field], level);
    }
    assert.ok(parseBuilderRunEvalInput(validPayload({ [field]: null })).ok);
    for (const bad of ["max", "HIGH", "", 3, true]) {
      const parsed = parseBuilderRunEvalInput(validPayload({ [field]: bad }));
      assert.equal(parsed.ok, false, `${field}=${JSON.stringify(bad)} should be refused`);
    }
  }
});
