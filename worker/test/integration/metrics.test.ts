import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { type FeatureKitEnv, serveFeatureKit } from "../../src/featurekit.ts";
import { memoryBucket, memoryD1 } from "./d1.ts";

const APPS = JSON.stringify({
  notes: { repo: "acme/notes", owners: ["octocat"], builders: ["hubot"], issues: true },
  pager: { repo: "acme/pager", owners: ["octocat"] },
  echoapp: { repo: "acme/notes", owners: ["bot"], echo: true },
});

const SHA_1 = "1".repeat(40);
const SHA_2 = "2".repeat(40);
const SHA_3 = "3".repeat(40);

function makeEnv(): FeatureKitEnv {
  return {
    FEEDBACK: memoryBucket(),
    DB: memoryD1(),
    APPS,
    CALLER_TOKEN: "caller",
    RUNNER_TOKEN: "runner",
    ADMIN_TOKEN: "admin",
    ACP_SECRET: "acp-secret-for-metrics",
  };
}

function fromApp(e: FeatureKitEnv, path: string, login: string, body?: unknown, app = "pager") {
  return serveFeatureKit(
    new Request(`https://kit.example${path}`, {
      method: body === undefined ? "GET" : "POST",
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

test("GET /metrics serves public-safe HTML shell, enforces auth on /metrics.json, and tracks exact milestone lead times and builder attribution", async () => {
  const e = makeEnv();

  // Public-safe HTML shell
  const htmlRes = await serveFeatureKit(new Request("https://kit.example/metrics"), e);
  assert.equal(htmlRes.status, 200);
  const html = await htmlRes.text();
  assert.match(html, /Lead Time &amp; Pipeline Metrics/);
  assert.match(html, /href="\/board"/);
  assert.match(html, /href="\/changelog"/);

  // Unauthenticated /metrics.json returns 401
  const unauth = await serveFeatureKit(new Request("https://kit.example/metrics.json"), e);
  assert.equal(unauth.status, 401);

  const now = Date.now();
  const opened1 = now - 5 * 3_600_000;
  const merged1 = now - 4 * 3_600_000;
  const released1 = now - 2 * 3_600_000; // 2h lead time, 1h build, 3h cycle

  // 1. Released iOS item with builder attribution
  const chat1 = await (await fromApp(e, "/feedback", "octocat", { text: "Fix iOS drawer spacing" }, "pager")).json();
  await e.DB.prepare("UPDATE chats SET created_at = ? WHERE id = ?").bind(opened1, chat1.id).run();
  const agent1 = await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "pager",
      login: "octocat",
      chat: chat1.id,
      title: "Fix iOS drawer spacing",
      area: "Navigation",
      builder_agent: "claude",
      builder_model: "claude-sonnet-4-6",
      messages: [{ id: "m1", text: "Shipped in ios-v1.10.0.", at: new Date(merged1).toISOString() }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_1,
            title: "fix(ios): tighten drawer spacing",
            at: new Date(merged1).toISOString(),
            url: `https://github.com/acme/pager/commit/${SHA_1}`,
            ci: "success",
            release: {
              tag: "ios-v1.10.0",
              name: "iOS 1.10.0",
              url: "https://github.com/acme/pager/releases/tag/ios-v1.10.0",
              prerelease: false,
              published_at: new Date(released1).toISOString(),
            },
          },
        ],
        prs: [],
      },
    }),
  });
  assert.equal(agent1.status, 200);

  // 2. Released Worker item (30m lead time)
  const opened2 = now - 3 * 3_600_000;
  const merged2 = now - 90 * 60_000;
  const released2 = now - 60 * 60_000;
  const chat2 = await (await fromApp(e, "/feedback", "octocat", { text: "Speed up worker cache" }, "pager")).json();
  await e.DB.prepare("UPDATE chats SET created_at = ? WHERE id = ?").bind(opened2, chat2.id).run();
  const agent2 = await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "pager",
      login: "octocat",
      chat: chat2.id,
      title: "Speed up worker cache",
      area: "API",
      messages: [{ id: "m2", text: "Deployed worker-v2.0.0.", at: new Date(merged2).toISOString() }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_2,
            title: "perf(worker): add edge cache",
            at: new Date(merged2).toISOString(),
            url: `https://github.com/acme/pager/commit/${SHA_2}`,
            ci: "success",
            release: {
              tag: "worker-v2.0.0",
              name: "Worker 2.0.0",
              url: "https://github.com/acme/pager/releases/tag/worker-v2.0.0",
              prerelease: false,
              published_at: new Date(released2).toISOString(),
            },
          },
        ],
        prs: [],
      },
    }),
  });
  assert.equal(agent2.status, 200);

  // Also test curated builder attribution via POST /runner/changelog/entry
  const upsert2 = await fromRunner(e, "/runner/changelog/entry", {
    body: JSON.stringify({
      chat_id: chat2.id,
      builder_agent: "codex",
      builder_model: "gpt-5-codex",
      category: "perf",
    }),
  });
  assert.equal(upsert2.status, 200);

  // 3. Merged-on-main item still waiting for release
  const opened3 = now - 4 * 3_600_000;
  const merged3 = now - 3 * 3_600_000;
  const chat3 = await (await fromApp(e, "/feedback", "octocat", { text: "Add keyboard navigation" }, "notes")).json();
  await e.DB.prepare("UPDATE chats SET created_at = ? WHERE id = ?").bind(opened3, chat3.id).run();
  const agent3 = await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "notes",
      login: "octocat",
      chat: chat3.id,
      title: "Add keyboard navigation",
      builder_agent: "agy",
      builder_model: "gemini-4-neon-high",
      messages: [{ id: "m3", text: "Merged to main.", at: new Date(merged3).toISOString() }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_3,
            title: "feat(mac): keyboard navigation",
            at: new Date(merged3).toISOString(),
            url: `https://github.com/acme/notes/commit/${SHA_3}`,
            ci: "success",
            release: null,
          },
        ],
        prs: [],
      },
    }),
  });
  assert.equal(agent3.status, 200);

  // Query /metrics.json with runner auth
  const metricsRes = await serveFeatureKit(
    new Request("https://kit.example/metrics.json?window=30d", { headers: { Authorization: "Bearer runner" } }),
    e,
  );
  assert.equal(metricsRes.status, 200);
  const data = (await metricsRes.json()) as {
    hero: { lead_time: { count: number; p50_ms: number }; health_band: string };
    supporting: { waiting_queue: { count: number; items: Array<{ chat_id: string; builder_agent: string }> } };
    breakdown: Array<{ key: string; released_count: number; waiting_count: number }>;
    recent_items: Array<{
      chat_id: string;
      builder_agent: string | null;
      builder_model: string | null;
      lead_ms: number | null;
    }>;
  };
  assert.equal(data.hero.lead_time.count, 2);
  // Median of 30m and 2h = 75m (4_500_000 ms)
  assert.equal(data.hero.lead_time.p50_ms, 75 * 60_000);
  assert.equal(data.hero.health_band, "healthy");

  assert.equal(data.supporting.waiting_queue.count, 1);
  assert.equal(data.supporting.waiting_queue.items[0].chat_id, chat3.id);
  assert.equal(data.supporting.waiting_queue.items[0].builder_agent, "agy");

  const breakdownKeys = data.breakdown.map((b) => b.key).sort();
  assert.deepEqual(breakdownKeys, ["notes::mac", "pager::ios", "pager::worker"]);

  // Verify /changelog.json exposes lead_time_summary and builder attribution
  const clRes = await serveFeatureKit(
    new Request("https://kit.example/changelog.json", { headers: { Authorization: "Bearer runner" } }),
    e,
  );
  assert.equal(clRes.status, 200);
  const cl = (await clRes.json()) as {
    lead_time_summary: { p50_ms: number; waiting_count: number; sample_count: number };
    entries: Array<{
      chat_id: string;
      builder_agent: string | null;
      builder_model: string | null;
      merged_at: number | null;
      released_at: number | null;
    }>;
  };
  assert.equal(cl.lead_time_summary.p50_ms, 75 * 60_000);
  assert.equal(cl.lead_time_summary.waiting_count, 1);
  assert.equal(cl.lead_time_summary.sample_count, 2);
  const entry1 = cl.entries.find((x) => x.chat_id === chat1.id)!;
  assert.equal(entry1.builder_agent, "claude");
  assert.equal(entry1.builder_model, "claude-sonnet-4-6");
  assert.equal(entry1.merged_at, merged1);
  assert.equal(entry1.released_at, released1);
  const entry2 = cl.entries.find((x) => x.chat_id === chat2.id)!;
  assert.equal(entry2.builder_agent, "codex");
  assert.equal(entry2.builder_model, "gpt-5-codex");

  // Verify /runner/changelog/unreleased without backfill returns only chat3 (unreleased),
  // while ?backfill=1 also includes legacy released chats missing published_at.
  const unrelDefault = await (await fromRunner(e, "/runner/changelog/unreleased", { method: "GET" })).json();
  assert.deepEqual(
    unrelDefault.items.map((i: { chat_id: string }) => i.chat_id),
    [chat3.id],
  );
});

test("migration 0008 backfills opened_at, merged_at, and released_at on pre-existing 0007 rows", async () => {
  const db = memoryD1("0008");
  const openedAt = 1_796_000_000_000;
  const shippedAt = 1_796_003_600_000;
  const relPubAt = 1_796_010_800_000;

  await db
    .prepare("INSERT INTO chats (id, app, login, kind, title, created_at) VALUES (?, ?, ?, 'agent', ?, ?)")
    .bind("fb_0123456789abcdef", "pager", "octocat", "Legacy shipped fix", openedAt)
    .run();
  await db
    .prepare(
      "INSERT INTO changelog_entries (chat_id, app, headline, category, release_tag, release_published_at, hidden, shipped_at, updated_at)" +
        " VALUES (?, ?, ?, 'fix', 'ios-v1.0.0', ?, 0, ?, ?)",
    )
    .bind("fb_0123456789abcdef", "pager", "Legacy shipped fix", relPubAt, shippedAt, relPubAt)
    .run();

  const sql0008 = readFileSync(new URL("../../migrations/0008_metrics_and_attribution.sql", import.meta.url), "utf8");
  await db.exec(sql0008);

  const row = await db
    .prepare(
      "SELECT opened_at, merged_at, released_at, builder_agent, builder_model FROM changelog_entries WHERE chat_id = ?",
    )
    .bind("fb_0123456789abcdef")
    .first<{
      opened_at: number;
      merged_at: number;
      released_at: number;
      builder_agent: string | null;
      builder_model: string | null;
    }>();

  assert.deepEqual(row, {
    opened_at: openedAt,
    merged_at: shippedAt,
    released_at: relPubAt,
    builder_agent: null,
    builder_model: null,
  });
});

test("two-hop dependency milestones persist via /runner/changelog/entry and compute end-to-end metrics on /metrics.json", async () => {
  const e = makeEnv();
  const now = Date.now();
  const openedAt = now - 9 * 3_600_000;
  const kitMergedAt = now - 8 * 3_600_000;
  const kitReleasedAt = now - 6 * 3_600_000;
  const bumpMergedAt = now - 3 * 3_600_000;
  const appReleasedAt = now - 2 * 3_600_000;

  const chat = await (await fromApp(e, "/feedback", "octocat", { text: "Align shared pill badge" }, "pager")).json();
  await e.DB.prepare("UPDATE chats SET created_at = ? WHERE id = ?").bind(openedAt, chat.id).run();
  const res1 = await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "pager",
      login: "octocat",
      chat: chat.id,
      title: "Align shared pill badge",
      area: "UI",
      messages: [{ id: "m1", text: "Cut v0.30.0.", at: new Date(kitReleasedAt).toISOString() }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_1,
            title: "feat(sdk): align shared pill badge",
            at: new Date(kitMergedAt).toISOString(),
            url: `https://github.com/acme/uikit/commit/${SHA_1}`,
            ci: "success",
            release: {
              tag: "v0.30.0",
              name: "v0.30.0",
              url: "https://github.com/acme/uikit/releases/tag/v0.30.0",
              prerelease: false,
              published_at: new Date(kitReleasedAt).toISOString(),
            },
          },
        ],
        prs: [],
      },
    }),
  });
  assert.equal(res1.status, 200);

  const res2 = await fromRunner(e, "/runner/changelog/entry", {
    body: JSON.stringify({
      chat_id: chat.id,
      source_repo: "acme/uikit",
      downstream_repo: "acme/pager",
      downstream_commit_sha: SHA_2,
      downstream_commit_url: `https://github.com/acme/pager/commit/${SHA_2}`,
      downstream_merged_at: new Date(bumpMergedAt).toISOString(),
      downstream_release_tag: "ios-v1.26.0",
      downstream_release_url: "https://github.com/acme/pager/releases/tag/ios-v1.26.0",
      downstream_released_at: new Date(appReleasedAt).toISOString(),
    }),
  });
  assert.equal(res2.status, 200);

  const metricsRes = await serveFeatureKit(
    new Request("https://kit.example/metrics.json?window=30d", { headers: { Authorization: "Bearer runner" } }),
    e,
  );
  assert.equal(metricsRes.status, 200);
  const payload = (await metricsRes.json()) as {
    dependency_hops: {
      summary: {
        completed_count: number;
        kit_lead_time: { p50_ms: number };
        adoption_lag: { p50_ms: number };
        downstream_lead_time: { p50_ms: number };
        two_hop_total: { p50_ms: number };
      };
      by_repo: Array<{ key: string }>;
      items: Array<{ stage: string; downstream_release_tag: string }>;
    };
  };
  assert.equal(payload.dependency_hops.summary.completed_count, 1);
  assert.equal(payload.dependency_hops.summary.kit_lead_time.p50_ms, 2 * 3_600_000);
  assert.equal(payload.dependency_hops.summary.adoption_lag.p50_ms, 3 * 3_600_000);
  assert.equal(payload.dependency_hops.summary.downstream_lead_time.p50_ms, 1 * 3_600_000);
  assert.equal(payload.dependency_hops.summary.two_hop_total.p50_ms, 6 * 3_600_000);
  assert.equal(payload.dependency_hops.by_repo[0].key, "uikit->pager");
  assert.equal(payload.dependency_hops.items[0].stage, "released");
  assert.equal(payload.dependency_hops.items[0].downstream_release_tag, "ios-v1.26.0");
});
