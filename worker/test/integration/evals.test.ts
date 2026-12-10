import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { BuilderEvalOutcome, CiFailureCategory, ModelFuckupKind, ModelFuckupSeverity } from "../../src/eval-domain.ts";
import { type FeatureKitEnv, serveFeatureKit } from "../../src/featurekit.ts";
import { memoryBucket, memoryD1 } from "./d1.ts";

const APPS = JSON.stringify({
  notes: { repo: "acme/notes", owners: ["octocat"], builders: ["hubot"], issues: true },
  tasks: { repo: "acme/tasks", owners: ["octocat"], echo: true },
});

function makeEnv(): FeatureKitEnv {
  return {
    FEEDBACK: memoryBucket(),
    DB: memoryD1(),
    APPS,
    CALLER_TOKEN: "caller",
    RUNNER_TOKEN: "runner",
    ADMIN_TOKEN: "admin",
  };
}

function fromApp(e: FeatureKitEnv, path: string, login: string, body?: unknown, app = "notes", method?: string) {
  return serveFeatureKit(
    new Request(`https://kit.example${path}`, {
      method: method ?? (body === undefined ? "GET" : "POST"),
      headers: { Authorization: "Bearer caller", "X-FeedbackKit-App": app, "X-FeedbackKit-Login": login },
      body: body === undefined ? undefined : JSON.stringify(body),
    }),
    e,
  );
}

function fromRunner(e: FeatureKitEnv, path: string, init: { method?: string; body?: BodyInit } = {}) {
  return serveFeatureKit(
    new Request(`https://kit.example${path}`, {
      method: init.method ?? "POST",
      headers: { Authorization: "Bearer runner", "Content-Type": "application/json" },
      body: init.body,
    }),
    e,
  );
}

test("POST /evals, GET /evals, and GET /models enforce auth, validate schemas, aggregate metrics, and render SSR HTML", async () => {
  const e = makeEnv();

  const unauthPost = await serveFeatureKit(new Request("https://kit.example/evals", { method: "POST", body: "{}" }), e);
  assert.equal(unauthPost.status, 401);

  const unauthGet = await serveFeatureKit(new Request("https://kit.example/evals"), e);
  assert.equal(unauthGet.status, 401);

  const unauthHtmlRes = await serveFeatureKit(new Request("https://kit.example/models"), e);
  assert.equal(unauthHtmlRes.status, 200);
  const unauthHtml = await unauthHtmlRes.text();
  assert.match(unauthHtml, /Sign in required for model evaluations/);
  assert.doesNotMatch(unauthHtml, /claude-opus-4-6/);

  const invalidRes = await fromRunner(e, "/evals", {
    body: JSON.stringify({
      chat_id: "fb_0123456789abcdef",
      run_id: "run_bad",
      app: "notes",
      repo: "acme/notes",
      actual_agent: "claude",
      actual_model: "claude-opus-4-6",
      overridden_by_agent: false,
      outcome: "not_a_real_outcome",
      first_pass_ci: true,
      bounce_count: 0,
      code_quality: 7,
      spec_fit: 5,
      proof_quality: 5,
    }),
  });
  assert.equal(invalidRes.status, 400);
  const invalidBody = (await invalidRes.json()) as { error: string; details: string[] };
  assert.ok(invalidBody.details.length >= 2);

  const post1 = await fromRunner(e, "/evals", {
    body: JSON.stringify({
      chat_id: "fb_0123456789abcdef",
      run_id: "fb_0123456789abcdef_v1",
      app: "notes",
      repo: "acme/notes",
      requested_agent: "claude",
      requested_model: "claude-sonnet-4-6",
      actual_agent: "claude",
      actual_model: "claude-opus-4-6",
      overridden_by_agent: true,
      override_reason: "Multi-layer schema and UI task",
      outcome: BuilderEvalOutcome.Shipped,
      lead_time_seconds: 840,
      first_pass_ci: true,
      bounce_count: 0,
      ci_failures: [],
      model_fuckups: [],
      code_quality: 5,
      spec_fit: 5,
      proof_quality: 5,
      shipped_refs: ["acme/notes@abcdef1"],
      reviewer_notes: "Zero bounces, verified live.",
    }),
  });
  assert.equal(post1.status, 200);

  const post2 = await fromRunner(e, "/evals", {
    body: JSON.stringify({
      chat_id: "fb_fedcba9876543210",
      run_id: "fb_fedcba9876543210_v1",
      app: "tasks",
      repo: "acme/tasks",
      requested_agent: null,
      requested_model: null,
      actual_agent: "codex",
      actual_model: "gpt-5-codex",
      overridden_by_agent: false,
      override_reason: null,
      outcome: BuilderEvalOutcome.Blocked,
      lead_time_seconds: 1500,
      first_pass_ci: false,
      bounce_count: 2,
      ci_failures: [
        {
          workflow: "lint-kit",
          job: "check",
          category: CiFailureCategory.Lint,
          recovered_in_bounces: 1,
          note: "Unused import",
        },
      ],
      model_fuckups: [
        {
          kind: ModelFuckupKind.SkippedVerification,
          severity: ModelFuckupSeverity.High,
          note: "Did not run lint locally",
        },
      ],
      code_quality: 3,
      spec_fit: 4,
      proof_quality: 2,
      shipped_refs: [],
      reviewer_notes: "Needs full CI verification.",
    }),
  });
  assert.equal(post2.status, 200);

  // Idempotent upsert updates the same run_id in place without duplicating rows.
  const upsert1 = await fromRunner(e, "/evals", {
    body: JSON.stringify({
      chat_id: "fb_0123456789abcdef",
      run_id: "fb_0123456789abcdef_v1",
      app: "notes",
      repo: "acme/notes",
      requested_agent: "claude",
      requested_model: "claude-sonnet-4-6",
      actual_agent: "claude",
      actual_model: "claude-opus-4-6",
      overridden_by_agent: true,
      override_reason: "Multi-layer schema and UI task",
      outcome: BuilderEvalOutcome.Shipped,
      lead_time_seconds: 810,
      first_pass_ci: true,
      bounce_count: 0,
      ci_failures: [],
      model_fuckups: [],
      code_quality: 5,
      spec_fit: 5,
      proof_quality: 4,
      shipped_refs: ["acme/notes@abcdef1"],
      reviewer_notes: "Updated after follow-up review.",
    }),
  });
  assert.equal(upsert1.status, 200);

  const allRes = await fromRunner(e, "/evals", { method: "GET" });
  assert.equal(allRes.status, 200);
  const allBody = (await allRes.json()) as {
    summary: { totals: { runs: number; first_pass_ci_pct: number }; by_model: Array<{ actual_model: string }> };
    evals: Array<{ run_id: string; proof_quality: number }>;
  };
  assert.equal(allBody.summary.totals.runs, 2);
  assert.equal(allBody.summary.totals.first_pass_ci_pct, 50);
  assert.equal(allBody.summary.by_model.length, 2);
  assert.equal(allBody.evals.find((r) => r.run_id === "fb_0123456789abcdef_v1")?.proof_quality, 4);

  const filteredRes = await fromRunner(e, "/evals?agent=claude&outcome=shipped", { method: "GET" });
  assert.equal(filteredRes.status, 200);
  const filteredBody = (await filteredRes.json()) as {
    summary: { totals: { runs: number } };
    evals: Array<{ actual_model: string }>;
  };
  assert.equal(filteredBody.summary.totals.runs, 1);
  assert.equal(filteredBody.evals[0].actual_model, "claude-opus-4-6");

  const ssrRes = await fromRunner(e, "/models", { method: "GET" });
  assert.equal(ssrRes.status, 200);
  const ssrHtml = await ssrRes.text();
  assert.match(ssrHtml, /claude-opus-4-6/);
  assert.match(ssrHtml, /gpt-5-codex/);
  assert.match(ssrHtml, /lint-kit/);
  assert.match(ssrHtml, /Skipped verification/);
  assert.match(ssrHtml, /href="\/metrics"/);
  assert.match(ssrHtml, /href="\/changelog"/);

  const metricsHtml = await (await serveFeatureKit(new Request("https://kit.example/metrics"), e)).text();
  assert.match(metricsHtml, /href="\/models"/);
  const changelogHtml = await (await serveFeatureKit(new Request("https://kit.example/changelog"), e)).text();
  assert.match(changelogHtml, /href="\/models"/);
});

test("preferredModel and preferredAgent persist across chat creation, replies, runner poll/claim, and deleteChat cleanup", async () => {
  const e = makeEnv();

  const badCreate = await fromApp(e, "/feedback", "octocat", {
    text: "Invalid model string",
    preferredModel: "bad model with spaces",
  });
  assert.equal(badCreate.status, 400);

  const created = (await (
    await fromApp(
      e,
      "/feedback",
      "octocat",
      {
        text: "Add keyboard shortcuts",
        preferredAgent: "Claude",
        preferredModel: "claude-opus-4-6",
      },
      "tasks",
    )
  ).json()) as { id: string; preferredAgent?: string; preferredModel?: string };

  assert.equal(created.preferredAgent, "claude");
  assert.equal(created.preferredModel, "claude-opus-4-6");

  const listed = (await (await fromApp(e, "/feedback", "octocat", undefined, "tasks")).json()) as {
    threads: Array<{ id: string; preferredAgent?: string; preferredModel?: string }>;
  };
  assert.equal(listed.threads[0].preferredAgent, "claude");
  assert.equal(listed.threads[0].preferredModel, "claude-opus-4-6");

  const polled = (await (await fromRunner(e, "/runner/poll", { body: JSON.stringify({ orca: true }) })).json()) as {
    work: Array<{ chat: string; message: string; preferred_agent?: string; preferred_model?: string }>;
  };
  assert.equal(polled.work.length, 1);
  assert.equal(polled.work[0].preferred_agent, "claude");
  assert.equal(polled.work[0].preferred_model, "claude-opus-4-6");

  const claimed = (await (
    await fromRunner(e, "/runner/claim", {
      body: JSON.stringify({ app: "tasks", login: "octocat", chat: created.id, message: polled.work[0].message }),
    })
  ).json()) as { ok: boolean; preferred_agent?: string; preferred_model?: string };
  assert.equal(claimed.ok, true);
  assert.equal(claimed.preferred_agent, "claude");
  assert.equal(claimed.preferred_model, "claude-opus-4-6");

  // Reply switches the preference to a different model and persists it on the chat.
  const replied = (await (
    await fromApp(
      e,
      `/feedback/${created.id}`,
      "octocat",
      {
        text: "Actually switch to Codex for the refactor",
        preferredAgent: "codex",
        preferredModel: "gpt-5-codex",
      },
      "tasks",
    )
  ).json()) as { preferredAgent?: string; preferredModel?: string };
  assert.equal(replied.preferredAgent, "codex");
  assert.equal(replied.preferredModel, "gpt-5-codex");

  // Record an eval tied to this echo-app chat and verify DELETE /feedback/:id removes it cleanly.
  const evalRes = await fromRunner(e, "/evals", {
    body: JSON.stringify({
      chat_id: created.id,
      run_id: `${created.id}_echo`,
      app: "tasks",
      repo: "acme/tasks",
      actual_agent: "codex",
      actual_model: "gpt-5-codex",
      overridden_by_agent: false,
      outcome: BuilderEvalOutcome.Shipped,
      first_pass_ci: true,
      bounce_count: 0,
      code_quality: 5,
      spec_fit: 5,
      proof_quality: 5,
    }),
  });
  assert.equal(evalRes.status, 200);

  const delRes = await fromApp(e, `/feedback/${created.id}`, "octocat", undefined, "tasks", "DELETE");
  assert.equal(delRes.status, 200);

  const afterDel = (await (await fromRunner(e, "/evals", { method: "GET" })).json()) as {
    evals: Array<{ chat_id: string }>;
  };
  assert.equal(afterDel.evals.length, 0);
});

test("migration 0010 upgrades pre-0010 D1 schema cleanly without breaking existing chats", async () => {
  const db = memoryD1("0010");
  await db
    .prepare(
      "INSERT INTO chats (id, app, login, kind, title, created_at) VALUES ('fb_00000000000000aa', 'notes', 'octocat', 'agent', 'Legacy chat', 1700000000000)",
    )
    .run();
  const sql = readFileSync(
    new URL("../../migrations/0010_builder_evals_and_model_preference.sql", import.meta.url),
    "utf8",
  );
  db.sqlite.exec(sql);

  const chat = await db
    .prepare("SELECT id, preferred_agent, preferred_model FROM chats WHERE id = 'fb_00000000000000aa'")
    .first<{ id: string; preferred_agent: string | null; preferred_model: string | null }>();
  assert.deepEqual(chat, { id: "fb_00000000000000aa", preferred_agent: null, preferred_model: null });
});

test("an eval keeps the builder's requested and actual effort; migration 0012 adds them as null", async () => {
  const e = makeEnv();
  const body = {
    chat_id: "fb_0123456789abcdef",
    run_id: "fb_0123456789abcdef_effort",
    app: "notes",
    repo: "acme/notes",
    requested_agent: null,
    requested_model: null,
    actual_agent: "codex",
    actual_model: "gpt-5.5",
    requested_effort: "xhigh",
    actual_effort: "xhigh",
    overridden_by_agent: false,
    override_reason: null,
    outcome: BuilderEvalOutcome.Shipped,
    lead_time_seconds: 60,
    first_pass_ci: true,
    bounce_count: 0,
    ci_failures: [],
    model_fuckups: [],
    code_quality: 4,
    spec_fit: 4,
    proof_quality: 4,
    shipped_refs: [],
    reviewer_notes: null,
  };
  assert.equal((await fromRunner(e, "/evals", { body: JSON.stringify(body) })).status, 200);
  const listed = (await (await fromRunner(e, "/evals", { method: "GET" })).json()) as {
    evals: Array<{ run_id: string; requested_effort: string | null; actual_effort: string | null }>;
  };
  const kept = listed.evals.find((one) => one.run_id === body.run_id)!;
  assert.equal(kept.requested_effort, "xhigh");
  assert.equal(kept.actual_effort, "xhigh");

  const db = memoryD1("0012");
  db.sqlite.exec(
    "INSERT INTO builder_run_evals (run_id, chat_id, app, repo, actual_agent, actual_model, outcome, code_quality," +
      " spec_fit, proof_quality, created_at, updated_at) VALUES ('r_old', 'fb_0123456789abcdef', 'notes', 'acme/notes'," +
      " 'claude', 'm', 'shipped', 3, 3, 3, 1, 1)",
  );
  db.sqlite.exec(readFileSync(new URL("../../migrations/0012_builder_effort.sql", import.meta.url), "utf8"));
  assert.deepEqual(
    { ...(db.sqlite.prepare("SELECT requested_effort, actual_effort FROM builder_run_evals").get() as object) },
    { requested_effort: null, actual_effort: null },
  );
  assert.throws(() => db.sqlite.exec("UPDATE builder_run_evals SET actual_effort = 'max'"));
});
