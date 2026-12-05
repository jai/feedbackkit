import assert from "node:assert/strict";
import { test } from "node:test";
import {
  computeDurationStats,
  computeLeadTimeSummary,
  computePipelineMetrics,
  deriveReleaseTrain,
  deriveTarget,
  healthBand,
  percentile,
  safeDurationMs,
  type MetricsSourceItem,
} from "../../src/metrics.ts";
import { deriveChangelogMetadata, normalizeBuilderAgent, normalizeBuilderModel } from "../../src/changelog.ts";

const SHA_1 = "a".repeat(40);
const SHA_2 = "b".repeat(40);
const HOUR = 3_600_000;
const DAY = 86_400_000;

test("percentile and computeDurationStats compute interpolated p50, p90, mean, min, and max", () => {
  assert.equal(percentile([], 50), null);
  assert.equal(percentile([1000], 50), 1000);
  assert.equal(percentile([1000, 3000], 50), 2000);
  assert.equal(percentile([10, 20, 30, 40, 50], 90), 46);

  const stats = computeDurationStats([3000, 1000, 5000, 2000, 4000]);
  assert.deepEqual(stats, {
    count: 5,
    p50_ms: 3000,
    p90_ms: 4600,
    mean_ms: 3000,
    min_ms: 1000,
    max_ms: 5000,
  });
  assert.equal(computeDurationStats([]).count, 0);
  assert.equal(computeDurationStats([]).p50_ms, null);
});

test("healthBand and safeDurationMs enforce thresholds and clock-skew bounds", () => {
  assert.equal(healthBand(null), "unknown");
  assert.equal(healthBand(30 * 60_000), "elite");
  assert.equal(healthBand(2 * HOUR), "healthy");
  assert.equal(healthBand(12 * HOUR), "moderate");
  assert.equal(healthBand(30 * HOUR), "slow");

  assert.equal(safeDurationMs(10_000, 25_000), 15_000);
  assert.equal(safeDurationMs(100_000, 90_000), 0, "small negative skew within 5m clamps to 0");
  assert.equal(safeDurationMs(1_000_000, 100_000), null, "large negative diff is rejected");
  assert.equal(safeDurationMs(null, 100_000), null);
});

test("deriveReleaseTrain and deriveTarget distinguish app builds, worker deploys, and shared library commits", () => {
  assert.equal(deriveReleaseTrain("ios-v1.10.0", "worker", null).id, "ios");
  assert.equal(deriveReleaseTrain("worker-v2.5.0", null, null).id, "worker");
  assert.equal(deriveReleaseTrain("monitor-worker-v0.4.0", null, null).id, "worker");
  assert.equal(deriveReleaseTrain("mac-services-v0.8.0", null, null).id, "mac");
  assert.equal(deriveReleaseTrain("frontend-v0.9.0", null, null).id, "web");
  assert.equal(deriveReleaseTrain("v0.54.0", "mac", null).id, "app");
  assert.equal(deriveReleaseTrain("v0.54.0", "mac", "fix(prkit): picker").id, "kit");
  assert.equal(deriveReleaseTrain("v0.30.0", "ios", "feat(sdk): chips", true).id, "kit");
  assert.equal(deriveReleaseTrain(null, "ios", null).id, "ios");
  assert.equal(deriveReleaseTrain(null, null, "fix(worker): handle timeout").id, "worker");

  const sameRepo = deriveTarget("pager", "acme/pager", [
    {
      sha: SHA_1,
      title: "fix(ios): banner",
      at: null,
      url: `https://github.com/acme/pager/commit/${SHA_1}`,
      ci: null,
      release: null,
    },
  ]);
  assert.deepEqual(sameRepo, { target: "pager", repo: "acme/pager" });

  const sharedKit = deriveTarget("pager", "acme/pager", [
    {
      sha: SHA_2,
      title: "feat(sdk): chips",
      at: null,
      url: `https://github.com/acme/kit/commit/${SHA_2}`,
      ci: null,
      release: null,
    },
  ]);
  assert.deepEqual(sharedKit, { target: "kit", repo: "acme/kit" });
});

test("deriveChangelogMetadata records exact mergedAt and releasedAt without fabricating release timestamps", () => {
  const now = Date.parse("2026-12-05T00:00:00Z");
  const withExact = deriveChangelogMetadata({
    chatTitle: "Add keyboard shortcuts",
    commits: [
      {
        sha: SHA_1,
        title: "feat(mac): add keyboard shortcuts",
        at: "2026-12-04T10:00:00Z",
        url: `https://github.com/acme/notes/commit/${SHA_1}`,
        ci: "success",
        release: {
          tag: "v1.2.0",
          name: "v1.2.0",
          url: "https://github.com/acme/notes/releases/tag/v1.2.0",
          prerelease: false,
          published_at: "2026-12-04T12:30:00Z",
        },
      },
    ],
    now,
  });
  assert.equal(withExact.mergedAt, Date.parse("2026-12-04T10:00:00Z"));
  assert.equal(withExact.releasedAt, Date.parse("2026-12-04T12:30:00Z"));

  const missingPub = deriveChangelogMetadata({
    chatTitle: "Legacy released item",
    commits: [
      {
        sha: SHA_2,
        title: "fix(ios): legacy fix",
        at: "2026-12-01T10:00:00Z",
        url: `https://github.com/acme/notes/commit/${SHA_2}`,
        ci: "success",
        release: {
          tag: "ios-v1.0.0",
          name: "ios-v1.0.0",
          url: "https://github.com/acme/notes/releases/tag/ios-v1.0.0",
          prerelease: false,
        },
      },
    ],
    now,
  });
  assert.equal(missingPub.mergedAt, Date.parse("2026-12-01T10:00:00Z"));
  assert.equal(missingPub.releasedAt, null, "never fabricate releasedAt when release.published_at is absent");

  assert.equal(normalizeBuilderAgent("  claude "), "claude");
  assert.equal(normalizeBuilderAgent(""), null);
  assert.equal(normalizeBuilderModel("  gpt-5-codex  "), "gpt-5-codex");
  assert.equal(normalizeBuilderModel("x".repeat(81)), null);
});

test("computePipelineMetrics computes 7d vs 30d trend, per-train breakdown, waiting queue, and summary", () => {
  const now = Date.parse("2026-12-05T12:00:00Z");
  const items: MetricsSourceItem[] = [
    // Recent (2 days ago): iOS build with 2h lead time, 1h build time
    {
      chat_id: "fb_0000000000000001",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Improve alert drawer",
      category: "feature",
      area: "Alerts",
      release_tag: "ios-v1.25.0",
      release_url: "https://github.com/acme/pager/releases/tag/ios-v1.25.0",
      track: "ios",
      hidden: false,
      opened_at: now - 2 * DAY - 3 * HOUR,
      merged_at: now - 2 * DAY - 2 * HOUR,
      released_at: now - 2 * DAY,
      builder_agent: "claude",
      builder_model: "claude-sonnet-4-6",
      commits: [
        {
          sha: SHA_1,
          title: "feat(ios): improve alert drawer",
          at: new Date(now - 2 * DAY - 2 * HOUR).toISOString(),
          url: `https://github.com/acme/pager/commit/${SHA_1}`,
          ci: "success",
          release: null,
        },
      ],
    },
    // Recent (1 day ago): Worker deploy with 30m lead time
    {
      chat_id: "fb_0000000000000002",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Cache status endpoint",
      category: "perf",
      area: "API",
      release_tag: "worker-v2.10.0",
      release_url: "https://github.com/acme/pager/releases/tag/worker-v2.10.0",
      track: "worker",
      hidden: false,
      opened_at: now - DAY - HOUR,
      merged_at: now - DAY - 30 * 60_000,
      released_at: now - DAY,
      builder_agent: "codex",
      builder_model: "gpt-5-codex",
      commits: [
        {
          sha: SHA_2,
          title: "perf(worker): cache status endpoint",
          at: new Date(now - DAY - 30 * 60_000).toISOString(),
          url: `https://github.com/acme/pager/commit/${SHA_2}`,
          ci: "success",
          release: null,
        },
      ],
    },
    // Older (15 days ago): iOS build with 10h lead time (pulls 30d p50 higher than 7d p50 -> negative/faster trend!)
    {
      chat_id: "fb_0000000000000003",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Fix offline retry",
      category: "fix",
      area: "Sync",
      release_tag: "ios-v1.20.0",
      release_url: "https://github.com/acme/pager/releases/tag/ios-v1.20.0",
      track: "ios",
      hidden: false,
      opened_at: now - 15 * DAY - 12 * HOUR,
      merged_at: now - 15 * DAY - 10 * HOUR,
      released_at: now - 15 * DAY,
      builder_agent: null,
      builder_model: null,
      commits: [
        {
          sha: SHA_1,
          title: "fix(ios): offline retry",
          at: new Date(now - 15 * DAY - 10 * HOUR).toISOString(),
          url: `https://github.com/acme/pager/commit/${SHA_1}`,
          ci: "success",
          release: null,
        },
      ],
    },
    // Waiting on main (merged 5h ago, unreleased)
    {
      chat_id: "fb_0000000000000004",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Add metrics dashboard",
      category: "feature",
      area: "Metrics",
      release_tag: null,
      release_url: null,
      track: "ios",
      hidden: false,
      opened_at: now - 6 * HOUR,
      merged_at: now - 5 * HOUR,
      released_at: null,
      builder_agent: "agy",
      builder_model: "gemini-4-neon-high",
      commits: [
        {
          sha: SHA_2,
          title: "feat(sdk): add metrics",
          at: new Date(now - 5 * HOUR).toISOString(),
          url: `https://github.com/acme/kit/commit/${SHA_2}`,
          ci: "success",
          release: null,
        },
      ],
    },
    // Hidden release-clock ops item (excluded by default)
    {
      chat_id: "fb_0000000000000005",
      app: "pager",
      app_repo: "acme/pager",
      headline: "[Release Clock] stalled",
      category: "ops",
      area: null,
      release_tag: "ios-v1.25.0",
      release_url: null,
      track: "ios",
      hidden: true,
      opened_at: now - 2 * DAY - 40 * HOUR,
      merged_at: now - 2 * DAY - 30 * HOUR,
      released_at: now - 2 * DAY,
      builder_agent: null,
      builder_model: null,
      commits: [],
    },
  ];

  const metrics = computePipelineMetrics(items, now, { window: "30d" });
  assert.equal(metrics.hero.last_7d.count, 2);
  assert.equal(metrics.hero.last_7d.p50_ms, 75 * 60_000, "median of 30m and 2h is 75m");
  assert.equal(metrics.hero.last_30d.count, 3);
  assert.equal(metrics.hero.last_30d.p50_ms, 2 * HOUR, "median of 30m, 2h, 10h is 2h");
  assert.equal(metrics.hero.trend_7d_vs_30d_pct, -37.5, "75m vs 120m is -37.5% faster");
  assert.equal(metrics.hero.health_band, "healthy");

  assert.equal(metrics.supporting.waiting_queue.count, 1);
  assert.equal(metrics.supporting.waiting_queue.oldest_wait_ms, 5 * HOUR);
  assert.equal(metrics.supporting.waiting_queue.items[0].target, "kit");

  // Breakdown separates pager ios, pager worker, and kit package!
  const keys = metrics.breakdown.map((b) => b.key).sort();
  assert.deepEqual(keys, ["kit::kit", "pager::ios", "pager::worker"]);

  const summary = computeLeadTimeSummary(items, now, 30);
  assert.equal(summary.p50_ms, 2 * HOUR);
  assert.equal(summary.waiting_count, 1);
  assert.equal(summary.sample_count, 3);
});

test("computePipelineMetrics calculates two-hop dependency pipeline (kit tag -> adoption lag -> app release)", () => {
  const now = Date.parse("2026-12-05T12:00:00Z");
  const items: MetricsSourceItem[] = [
    // Completed 2-hop: kit merge -> 2h -> kit tag -> 3h adoption lag -> host bump -> 1h -> host ios release (6h total)
    {
      chat_id: "fb_00000000000000a1",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Right-align area pills",
      category: "design",
      area: "UI",
      release_tag: "v0.30.0",
      release_url: "https://github.com/acme/kit/releases/tag/v0.30.0",
      track: "ios",
      hidden: false,
      opened_at: now - 10 * HOUR,
      merged_at: now - 8 * HOUR,
      released_at: now - 6 * HOUR,
      builder_agent: "claude",
      builder_model: "claude-sonnet-4-6",
      source_repo: "acme/kit",
      downstream_repo: "acme/pager",
      downstream_commit_sha: SHA_2,
      downstream_commit_url: `https://github.com/acme/pager/commit/${SHA_2}`,
      downstream_merged_at: now - 3 * HOUR,
      downstream_release_tag: "ios-v1.26.0",
      downstream_release_url: "https://github.com/acme/pager/releases/tag/ios-v1.26.0",
      downstream_released_at: now - 2 * HOUR,
      commits: [
        {
          sha: SHA_1,
          title: "feat(sdk): align area pills",
          at: new Date(now - 8 * HOUR).toISOString(),
          url: `https://github.com/acme/kit/commit/${SHA_1}`,
          ci: "success",
          release: null,
        },
      ],
    },
    // In-flight 2-hop: kit released 4h ago, bump merged 1h ago, awaiting host app release
    {
      chat_id: "fb_00000000000000a2",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Keep composer focus",
      category: "fix",
      area: "Composer",
      release_tag: "v0.14.0",
      release_url: "https://github.com/acme/chatkit/releases/tag/v0.14.0",
      track: "ios",
      hidden: false,
      opened_at: now - 7 * HOUR,
      merged_at: now - 5 * HOUR,
      released_at: now - 4 * HOUR,
      builder_agent: null,
      builder_model: null,
      source_repo: "acme/chatkit",
      downstream_repo: "acme/pager",
      downstream_commit_sha: SHA_1,
      downstream_commit_url: `https://github.com/acme/pager/commit/${SHA_1}`,
      downstream_merged_at: now - 1 * HOUR,
      downstream_release_tag: null,
      downstream_release_url: null,
      downstream_released_at: null,
      commits: [
        {
          sha: SHA_2,
          title: "fix(chatkit): keep focus",
          at: new Date(now - 5 * HOUR).toISOString(),
          url: `https://github.com/acme/chatkit/commit/${SHA_2}`,
          ci: "success",
          release: null,
        },
      ],
    },
    // Direct cross-repo worker deploy should NOT enter dependency_hops (no host-app package bump)
    {
      chat_id: "fb_00000000000000a3",
      app: "pager",
      app_repo: "acme/pager",
      headline: "Update backend webhook",
      category: "fix",
      area: "API",
      release_tag: "worker-v0.49.0",
      release_url: "https://github.com/acme/hub/releases/tag/worker-v0.49.0",
      track: "worker",
      hidden: false,
      opened_at: now - 4 * HOUR,
      merged_at: now - 3 * HOUR,
      released_at: now - 2 * HOUR,
      builder_agent: null,
      builder_model: null,
      source_repo: "acme/hub",
      downstream_repo: "acme/pager",
      downstream_commit_sha: null,
      downstream_commit_url: null,
      downstream_merged_at: null,
      downstream_release_tag: null,
      downstream_release_url: null,
      downstream_released_at: null,
      commits: [
        {
          sha: SHA_1,
          title: "fix(worker): tighten webhook auth",
          at: new Date(now - 3 * HOUR).toISOString(),
          url: `https://github.com/acme/hub/commit/${SHA_1}`,
          ci: "success",
          release: null,
        },
      ],
    },
  ];

  const m = computePipelineMetrics(items, now, { window: "30d" });
  const dh = m.dependency_hops;
  assert.equal(dh.summary.total_count, 2);
  assert.equal(dh.summary.completed_count, 1);
  assert.equal(dh.summary.awaiting_app_release_count, 1);
  assert.equal(dh.summary.kit_lead_time.p50_ms, 90 * 60_000, "median of 1h and 2h");
  assert.equal(dh.summary.adoption_lag.p50_ms, 3 * HOUR);
  assert.equal(dh.summary.downstream_lead_time.p50_ms, 1 * HOUR);
  assert.equal(dh.summary.two_hop_total.p50_ms, 6 * HOUR);
  assert.equal(dh.by_repo.length, 2);
  assert.equal(dh.items[0].stage, "awaiting_app_release", "in-flight items sort before completed ones");
  assert.equal(dh.items[1].stage, "released");
  assert.equal(dh.items[1].two_hop_total_ms, 6 * HOUR);
});
