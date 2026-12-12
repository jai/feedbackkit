/**
 * FeedbackKit DORA-style Lead Time for Changes & Release Pipeline Health metrics (`GET /metrics`, `GET /metrics.json`).
 * Measures:
 * - Hero: Lead Time for Changes (`merged_at` on main -> `released_at` GitHub Release `published_at`)
 * - Supporting: Fix / Build Time (`opened_at` -> `merged_at`), End-to-End Cycle Time (`opened_at` -> `released_at`),
 *   and live Waiting-for-Release queue (`merged` commits not yet in a cut release).
 */

import type { AppConfig, FeatureKitEnv } from "./featurekit.ts";
import type { AgentSide } from "./feedback.ts";
import { parseShipped, type ShippedCommit } from "./shipped.ts";

export type MetricsWindow = "7d" | "30d" | "90d" | "all";
export type ReleaseTrainId = "ios" | "mac" | "worker" | "web" | "kit" | "app";
export type HealthBand = "elite" | "healthy" | "moderate" | "slow" | "unknown";
export type DependencyHopStage = "released" | "awaiting_app_release" | "awaiting_bump" | "awaiting_kit_tag";

export interface DurationStats {
  count: number;
  p50_ms: number | null;
  p90_ms: number | null;
  mean_ms: number | null;
  min_ms: number | null;
  max_ms: number | null;
}

export interface LeadTimeSummary {
  p50_ms: number | null;
  p90_ms: number | null;
  sample_count: number;
  waiting_count: number;
  health_band: HealthBand;
  window_days: number;
}

export interface MetricsSourceItem {
  chat_id: string;
  app: string;
  app_repo: string | null;
  headline: string;
  category: string;
  area: string | null;
  release_tag: string | null;
  release_url: string | null;
  track: string | null;
  hidden: boolean;
  opened_at: number | null;
  merged_at: number | null;
  released_at: number | null;
  builder_agent: string | null;
  builder_model: string | null;
  source_repo?: string | null;
  downstream_repo?: string | null;
  downstream_commit_sha?: string | null;
  downstream_commit_url?: string | null;
  downstream_merged_at?: number | null;
  downstream_release_tag?: string | null;
  downstream_release_url?: string | null;
  downstream_released_at?: number | null;
  commits: ShippedCommit[];
}

export interface DependencyHopBreakdownRow {
  key: string;
  source_target: string;
  source_repo: string;
  downstream_target: string;
  downstream_repo: string;
  completed_count: number;
  in_flight_count: number;
  kit_lead_time: DurationStats;
  adoption_lag: DurationStats;
  downstream_lead_time: DurationStats;
  two_hop_total: DurationStats;
  health_band: HealthBand;
}

export interface DependencyHopItem {
  chat_id: string;
  app: string;
  headline: string;
  area: string | null;
  source_target: string;
  source_repo: string;
  downstream_target: string;
  downstream_repo: string;
  stage: DependencyHopStage;
  release_tag: string | null;
  release_url: string | null;
  downstream_commit_sha: string | null;
  downstream_commit_url: string | null;
  downstream_release_tag: string | null;
  downstream_release_url: string | null;
  merged_at: number | null;
  released_at: number | null;
  downstream_merged_at: number | null;
  downstream_released_at: number | null;
  kit_lead_ms: number | null;
  adoption_lag_ms: number | null;
  downstream_lead_ms: number | null;
  two_hop_total_ms: number | null;
  waiting_ms: number | null;
}

export interface DependencyHopsPayload {
  summary: {
    total_count: number;
    completed_count: number;
    awaiting_kit_tag_count: number;
    awaiting_bump_count: number;
    awaiting_app_release_count: number;
    kit_lead_time: DurationStats;
    adoption_lag: DurationStats;
    downstream_lead_time: DurationStats;
    two_hop_total: DurationStats;
    health_band: HealthBand;
  };
  by_repo: DependencyHopBreakdownRow[];
  items: DependencyHopItem[];
}

export interface MetricsWaitingItem {
  chat_id: string;
  app: string;
  target: string;
  repo: string | null;
  train: ReleaseTrainId;
  train_label: string;
  headline: string;
  category: string;
  area: string | null;
  builder_agent: string | null;
  builder_model: string | null;
  opened_at: number | null;
  merged_at: number;
  waiting_ms: number;
  commits: ShippedCommit[];
}

export interface MetricsBreakdownRow {
  key: string;
  target: string;
  app: string;
  repo: string | null;
  train: ReleaseTrainId;
  train_label: string;
  released_count: number;
  waiting_count: number;
  lead_time: DurationStats;
  build_time: DurationStats;
  cycle_time: DurationStats;
  health_band: HealthBand;
}

export interface MetricsDailyPoint {
  date: string;
  count: number;
  p50_ms: number | null;
  p90_ms: number | null;
}

export interface MetricsRecentItem {
  chat_id: string;
  app: string;
  target: string;
  repo: string | null;
  train: ReleaseTrainId;
  train_label: string;
  headline: string;
  category: string;
  area: string | null;
  status: "released" | "waiting";
  release_tag: string | null;
  release_url: string | null;
  builder_agent: string | null;
  builder_model: string | null;
  opened_at: number | null;
  merged_at: number | null;
  released_at: number | null;
  build_ms: number | null;
  lead_ms: number | null;
  cycle_ms: number | null;
  waiting_ms: number | null;
  commits: ShippedCommit[];
}

export interface PipelineMetricsPayload {
  now_ms: number;
  window: MetricsWindow;
  filters: {
    app: string | null;
    train: ReleaseTrainId | null;
    include_ops: boolean;
  };
  facets: {
    targets: Array<{ target: string; count: number }>;
    trains: Array<{ id: ReleaseTrainId; label: string; count: number }>;
  };
  hero: {
    lead_time: DurationStats;
    last_7d: DurationStats;
    last_30d: DurationStats;
    all_time: DurationStats;
    trend_7d_vs_30d_pct: number | null;
    health_band: HealthBand;
  };
  supporting: {
    build_time: DurationStats;
    cycle_time: DurationStats;
    waiting_queue: {
      count: number;
      oldest_wait_ms: number | null;
      median_wait_ms: number | null;
      items: MetricsWaitingItem[];
    };
  };
  breakdown: MetricsBreakdownRow[];
  dependency_hops: DependencyHopsPayload;
  daily_trend: MetricsDailyPoint[];
  recent_items: MetricsRecentItem[];
}

const DAY_MS = 86_400_000;
const HOUR_MS = 3_600_000;
/** Allow up to 5 min clock skew between commit timestamp and release publish timestamp before excluding as corrupt. */
const MAX_CLOCK_SKEW_MS = 5 * 60_000;
const MAX_RECENT_ITEMS = 60;
const APP_SLUG_RE = /^[a-z][a-z0-9-]{0,39}$/;
const COMMIT_REPO_RE = /^https:\/\/github\.com\/([\w.-]+\/[\w.-]+)\/commit\//i;
const CONVENTIONAL_SCOPE_RE = /^[a-z]+\(([\w.,/-]+)\)!?:/i;
const TRAINS = new Set<ReleaseTrainId>(["ios", "mac", "worker", "web", "kit", "app"]);
const WINDOWS = new Set<MetricsWindow>(["7d", "30d", "90d", "all"]);

const TRAIN_LABELS: Record<ReleaseTrainId, string> = {
  ios: "iOS App",
  mac: "macOS",
  worker: "Worker",
  web: "Web",
  kit: "Kit / Package",
  app: "App / Release",
};

/** Computes an interpolated percentile (`0..100`) on a pre-sorted ascending numeric array. */
export function percentile(sorted: readonly number[], p: number): number | null {
  if (sorted.length === 0) {
    return null;
  }
  if (sorted.length === 1) {
    return Math.round(sorted[0]);
  }
  const clamped = Math.max(0, Math.min(100, p));
  const idx = (clamped / 100) * (sorted.length - 1);
  const lo = Math.floor(idx);
  const hi = Math.ceil(idx);
  if (lo === hi) {
    return Math.round(sorted[lo]);
  }
  return Math.round(sorted[lo] + (sorted[hi] - sorted[lo]) * (idx - lo));
}

/** Computes p50, p90, mean, min, and max duration statistics (in ms) from an array of non-negative durations. */
export function computeDurationStats(valuesMs: readonly number[]): DurationStats {
  const clean = valuesMs.filter((v) => Number.isFinite(v) && v >= 0).sort((a, b) => a - b);
  if (clean.length === 0) {
    return { count: 0, p50_ms: null, p90_ms: null, mean_ms: null, min_ms: null, max_ms: null };
  }
  let sum = 0;
  for (const v of clean) {
    sum += v;
  }
  return {
    count: clean.length,
    p50_ms: percentile(clean, 50),
    p90_ms: percentile(clean, 90),
    mean_ms: Math.round(sum / clean.length),
    min_ms: Math.round(clean[0]),
    max_ms: Math.round(clean[clean.length - 1]),
  };
}

/** Maps a median Lead Time for Changes to a DORA-inspired health band (`<1h`, `<6h`, `<24h`, `>=24h`). */
export function healthBand(p50Ms: number | null): HealthBand {
  if (p50Ms === null || !Number.isFinite(p50Ms)) {
    return "unknown";
  }
  if (p50Ms < HOUR_MS) {
    return "elite";
  }
  if (p50Ms < 6 * HOUR_MS) {
    return "healthy";
  }
  if (p50Ms < 24 * HOUR_MS) {
    return "moderate";
  }
  return "slow";
}

/** Returns a safe non-negative duration between two timestamps, clamping small clock skew and rejecting corrupt negatives. */
export function safeDurationMs(startMs: number | null | undefined, endMs: number | null | undefined): number | null {
  if (startMs === null || startMs === undefined || endMs === null || endMs === undefined) {
    return null;
  }
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || startMs <= 0 || endMs <= 0) {
    return null;
  }
  const diff = endMs - startMs;
  if (diff < -MAX_CLOCK_SKEW_MS) {
    return null;
  }
  return Math.max(0, Math.round(diff));
}

/** Extracts `owner/repo` from a GitHub commit URL, or null when not a standard commit URL. */
export function extractRepoFromCommitUrl(url: string): string | null {
  const m = COMMIT_REPO_RE.exec(url.trim());
  return m ? m[1] : null;
}

function isKitScope(commitTitle: string | null): boolean {
  const scopeMatch = CONVENTIONAL_SCOPE_RE.exec((commitTitle ?? "").trim());
  const scope = (scopeMatch?.[1] ?? "").toLowerCase();
  if (!scope) {
    return false;
  }
  return scope.split(/[,/+\s]+/).some((tok) => tok === "sdk" || tok === "kit" || tok.endsWith("kit"));
}

function repoShortName(repo: string | null | undefined, fallback: string): string {
  if (!repo) {
    return fallback;
  }
  const part = repo.split("/")[1]?.toLowerCase() ?? "";
  return APP_SLUG_RE.test(part) ? part : fallback;
}

/**
 * Classifies an item's release train from its release tag prefix (distinguishing e.g. `ios-v*` vs `worker-v*` vs
 * `mac-*` vs kit/package `v*`), falling back to `track` or conventional commit scope when unreleased.
 */
export function deriveReleaseTrain(
  releaseTag: string | null,
  track: string | null,
  commitTitle: string | null,
  isDependencyPackage = false,
): { id: ReleaseTrainId; label: string } {
  const tag = (releaseTag ?? "").trim().toLowerCase();
  const kitScoped = isDependencyPackage || isKitScope(commitTitle);
  if (tag) {
    if (tag.startsWith("ios-")) {
      return { id: "ios", label: TRAIN_LABELS.ios };
    }
    if (tag.startsWith("mac-") || tag.startsWith("macos-")) {
      return { id: "mac", label: TRAIN_LABELS.mac };
    }
    if (tag.startsWith("worker-") || tag.includes("-worker-")) {
      return { id: "worker", label: TRAIN_LABELS.worker };
    }
    if (tag.startsWith("web-") || tag.startsWith("frontend-")) {
      return { id: "web", label: TRAIN_LABELS.web };
    }
    if (/^v\d/.test(tag)) {
      return kitScoped ? { id: "kit", label: TRAIN_LABELS.kit } : { id: "app", label: TRAIN_LABELS.app };
    }
  }
  if (kitScoped) {
    return { id: "kit", label: TRAIN_LABELS.kit };
  }
  const normalizedTrack = (track ?? "").trim().toLowerCase();
  if (
    normalizedTrack === "ios" ||
    normalizedTrack === "mac" ||
    normalizedTrack === "worker" ||
    normalizedTrack === "web"
  ) {
    return { id: normalizedTrack, label: TRAIN_LABELS[normalizedTrack] };
  }
  const scopeMatch = CONVENTIONAL_SCOPE_RE.exec((commitTitle ?? "").trim());
  const scope = (scopeMatch?.[1] ?? "").toLowerCase();
  if (scope) {
    if (scope.includes("worker") || scope.includes("api") || scope.includes("d1")) {
      return { id: "worker", label: TRAIN_LABELS.worker };
    }
    if (scope.includes("ios") || scope.includes("ipad")) {
      return { id: "ios", label: TRAIN_LABELS.ios };
    }
    if (scope.includes("mac")) {
      return { id: "mac", label: TRAIN_LABELS.mac };
    }
    if (scope.includes("web") || scope.includes("frontend")) {
      return { id: "web", label: TRAIN_LABELS.web };
    }
  }
  return { id: "app", label: TRAIN_LABELS.app };
}

/**
 * Attributes an item to its shipped repository target when all commits landed in a shared library repo distinct from
 * the feedback source app's repo; otherwise attributes it to the feedback source app slug.
 */
export function deriveTarget(
  app: string,
  appRepo: string | null,
  commits: readonly ShippedCommit[],
): { target: string; repo: string | null } {
  const repos = new Set<string>();
  for (const c of commits) {
    const r = extractRepoFromCommitUrl(c.url);
    if (r) {
      repos.add(r);
    }
  }
  if (repos.size === 1) {
    const [onlyRepo] = repos;
    if (appRepo && onlyRepo.toLowerCase() !== appRepo.toLowerCase()) {
      const shortName = onlyRepo.split("/")[1]?.toLowerCase() ?? app;
      if (APP_SLUG_RE.test(shortName)) {
        return { target: shortName, repo: onlyRepo };
      }
    }
    return { target: app, repo: onlyRepo };
  }
  return { target: app, repo: appRepo };
}

function windowCutoffMs(window: MetricsWindow, nowMs: number): number | null {
  switch (window) {
    case "7d":
      return nowMs - 7 * DAY_MS;
    case "30d":
      return nowMs - 30 * DAY_MS;
    case "90d":
      return nowMs - 90 * DAY_MS;
    default:
      return null;
  }
}

function utcDayKey(ms: number): string {
  return new Date(ms).toISOString().slice(0, 10);
}

/** Computes a lightweight 30-day Lead Time summary for embedding on `/changelog`. */
export function computeLeadTimeSummary(
  items: readonly MetricsSourceItem[],
  nowMs: number,
  windowDays = 30,
): LeadTimeSummary {
  const cutoff = nowMs - windowDays * DAY_MS;
  const leads: number[] = [];
  let waitingCount = 0;
  for (const item of items) {
    if (item.hidden) {
      continue;
    }
    if (item.release_tag === null) {
      if (item.merged_at !== null) {
        waitingCount += 1;
      }
      continue;
    }
    if (item.released_at !== null && item.released_at >= cutoff) {
      const lead = safeDurationMs(item.merged_at, item.released_at);
      if (lead !== null) {
        leads.push(lead);
      }
    }
  }
  const stats = computeDurationStats(leads);
  return {
    p50_ms: stats.p50_ms,
    p90_ms: stats.p90_ms,
    sample_count: stats.count,
    waiting_count: waitingCount,
    health_band: healthBand(stats.p50_ms),
    window_days: windowDays,
  };
}

/** Computes full DORA-style Lead Time for Changes, supporting metrics, per-train breakdown, trend, and recent items. */
export function computePipelineMetrics(
  items: readonly MetricsSourceItem[],
  nowMs: number,
  options: {
    app?: string | null;
    train?: ReleaseTrainId | null;
    window?: MetricsWindow;
    includeOps?: boolean;
  } = {},
): PipelineMetricsPayload {
  const window: MetricsWindow = options.window && WINDOWS.has(options.window) ? options.window : "30d";
  const appFilter = options.app && APP_SLUG_RE.test(options.app) ? options.app : null;
  const trainFilter = options.train && TRAINS.has(options.train) ? options.train : null;
  const includeOps = options.includeOps === true;

  interface Enriched {
    raw: MetricsSourceItem;
    target: string;
    repo: string | null;
    train: ReleaseTrainId;
    trainLabel: string;
    buildMs: number | null;
    leadMs: number | null;
    cycleMs: number | null;
    waitingMs: number | null;
    isReleased: boolean;
    isWaiting: boolean;
  }

  const targetCounts = new Map<string, number>();
  const trainCounts = new Map<ReleaseTrainId, number>();
  const enrichedAll: Enriched[] = [];

  for (const raw of items) {
    if (!includeOps && raw.hidden) {
      continue;
    }
    const { target, repo } = deriveTarget(raw.app, raw.app_repo, raw.commits);
    const firstTitle = raw.commits[0]?.title ?? null;
    const effectiveSourceRepo = raw.source_repo ?? repo;
    const isCrossRepo =
      Boolean(
        effectiveSourceRepo && raw.app_repo && effectiveSourceRepo.toLowerCase() !== raw.app_repo.toLowerCase(),
      ) ||
      Boolean(
        raw.downstream_repo &&
        effectiveSourceRepo &&
        raw.downstream_repo.toLowerCase() !== effectiveSourceRepo.toLowerCase(),
      );
    const trainInfo = deriveReleaseTrain(raw.release_tag, raw.track, firstTitle, isCrossRepo);
    const isReleased = raw.release_tag !== null && raw.released_at !== null;
    const isWaiting = raw.release_tag === null && raw.merged_at !== null;
    if (!isReleased && !isWaiting) {
      continue;
    }

    targetCounts.set(target, (targetCounts.get(target) ?? 0) + 1);
    trainCounts.set(trainInfo.id, (trainCounts.get(trainInfo.id) ?? 0) + 1);

    if (appFilter && target !== appFilter && raw.app !== appFilter) {
      continue;
    }
    if (trainFilter && trainInfo.id !== trainFilter) {
      continue;
    }

    const buildMs = safeDurationMs(raw.opened_at, raw.merged_at);
    const leadMs = isReleased ? safeDurationMs(raw.merged_at, raw.released_at) : null;
    const cycleMs = isReleased ? safeDurationMs(raw.opened_at, raw.released_at) : null;
    const waitingMs = isWaiting && raw.merged_at !== null ? Math.max(0, Math.round(nowMs - raw.merged_at)) : null;

    enrichedAll.push({
      raw,
      target,
      repo,
      train: trainInfo.id,
      trainLabel: trainInfo.label,
      buildMs,
      leadMs,
      cycleMs,
      waitingMs,
      isReleased,
      isWaiting,
    });
  }

  const cutoff = windowCutoffMs(window, nowMs);
  const cutoff7d = nowMs - 7 * DAY_MS;
  const cutoff30d = nowMs - 30 * DAY_MS;

  const selectedLeadValues: number[] = [];
  const last7dLeadValues: number[] = [];
  const last30dLeadValues: number[] = [];
  const allTimeLeadValues: number[] = [];
  const selectedBuildValues: number[] = [];
  const selectedCycleValues: number[] = [];

  const waitingItems: MetricsWaitingItem[] = [];
  const waitingDurations: number[] = [];

  const breakdownMap = new Map<
    string,
    {
      key: string;
      target: string;
      app: string;
      repo: string | null;
      train: ReleaseTrainId;
      train_label: string;
      releasedCount: number;
      waitingCount: number;
      leadValues: number[];
      buildValues: number[];
      cycleValues: number[];
    }
  >();

  const trendDays = window === "7d" ? 14 : 30;
  const trendStartMs = nowMs - (trendDays - 1) * DAY_MS;
  const dailyBuckets = new Map<string, number[]>();
  for (let i = 0; i < trendDays; i++) {
    dailyBuckets.set(utcDayKey(trendStartMs + i * DAY_MS), []);
  }

  const recentCandidates: Array<{ sortAt: number; item: MetricsRecentItem }> = [];

  for (const e of enrichedAll) {
    const bKey = `${e.target}::${e.train}`;
    let bRow = breakdownMap.get(bKey);
    if (!bRow) {
      bRow = {
        key: bKey,
        target: e.target,
        app: e.raw.app,
        repo: e.repo,
        train: e.train,
        train_label: e.trainLabel,
        releasedCount: 0,
        waitingCount: 0,
        leadValues: [],
        buildValues: [],
        cycleValues: [],
      };
      breakdownMap.set(bKey, bRow);
    }

    if (e.isWaiting && e.raw.merged_at !== null && e.waitingMs !== null) {
      bRow.waitingCount += 1;
      waitingDurations.push(e.waitingMs);
      waitingItems.push({
        chat_id: e.raw.chat_id,
        app: e.raw.app,
        target: e.target,
        repo: e.repo,
        train: e.train,
        train_label: e.trainLabel,
        headline: e.raw.headline,
        category: e.raw.category,
        area: e.raw.area,
        builder_agent: e.raw.builder_agent,
        builder_model: e.raw.builder_model,
        opened_at: e.raw.opened_at,
        merged_at: e.raw.merged_at,
        waiting_ms: e.waitingMs,
        commits: e.raw.commits,
      });
      if (e.buildMs !== null && (cutoff === null || e.raw.merged_at >= cutoff)) {
        selectedBuildValues.push(e.buildMs);
        bRow.buildValues.push(e.buildMs);
      }
      recentCandidates.push({
        sortAt: e.raw.merged_at,
        item: {
          chat_id: e.raw.chat_id,
          app: e.raw.app,
          target: e.target,
          repo: e.repo,
          train: e.train,
          train_label: e.trainLabel,
          headline: e.raw.headline,
          category: e.raw.category,
          area: e.raw.area,
          status: "waiting",
          release_tag: null,
          release_url: null,
          builder_agent: e.raw.builder_agent,
          builder_model: e.raw.builder_model,
          opened_at: e.raw.opened_at,
          merged_at: e.raw.merged_at,
          released_at: null,
          build_ms: e.buildMs,
          lead_ms: null,
          cycle_ms: null,
          waiting_ms: e.waitingMs,
          commits: e.raw.commits,
        },
      });
      continue;
    }

    // Released item
    const relAt = e.raw.released_at!;
    if (e.leadMs !== null) {
      allTimeLeadValues.push(e.leadMs);
      if (relAt >= cutoff7d) {
        last7dLeadValues.push(e.leadMs);
      }
      if (relAt >= cutoff30d) {
        last30dLeadValues.push(e.leadMs);
      }
      const dayBucket = dailyBuckets.get(utcDayKey(relAt));
      if (dayBucket) {
        dayBucket.push(e.leadMs);
      }
    }

    const inWindow = cutoff === null || relAt >= cutoff;
    if (inWindow) {
      bRow.releasedCount += 1;
      if (e.leadMs !== null) {
        selectedLeadValues.push(e.leadMs);
        bRow.leadValues.push(e.leadMs);
      }
      if (e.buildMs !== null) {
        selectedBuildValues.push(e.buildMs);
        bRow.buildValues.push(e.buildMs);
      }
      if (e.cycleMs !== null) {
        selectedCycleValues.push(e.cycleMs);
        bRow.cycleValues.push(e.cycleMs);
      }
      recentCandidates.push({
        sortAt: relAt,
        item: {
          chat_id: e.raw.chat_id,
          app: e.raw.app,
          target: e.target,
          repo: e.repo,
          train: e.train,
          train_label: e.trainLabel,
          headline: e.raw.headline,
          category: e.raw.category,
          area: e.raw.area,
          status: "released",
          release_tag: e.raw.release_tag,
          release_url: e.raw.release_url,
          builder_agent: e.raw.builder_agent,
          builder_model: e.raw.builder_model,
          opened_at: e.raw.opened_at,
          merged_at: e.raw.merged_at,
          released_at: relAt,
          build_ms: e.buildMs,
          lead_ms: e.leadMs,
          cycle_ms: e.cycleMs,
          waiting_ms: null,
          commits: e.raw.commits,
        },
      });
    }
  }

  const leadStats = computeDurationStats(selectedLeadValues);
  const last7dStats = computeDurationStats(last7dLeadValues);
  const last30dStats = computeDurationStats(last30dLeadValues);
  const allTimeStats = computeDurationStats(allTimeLeadValues);

  let trendPct: number | null = null;
  if (last7dStats.p50_ms !== null && last30dStats.p50_ms !== null && last30dStats.p50_ms > 0) {
    trendPct = Math.round(((last7dStats.p50_ms - last30dStats.p50_ms) / last30dStats.p50_ms) * 1000) / 10;
  }

  waitingItems.sort((a, b) => b.waiting_ms - a.waiting_ms || a.chat_id.localeCompare(b.chat_id));
  const waitingStats = computeDurationStats(waitingDurations);

  const breakdown: MetricsBreakdownRow[] = [...breakdownMap.values()]
    .filter((b) => b.releasedCount > 0 || b.waitingCount > 0)
    .map((b) => {
      const lt = computeDurationStats(b.leadValues);
      return {
        key: b.key,
        target: b.target,
        app: b.app,
        repo: b.repo,
        train: b.train,
        train_label: b.train_label,
        released_count: b.releasedCount,
        waiting_count: b.waitingCount,
        lead_time: lt,
        build_time: computeDurationStats(b.buildValues),
        cycle_time: computeDurationStats(b.cycleValues),
        health_band: healthBand(lt.p50_ms),
      };
    })
    .sort(
      (a, b) =>
        b.released_count + b.waiting_count - (a.released_count + a.waiting_count) ||
        a.target.localeCompare(b.target) ||
        a.train.localeCompare(b.train),
    );

  const dailyTrend: MetricsDailyPoint[] = [...dailyBuckets.entries()].map(([date, values]) => {
    const s = computeDurationStats(values);
    return { date, count: s.count, p50_ms: s.p50_ms, p90_ms: s.p90_ms };
  });

  recentCandidates.sort((a, b) => b.sortAt - a.sortAt || a.item.chat_id.localeCompare(b.item.chat_id));
  const recentItems = recentCandidates.slice(0, MAX_RECENT_ITEMS).map((c) => c.item);

  const targets = [...targetCounts.entries()]
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([target, count]) => ({ target, count }));

  const trains = (["ios", "mac", "worker", "web", "kit", "app"] as const)
    .filter((id) => (trainCounts.get(id) ?? 0) > 0)
    .map((id) => ({ id, label: TRAIN_LABELS[id], count: trainCounts.get(id) ?? 0 }));

  // Two-hop dependency pipeline metrics: tracks upstream dependency repos (e.g. shared SDKs/kits) through
  // Hop 1 (Kit Merge -> Kit Tag), Adoption Lag (Kit Tag -> Host App Bump Merged), and Hop 2 (Bump -> App Release).
  const depKitLeads: number[] = [];
  const depAdoptionLags: number[] = [];
  const depDownstreamLeads: number[] = [];
  const depTwoHopTotals: number[] = [];
  let depAwaitingKitTag = 0;
  let depAwaitingBump = 0;
  let depAwaitingAppRelease = 0;
  let depCompleted = 0;
  const depItems: DependencyHopItem[] = [];
  const depByRepo = new Map<
    string,
    {
      key: string;
      source_target: string;
      source_repo: string;
      downstream_target: string;
      downstream_repo: string;
      completedCount: number;
      inFlightCount: number;
      kitLeads: number[];
      adoptionLags: number[];
      downstreamLeads: number[];
      twoHopTotals: number[];
    }
  >();

  for (const e of enrichedAll) {
    // Direct worker/web deploys ship straight to production and do not wait on a host-app package bump.
    if (e.train === "worker" || e.train === "web") {
      continue;
    }
    const srcRepo = e.raw.source_repo ?? e.repo;
    const dstRepo =
      e.raw.downstream_repo ??
      (srcRepo && e.raw.app_repo && srcRepo.toLowerCase() !== e.raw.app_repo.toLowerCase() ? e.raw.app_repo : null);
    if (!srcRepo || !dstRepo || srcRepo.toLowerCase() === dstRepo.toLowerCase()) {
      continue;
    }
    const anchorAt = e.raw.downstream_released_at ?? e.raw.downstream_merged_at ?? e.raw.released_at ?? e.raw.merged_at;
    const isComplete = e.raw.downstream_released_at !== null && e.raw.downstream_released_at !== undefined;
    if (isComplete && cutoff !== null && anchorAt !== null && anchorAt < cutoff) {
      continue;
    }

    const kitLeadMs = safeDurationMs(e.raw.merged_at, e.raw.released_at);
    const adoptionLagMs = safeDurationMs(e.raw.released_at, e.raw.downstream_merged_at);
    const downstreamLeadMs = safeDurationMs(e.raw.downstream_merged_at, e.raw.downstream_released_at);
    const twoHopTotalMs = safeDurationMs(e.raw.merged_at, e.raw.downstream_released_at);

    let stage: DependencyHopStage;
    let waitingMs: number | null = null;
    if (isComplete) {
      stage = "released";
      depCompleted += 1;
    } else if (e.raw.downstream_merged_at !== null && e.raw.downstream_merged_at !== undefined) {
      stage = "awaiting_app_release";
      depAwaitingAppRelease += 1;
      waitingMs = Math.max(0, Math.round(nowMs - e.raw.downstream_merged_at));
    } else if (e.raw.released_at !== null && e.raw.released_at !== undefined) {
      stage = "awaiting_bump";
      depAwaitingBump += 1;
      waitingMs = Math.max(0, Math.round(nowMs - e.raw.released_at));
    } else {
      stage = "awaiting_kit_tag";
      depAwaitingKitTag += 1;
      waitingMs = e.raw.merged_at !== null ? Math.max(0, Math.round(nowMs - e.raw.merged_at)) : null;
    }

    const sourceTarget = repoShortName(srcRepo, e.target);
    const downstreamTarget = repoShortName(dstRepo, e.raw.app);
    const depKey = `${sourceTarget}->${downstreamTarget}`;
    let grp = depByRepo.get(depKey);
    if (!grp) {
      grp = {
        key: depKey,
        source_target: sourceTarget,
        source_repo: srcRepo,
        downstream_target: downstreamTarget,
        downstream_repo: dstRepo,
        completedCount: 0,
        inFlightCount: 0,
        kitLeads: [],
        adoptionLags: [],
        downstreamLeads: [],
        twoHopTotals: [],
      };
      depByRepo.set(depKey, grp);
    }
    if (isComplete) {
      grp.completedCount += 1;
    } else {
      grp.inFlightCount += 1;
    }
    if (kitLeadMs !== null) {
      depKitLeads.push(kitLeadMs);
      grp.kitLeads.push(kitLeadMs);
    }
    if (adoptionLagMs !== null) {
      depAdoptionLags.push(adoptionLagMs);
      grp.adoptionLags.push(adoptionLagMs);
    }
    if (downstreamLeadMs !== null) {
      depDownstreamLeads.push(downstreamLeadMs);
      grp.downstreamLeads.push(downstreamLeadMs);
    }
    if (twoHopTotalMs !== null) {
      depTwoHopTotals.push(twoHopTotalMs);
      grp.twoHopTotals.push(twoHopTotalMs);
    }

    depItems.push({
      chat_id: e.raw.chat_id,
      app: e.raw.app,
      headline: e.raw.headline,
      area: e.raw.area,
      source_target: sourceTarget,
      source_repo: srcRepo,
      downstream_target: downstreamTarget,
      downstream_repo: dstRepo,
      stage,
      release_tag: e.raw.release_tag,
      release_url: e.raw.release_url,
      downstream_commit_sha: e.raw.downstream_commit_sha ?? null,
      downstream_commit_url: e.raw.downstream_commit_url ?? null,
      downstream_release_tag: e.raw.downstream_release_tag ?? null,
      downstream_release_url: e.raw.downstream_release_url ?? null,
      merged_at: e.raw.merged_at,
      released_at: e.raw.released_at,
      downstream_merged_at: e.raw.downstream_merged_at ?? null,
      downstream_released_at: e.raw.downstream_released_at ?? null,
      kit_lead_ms: kitLeadMs,
      adoption_lag_ms: adoptionLagMs,
      downstream_lead_ms: downstreamLeadMs,
      two_hop_total_ms: twoHopTotalMs,
      waiting_ms: waitingMs,
    });
  }

  depItems.sort((a, b) => {
    const aOpen = a.stage !== "released" ? 0 : 1;
    const bOpen = b.stage !== "released" ? 0 : 1;
    if (aOpen !== bOpen) {
      return aOpen - bOpen;
    }
    const aAt = a.downstream_released_at ?? a.downstream_merged_at ?? a.released_at ?? a.merged_at ?? 0;
    const bAt = b.downstream_released_at ?? b.downstream_merged_at ?? b.released_at ?? b.merged_at ?? 0;
    return bAt - aAt || a.chat_id.localeCompare(b.chat_id);
  });

  const twoHopTotalStats = computeDurationStats(depTwoHopTotals);
  const dependencyHops: DependencyHopsPayload = {
    summary: {
      total_count: depItems.length,
      completed_count: depCompleted,
      awaiting_kit_tag_count: depAwaitingKitTag,
      awaiting_bump_count: depAwaitingBump,
      awaiting_app_release_count: depAwaitingAppRelease,
      kit_lead_time: computeDurationStats(depKitLeads),
      adoption_lag: computeDurationStats(depAdoptionLags),
      downstream_lead_time: computeDurationStats(depDownstreamLeads),
      two_hop_total: twoHopTotalStats,
      health_band: healthBand(twoHopTotalStats.p50_ms),
    },
    by_repo: [...depByRepo.values()]
      .map((g) => {
        const tot = computeDurationStats(g.twoHopTotals);
        return {
          key: g.key,
          source_target: g.source_target,
          source_repo: g.source_repo,
          downstream_target: g.downstream_target,
          downstream_repo: g.downstream_repo,
          completed_count: g.completedCount,
          in_flight_count: g.inFlightCount,
          kit_lead_time: computeDurationStats(g.kitLeads),
          adoption_lag: computeDurationStats(g.adoptionLags),
          downstream_lead_time: computeDurationStats(g.downstreamLeads),
          two_hop_total: tot,
          health_band: healthBand(tot.p50_ms),
        };
      })
      .sort(
        (a, b) =>
          b.completed_count + b.in_flight_count - (a.completed_count + a.in_flight_count) || a.key.localeCompare(b.key),
      ),
    items: depItems.slice(0, 40),
  };

  return {
    now_ms: nowMs,
    window,
    filters: {
      app: appFilter,
      train: trainFilter,
      include_ops: includeOps,
    },
    facets: { targets, trains },
    hero: {
      lead_time: leadStats,
      last_7d: last7dStats,
      last_30d: last30dStats,
      all_time: allTimeStats,
      trend_7d_vs_30d_pct: trendPct,
      health_band: healthBand(leadStats.p50_ms),
    },
    supporting: {
      build_time: computeDurationStats(selectedBuildValues),
      cycle_time: computeDurationStats(selectedCycleValues),
      waiting_queue: {
        count: waitingItems.length,
        oldest_wait_ms: waitingStats.max_ms,
        median_wait_ms: waitingStats.p50_ms,
        items: waitingItems,
      },
    },
    breakdown,
    dependency_hops: dependencyHops,
    daily_trend: dailyTrend,
    recent_items: recentItems,
  };
}

// --- D1 loader + GET /metrics.json -----------------------------------------------------------------------------------

interface MetricsEntryRow {
  chat_id: string;
  app: string;
  headline: string;
  category: string;
  area: string | null;
  chat_area: string | null;
  release_tag: string | null;
  release_url: string | null;
  release_published_at: number | null;
  track: string | null;
  hidden: number;
  shipped_at: number;
  opened_at: number | null;
  merged_at: number | null;
  released_at: number | null;
  builder_agent: string | null;
  builder_model: string | null;
  source_repo: string | null;
  downstream_repo: string | null;
  downstream_commit_sha: string | null;
  downstream_commit_url: string | null;
  downstream_merged_at: number | null;
  downstream_release_tag: string | null;
  downstream_release_url: string | null;
  downstream_released_at: number | null;
  chat_created_at: number;
  agent: string | null;
}

function parseStoredAgent(raw: string | null | undefined): AgentSide | null {
  if (!raw) {
    return null;
  }
  try {
    return JSON.parse(raw) as AgentSide;
  } catch {
    return null;
  }
}

/** Loads all non-echo `changelog_entries` joined with `chats` and resolves exact milestone timestamps. */
export async function loadMetricsSourceItems(
  env: FeatureKitEnv,
  apps: Record<string, AppConfig>,
): Promise<MetricsSourceItem[]> {
  const echoApps = new Set(
    Object.entries(apps)
      .filter(([, cfg]) => cfg.echo)
      .map(([slug]) => slug),
  );
  const { results } = await env.DB.prepare(
    "SELECT ce.chat_id, ce.app, ce.headline, ce.category, ce.area, ce.release_tag, ce.release_url," +
      " ce.release_published_at, ce.track, ce.hidden, ce.shipped_at, ce.opened_at, ce.merged_at," +
      " ce.released_at, ce.builder_agent, ce.builder_model," +
      " ce.source_repo, ce.downstream_repo, ce.downstream_commit_sha, ce.downstream_commit_url," +
      " ce.downstream_merged_at, ce.downstream_release_tag, ce.downstream_release_url, ce.downstream_released_at," +
      " c.created_at AS chat_created_at, c.area AS chat_area, c.agent AS agent" +
      " FROM changelog_entries ce JOIN active_chats c ON c.id = ce.chat_id" +
      " ORDER BY COALESCE(ce.released_at, ce.release_published_at, ce.merged_at, ce.shipped_at) DESC",
  ).all<MetricsEntryRow>();

  const out: MetricsSourceItem[] = [];
  for (const row of results ?? []) {
    if (echoApps.has(row.app)) {
      continue;
    }
    const agent = parseStoredAgent(row.agent);
    const shipped = agent?.shipped ? (parseShipped(agent.shipped) ?? null) : null;
    const commits = shipped?.commits ?? [];
    const openedAt = row.opened_at ?? (Number(row.chat_created_at) || null);
    const mergedAt = row.merged_at ?? (Number(row.shipped_at) || null);
    const releasedAt = row.release_tag !== null ? (row.released_at ?? row.release_published_at ?? null) : null;

    out.push({
      chat_id: row.chat_id,
      app: row.app,
      app_repo: apps[row.app]?.repo ?? null,
      headline: row.headline,
      category: row.category,
      area: row.area || row.chat_area || null,
      release_tag: row.release_tag,
      release_url: row.release_url,
      track: row.track,
      hidden: row.hidden === 1,
      opened_at: openedAt,
      merged_at: mergedAt,
      released_at: releasedAt,
      builder_agent: row.builder_agent,
      builder_model: row.builder_model,
      source_repo: row.source_repo,
      downstream_repo: row.downstream_repo,
      downstream_commit_sha: row.downstream_commit_sha,
      downstream_commit_url: row.downstream_commit_url,
      downstream_merged_at: row.downstream_merged_at,
      downstream_release_tag: row.downstream_release_tag,
      downstream_release_url: row.downstream_release_url,
      downstream_released_at: row.downstream_released_at,
      commits,
    });
  }
  return out;
}

/** Serves DORA-style Lead Time for Changes and Release Pipeline Health metrics (`GET /metrics.json`). */
export async function metricsJsonResponse(
  request: Request,
  env: FeatureKitEnv,
  apps: Record<string, AppConfig>,
  nowMs: number,
): Promise<Response> {
  const url = new URL(request.url);
  const rawApp = url.searchParams.get("app");
  const app = rawApp && rawApp !== "all" && APP_SLUG_RE.test(rawApp) ? rawApp : null;
  const rawTrain = url.searchParams.get("train");
  const train = rawTrain && TRAINS.has(rawTrain as ReleaseTrainId) ? (rawTrain as ReleaseTrainId) : null;
  const rawWindow = url.searchParams.get("window");
  const window: MetricsWindow =
    rawWindow && WINDOWS.has(rawWindow as MetricsWindow) ? (rawWindow as MetricsWindow) : "30d";
  const includeOps = url.searchParams.get("include_ops") === "1" || url.searchParams.get("include_ops") === "true";

  const items = await loadMetricsSourceItems(env, apps);
  const payload = computePipelineMetrics(items, nowMs, { app, train, window, includeOps });
  return Response.json(payload, { headers: { "Cache-Control": "no-store" } });
}

// --- Self-contained /metrics HTML UI ---------------------------------------------------------------------------------

const METRICS_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="robots" content="noindex, nofollow">
<title>FeedbackKit — Pipeline Health &amp; Lead Time Metrics</title>
<style>
  :root {
    --bg: #f6f4ef;
    --surface: #fffdf9;
    --surface-2: #efece5;
    --col-bg: #f1eee7;
    --border: #d6d1c7;
    --border-strong: #8a8378;
    --text: #1f2328;
    --text-dim: #4b5159;
    --accent: #1f4fbf;
    --accent-soft: rgba(31, 79, 191, 0.10);
    --live: #1d6b4a;
    --live-soft: rgba(29, 107, 74, 0.12);
    --warn: #9a4a00;
    --warn-soft: rgba(154, 74, 0, 0.12);
    --err: #a8261c;
    --err-soft: rgba(168, 38, 28, 0.11);
    --purple: #6436a6;
    --purple-soft: rgba(100, 54, 166, 0.11);
    --muted: #6c665d;
    --mono: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace;
    --sans: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", sans-serif;
    --shadow: 0 4px 14px rgba(31, 35, 40, 0.06);
  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-theme="light"]) {
      --bg: #17191c;
      --surface: #22252a;
      --surface-2: #2b2f36;
      --col-bg: #1c1f24;
      --border: #373c44;
      --border-strong: #7d848d;
      --text: #e1e4e8;
      --text-dim: #a6adb6;
      --accent: #8db4ff;
      --accent-soft: rgba(141, 180, 255, 0.14);
      --live: #7fd3a8;
      --live-soft: rgba(127, 211, 168, 0.14);
      --warn: #f0b35a;
      --warn-soft: rgba(240, 179, 90, 0.15);
      --err: #ff9b8f;
      --err-soft: rgba(255, 155, 143, 0.15);
      --purple: #c8a6ff;
      --purple-soft: rgba(200, 166, 255, 0.15);
      --muted: #8e96a0;
      --shadow: 0 4px 16px rgba(0, 0, 0, 0.28);
    }
  }
  :root[data-theme="dark"] {
    --bg: #17191c;
    --surface: #22252a;
    --surface-2: #2b2f36;
    --col-bg: #1c1f24;
    --border: #373c44;
    --border-strong: #7d848d;
    --text: #e1e4e8;
    --text-dim: #a6adb6;
    --accent: #8db4ff;
    --accent-soft: rgba(141, 180, 255, 0.14);
    --live: #7fd3a8;
    --live-soft: rgba(127, 211, 168, 0.14);
    --warn: #f0b35a;
    --warn-soft: rgba(240, 179, 90, 0.15);
    --err: #ff9b8f;
    --err-soft: rgba(255, 155, 143, 0.15);
    --purple: #c8a6ff;
    --purple-soft: rgba(200, 166, 255, 0.15);
    --muted: #8e96a0;
    --shadow: 0 4px 16px rgba(0, 0, 0, 0.28);
  }
  html { -webkit-text-size-adjust: 100%; text-size-adjust: 100%; }
  :root[data-size="large"] { font-size: 114%; }
  :root[data-size="huge"] { font-size: 128%; }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    font-family: var(--sans);
    font-size: 1rem;
    line-height: 1.5;
    color: var(--text);
    background: var(--bg);
    -webkit-font-smoothing: antialiased;
  }
  a:focus-visible, button:focus-visible, input:focus-visible {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }
  .shell {
    max-width: 96rem;
    margin: 0 auto;
    padding: 1.1rem max(1rem, env(safe-area-inset-right, 0px)) 3rem max(1rem, env(safe-area-inset-left, 0px));
    display: flex;
    flex-direction: column;
    gap: 1.1rem;
    min-height: 100vh;
  }
  header {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    justify-content: space-between;
    gap: 0.85rem;
    padding-bottom: 0.9rem;
    border-bottom: 1px solid var(--border);
  }
  .eyebrow {
    font-size: 0.88rem;
    font-weight: 600;
    color: var(--text-dim);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
  }
  h1 { margin: 0.25rem 0 0.15rem; font-size: 1.55rem; font-weight: 650; line-height: 1.25; }
  h2 { margin: 0; font-size: 1.12rem; font-weight: 680; line-height: 1.3; }
  .subtitle { margin: 0; font-size: 0.94rem; color: var(--text-dim); }
  .nav { display: flex; flex-wrap: wrap; gap: 0.45rem; align-items: center; }
  .size-group {
    display: inline-flex;
    border: 1px solid var(--border-strong);
    border-radius: 8px;
    overflow: hidden;
    background: var(--surface);
  }
  .size-group button.btn { border: none; border-right: 1px solid var(--border); border-radius: 0; padding: 0.4rem 0.65rem; }
  .size-group button.btn:last-child { border-right: none; }
  button.btn, a.btn {
    font-family: var(--sans);
    font-size: 0.88rem;
    font-weight: 500;
    min-height: 2.35rem;
    padding: 0.36rem 0.75rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--surface);
    color: var(--text);
    text-decoration: none;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  button.btn:hover, a.btn:hover { border-color: var(--accent); color: var(--accent); }
  button.btn[aria-pressed="true"] {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--accent);
    font-weight: 650;
  }

  .pill {
    font-size: 0.76rem;
    font-weight: 650;
    padding: 0.14rem 0.52rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    display: inline-flex;
    align-items: center;
    gap: 0.28rem;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .pill.live { border-color: var(--live); color: var(--live); background: var(--live-soft); }
  .pill.warn { border-color: var(--warn); color: var(--warn); background: var(--warn-soft); }
  .pill.accent { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
  .pill.err { border-color: var(--err); color: var(--err); background: var(--err-soft); }
  .pill.purple { border-color: var(--purple); color: var(--purple); background: var(--purple-soft); }
  .pill.muted { border-color: var(--border); color: var(--text-dim); background: var(--surface-2); }

  .auth-box {
    display: none;
    background: var(--surface);
    border: 1px solid var(--warn);
    border-radius: 10px;
    padding: 1rem 1.15rem;
  }
  .auth-box.open { display: block; }
  .auth-row { display: flex; flex-wrap: wrap; gap: 0.5rem; margin-top: 0.6rem; }
  .auth-row input {
    flex: 1 1 14rem;
    min-height: 2.5rem;
    font-family: var(--mono);
    font-size: 0.92rem;
    padding: 0.4rem 0.75rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--surface-2);
    color: var(--text);
  }

  .card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 12px;
    padding: 1rem 1.15rem;
    box-shadow: var(--shadow);
    min-width: 0;
  }
  .filters-card {
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
  }
  .filter-row {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem;
    align-items: center;
  }
  .filter-label {
    font-size: 0.75rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-dim);
    margin-right: 0.25rem;
  }

  .hero-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.35fr) minmax(0, 1fr);
    gap: 1.25rem;
    align-items: stretch;
  }
  .hero-card {
    border-top: 3px solid var(--accent);
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
  }
  .hero-kicker {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem;
    font-size: 0.82rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.05em;
    color: var(--text-dim);
  }
  .hero-value-row {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.75rem 1rem;
  }
  .hero-value {
    font-size: clamp(2.2rem, 4.4vw, 3.1rem);
    font-weight: 750;
    letter-spacing: -0.025em;
    line-height: 1.05;
    font-variant-numeric: tabular-nums;
  }
  .hero-unit-label {
    font-size: 0.9rem;
    color: var(--text-dim);
    font-weight: 500;
  }
  .hero-subgrid {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 0.65rem;
    padding-top: 0.75rem;
    border-top: 1px solid var(--border);
  }
  .sub-stat-label {
    font-size: 0.74rem;
    font-weight: 650;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-dim);
  }
  .sub-stat-val {
    font-size: 1.15rem;
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    margin-top: 0.12rem;
  }
  .sub-stat-note {
    font-size: 0.76rem;
    color: var(--text-dim);
    font-variant-numeric: tabular-nums;
  }

  .chart-card {
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    gap: 0.55rem;
  }
  .chart-head {
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    align-items: baseline;
    gap: 0.4rem;
  }
  .chart-wrap {
    width: 100%;
    min-height: 9.5rem;
    display: flex;
    align-items: flex-end;
  }
  .chart-wrap svg {
    width: 100%;
    height: auto;
    display: block;
    overflow: visible;
  }

  .kpi-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 1rem;
  }
  .kpi-card {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .kpi-title {
    font-size: 0.78rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-dim);
  }
  .kpi-big {
    font-size: 1.75rem;
    font-weight: 730;
    font-variant-numeric: tabular-nums;
    line-height: 1.15;
  }
  .kpi-foot {
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem 0.75rem;
    font-size: 0.82rem;
    color: var(--text-dim);
    font-variant-numeric: tabular-nums;
  }

  .section-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
    margin-bottom: 0.75rem;
  }
  .meta-line { font-size: 0.84rem; color: var(--text-dim); font-variant-numeric: tabular-nums; }

  .breakdown-list {
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
  }
  .breakdown-row {
    display: grid;
    grid-template-columns: minmax(13rem, 1.05fr) minmax(11rem, 1.85fr) 21rem;
    gap: 0.75rem 1rem;
    align-items: center;
    padding: 0.7rem 0.85rem;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--col-bg);
    cursor: pointer;
    text-align: left;
    width: 100%;
    min-width: 0;
    font-family: var(--sans);
    color: var(--text);
  }
  .breakdown-row:hover { border-color: var(--accent); background: var(--surface); }
  .breakdown-name {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.35rem;
    font-weight: 650;
    font-size: 0.94rem;
  }
  .bar-track {
    position: relative;
    height: 0.85rem;
    border-radius: 999px;
    background: var(--surface-2);
    border: 1px solid var(--border);
    overflow: hidden;
  }
  .bar-p90 {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: 999px;
    opacity: 0.28;
  }
  .bar-p50 {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: 999px;
  }
  .bar-elite { background: var(--live); }
  .bar-healthy { background: var(--accent); }
  .bar-moderate { background: var(--warn); }
  .bar-slow { background: var(--err); }
  .bar-unknown { background: var(--muted); }
  .breakdown-nums {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem 0.65rem;
    font-size: 0.82rem;
    font-variant-numeric: tabular-nums;
    justify-content: flex-end;
  }

  .queue-list {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .queue-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem 0.65rem;
    padding: 0.65rem 0.85rem;
    border-radius: 10px;
    border: 1px solid var(--border);
    background: var(--col-bg);
  }
  .queue-title {
    font-weight: 620;
    font-size: 0.94rem;
    color: var(--text);
    text-decoration: none;
    overflow-wrap: anywhere;
  }
  .queue-title:hover { color: var(--accent); text-decoration: underline; }
  .queue-actions {
    margin-left: auto;
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.35rem;
  }

  .table-wrap {
    width: 100%;
    overflow-x: auto;
  }
  table.recent-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.88rem;
  }
  table.recent-table th {
    text-align: left;
    font-size: 0.74rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-dim);
    padding: 0.55rem 0.65rem;
    border-bottom: 2px solid var(--border);
    white-space: nowrap;
  }
  table.recent-table td {
    padding: 0.62rem 0.65rem;
    border-bottom: 1px solid var(--border);
    vertical-align: middle;
  }
  table.recent-table tr:last-child td { border-bottom: none; }
  .num-cell {
    font-family: var(--mono);
    font-size: 0.82rem;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .feature-cell {
    display: flex;
    flex-direction: column;
    gap: 0.22rem;
    min-width: 14rem;
  }
  .feature-link {
    font-weight: 620;
    color: var(--text);
    text-decoration: none;
    overflow-wrap: anywhere;
  }
  .feature-link:hover { color: var(--accent); text-decoration: underline; }
  .feature-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.3rem;
    font-size: 0.76rem;
    color: var(--text-dim);
  }
  .chip-link {
    font-family: var(--mono);
    font-size: 0.74rem;
    font-weight: 600;
    padding: 0.12rem 0.44rem;
    border-radius: 6px;
    border: 1px solid var(--border-strong);
    background: var(--surface-2);
    color: var(--text);
    text-decoration: none;
  }
  .chip-link.green { border-color: var(--live); background: var(--live-soft); color: var(--live); }
  .chip-link.accent { border-color: var(--accent); background: var(--accent-soft); color: var(--accent); }
  .chip-link:hover { text-decoration: underline; }

  .empty-box {
    border: 1px dashed var(--border-strong);
    border-radius: 10px;
    padding: 1.5rem 1rem;
    text-align: center;
    color: var(--text-dim);
    font-size: 0.92rem;
  }

  .hop-flow {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 0.7rem;
    margin-bottom: 0.95rem;
  }
  .hop-stage {
    background: var(--col-bg);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 0.7rem 0.85rem;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }
  .hop-stage.total {
    border-color: var(--accent);
    background: var(--accent-soft);
  }
  .hop-stage-kicker {
    font-size: 0.72rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-dim);
    display: flex;
    align-items: center;
    gap: 0.35rem;
  }
  .hop-dot {
    width: 0.55rem;
    height: 0.55rem;
    border-radius: 999px;
    display: inline-block;
    flex-shrink: 0;
  }
  .hop-dot.kit { background: var(--accent); }
  .hop-dot.lag { background: var(--purple); }
  .hop-dot.app { background: var(--live); }
  .hop-stage-val {
    font-size: 1.35rem;
    font-weight: 730;
    font-variant-numeric: tabular-nums;
    line-height: 1.15;
  }
  .hop-stage-note {
    font-size: 0.76rem;
    color: var(--text-dim);
    font-variant-numeric: tabular-nums;
  }
  .hop-stack {
    display: flex;
    height: 0.85rem;
    border-radius: 999px;
    background: var(--surface-2);
    border: 1px solid var(--border);
    overflow: hidden;
  }
  .hop-seg-kit { background: var(--accent); height: 100%; }
  .hop-seg-lag { background: var(--purple); height: 100%; }
  .hop-seg-app { background: var(--live); height: 100%; }
  .hop-row {
    display: grid;
    grid-template-columns: minmax(14rem, 1.15fr) minmax(10rem, 1.65fr) 23rem;
    gap: 0.65rem 1rem;
    align-items: center;
    padding: 0.68rem 0.85rem;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--col-bg);
  }
  .hop-items-wrap {
    margin-top: 0.9rem;
    padding-top: 0.85rem;
    border-top: 1px solid var(--border);
  }

  @media (max-width: 960px) {
    .hero-grid { grid-template-columns: minmax(0, 1fr); }
    .kpi-grid { grid-template-columns: minmax(0, 1fr); }
    .hero-subgrid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
    .hop-flow { grid-template-columns: repeat(2, minmax(0, 1fr)); }
    .breakdown-row, .hop-row { grid-template-columns: minmax(0, 1fr); }
    .breakdown-nums { justify-content: flex-start; }
  }
  @media (max-width: 720px) {
    .shell { padding-left: 0.75rem; padding-right: 0.75rem; }
    .card { padding: 0.85rem 0.9rem; }
    .chart-wrap svg { overflow: hidden; }
    table.recent-table thead { display: none; }
    table.recent-table, table.recent-table tbody, table.recent-table tr, table.recent-table td { display: block; width: 100%; }
    table.recent-table tr {
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 0.65rem 0.75rem;
      margin-bottom: 0.6rem;
      background: var(--col-bg);
    }
    table.recent-table td { border: none; padding: 0.22rem 0; }
    table.recent-table td[data-label]::before {
      content: attr(data-label) " ";
      font-family: var(--sans);
      font-size: 0.74rem;
      font-weight: 700;
      text-transform: uppercase;
      color: var(--text-dim);
      margin-right: 0.35rem;
    }
    .feature-cell { min-width: 0; }
    .queue-actions { margin-left: 0; }
  }
</style>
</head>
<body>
<div class="shell">
  <header>
    <div>
      <div class="eyebrow">
        <span>FeedbackKit · Release Pipeline Health</span>
        <span class="pill accent" id="healthBadge">Loading…</span>
      </div>
      <h1>Lead Time &amp; Pipeline Metrics</h1>
      <p class="subtitle">DORA-style Lead Time for Changes: how long it takes from <strong>Merged to main</strong> until a downloadable release build is cut.</p>
    </div>
    <nav class="nav" aria-label="Dashboard navigation">
      <a class="btn" href="/board">Kanban Board</a>
      <a class="btn" href="/changelog">Changelog</a>
      <a class="btn" href="/models">Models</a>
      <a class="btn" href="/about">System Tree</a>
      <a class="btn" href="/about/threads">Live Threads</a>
      <a class="btn" href="/about/worldview">Mental Model</a>
      <div class="size-group" role="group" aria-label="Text size">
        <button class="btn size-btn" data-size="normal" aria-pressed="true" type="button">A</button>
        <button class="btn size-btn" data-size="large" aria-pressed="false" type="button">A+</button>
        <button class="btn size-btn" data-size="huge" aria-pressed="false" type="button">A++</button>
      </div>
      <button class="btn" id="themeBtn" type="button">Theme</button>
    </nav>
  </header>

  <section class="auth-box" id="authBox" aria-label="Unlock metrics">
    <strong>Sign in required for pipeline metrics</strong>
    <p class="subtitle">Behind Cloudflare Access this unlocks automatically. Outside Access, enter your runner or admin token once (kept only in this browser).</p>
    <div class="auth-row">
      <input type="password" id="tokenInput" placeholder="Runner or Admin token…"/>
      <button class="btn" id="unlockBtn" type="button">Unlock</button>
    </div>
  </section>

  <section class="card filters-card" aria-label="Metrics filters">
    <div class="filter-row" id="windowFilters"></div>
    <div class="filter-row" id="targetFilters"></div>
    <div class="filter-row" id="trainFilters"></div>
  </section>

  <section class="hero-grid" aria-label="Lead Time for Changes overview">
    <div class="card hero-card">
      <div class="hero-kicker">
        <span>Hero Metric · Lead Time for Changes</span>
        <span class="pill muted">Merged to main → Release cut</span>
      </div>
      <div class="hero-value-row">
        <span class="hero-value" id="heroP50">—</span>
        <span class="hero-unit-label">median (p50)</span>
        <span class="pill muted" id="heroBandPill">—</span>
        <span class="pill muted" id="heroTrendPill" style="display:none"></span>
      </div>
      <div class="hero-subgrid">
        <div>
          <div class="sub-stat-label">p90 Lead Time</div>
          <div class="sub-stat-val" id="heroP90">—</div>
          <div class="sub-stat-note" id="heroMax">—</div>
        </div>
        <div>
          <div class="sub-stat-label">Mean Lead Time</div>
          <div class="sub-stat-val" id="heroMean">—</div>
          <div class="sub-stat-note" id="heroMin">—</div>
        </div>
        <div>
          <div class="sub-stat-label">Last 7 Days p50</div>
          <div class="sub-stat-val" id="hero7d">—</div>
          <div class="sub-stat-note" id="hero7dCount">—</div>
        </div>
        <div>
          <div class="sub-stat-label">Last 30 Days p50</div>
          <div class="sub-stat-val" id="hero30d">—</div>
          <div class="sub-stat-note" id="hero30dCount">—</div>
        </div>
      </div>
    </div>

    <div class="card chart-card">
      <div class="chart-head">
        <h2>Daily Median Lead Time</h2>
        <span class="meta-line" id="trendCaption">Recent releases</span>
      </div>
      <div class="chart-wrap" id="trendChart"></div>
      <div class="meta-line" id="trendLegend">Each bar is a UTC day's median merge-to-release time; hover for exact counts &amp; p90.</div>
    </div>
  </section>

  <section class="kpi-grid" aria-label="Supporting pipeline metrics">
    <div class="card kpi-card">
      <div class="kpi-title">Fix / Build Time · Opened → Merged</div>
      <div class="kpi-big" id="buildP50">—</div>
      <div class="kpi-foot" id="buildMeta">Loading…</div>
    </div>
    <div class="card kpi-card">
      <div class="kpi-title">End-to-End Cycle · Opened → Released</div>
      <div class="kpi-big" id="cycleP50">—</div>
      <div class="kpi-foot" id="cycleMeta">Loading…</div>
    </div>
    <div class="card kpi-card">
      <div class="kpi-title">Waiting for Release · Merged on main</div>
      <div class="kpi-big" id="waitingCount">—</div>
      <div class="kpi-foot" id="waitingMeta">Loading…</div>
    </div>
  </section>

  <section class="card" aria-label="Per-app and release-train breakdown">
    <div class="section-head">
      <div>
        <h2>Breakdown by App &amp; Release Train</h2>
        <p class="subtitle">Separates app builds (<code>ios-v*</code>, <code>mac-*</code>), shared libraries (<code>Kit / Package</code>), and Worker deploys (<code>worker-v*</code>). Click a row to filter.</p>
      </div>
      <span class="meta-line" id="breakdownMeta">Solid bar = p50 · Translucent bar = p90</span>
    </div>
    <div class="breakdown-list" id="breakdownList"></div>
  </section>

  <section class="card" id="depHopsSection" aria-label="Two-hop dependency release pipeline">
    <div class="section-head">
      <div>
        <h2>Two-Hop Dependency Pipeline (Kit → Bump → App Release)</h2>
        <p class="subtitle">End-to-end delivery time when a fix lands in a shared dependency repo: <strong>Kit Merge → Kit Tag → Host App Bump Merged → App Release Cut</strong>.</p>
      </div>
      <span class="pill muted" id="depHopsBadge">0 tracked</span>
    </div>
    <div class="hop-flow" id="depHopFlow"></div>
    <div class="breakdown-list" id="depHopRepos"></div>
    <div class="hop-items-wrap" id="depHopItemsWrap"></div>
  </section>

  <section class="card" aria-label="Waiting for release queue">
    <div class="section-head">
      <div>
        <h2>Waiting for Release Queue</h2>
        <p class="subtitle">Changes landed on <code>main</code> that have not yet been included in a published GitHub Release, oldest first.</p>
      </div>
      <span class="pill muted" id="queueBadge">0 waiting</span>
    </div>
    <div class="queue-list" id="waitingList"></div>
  </section>

  <section class="card" aria-label="Recent shipped items">
    <div class="section-head">
      <div>
        <h2>Recent Shipped Items</h2>
        <p class="subtitle">Exact <code>opened → merged → released</code> durations for every recent feature and fix.</p>
      </div>
      <span class="meta-line" id="recentMeta">0 items</span>
    </div>
    <div class="table-wrap" id="recentWrap"></div>
  </section>
</div>

<script>
const TOKEN_KEY = "fk_about_inspect_token";
const SIZE_KEY = "fk_text_size";
const params = new URLSearchParams(window.location.search);

let STATE = {
  window: params.get("window") || "30d",
  app: params.get("app") || "all",
  train: params.get("train") || "",
  includeOps: params.get("include_ops") === "1",
};
let PAYLOAD = null;

function getToken() { try { return localStorage.getItem(TOKEN_KEY) || ""; } catch { return ""; } }
function authHeaders() { const t = getToken(); return t ? { Authorization: "Bearer " + t } : {}; }
function esc(s) {
  return String(s ?? "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
}
function formatAppName(slug) {
  return String(slug || "").split("-").map((p) => (p === "prhub" ? "PR Hub" : p.charAt(0).toUpperCase() + p.slice(1))).join(" ");
}
function fmtDur(ms) {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "—";
  const mins = Math.round(ms / 60000);
  if (mins < 1) return "<1m";
  if (mins < 60) return mins + "m";
  const hours = Math.floor(mins / 60);
  const remM = mins % 60;
  if (hours < 24) return remM ? (hours + "h " + remM + "m") : (hours + "h");
  const days = Math.floor(hours / 24);
  const remH = hours % 24;
  return remH ? (days + "d " + remH + "h") : (days + "d");
}
function fmtDateTime(ms) {
  if (!ms) return "—";
  return new Date(ms).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}
function bandMeta(band) {
  switch (band) {
    case "elite": return ["live", "Elite · <1h"];
    case "healthy": return ["accent", "Healthy · <6h"];
    case "moderate": return ["warn", "Moderate · <24h"];
    case "slow": return ["err", "Needs Attention · 24h+"];
    default: return ["muted", "No data"];
  }
}
function leadPillClass(ms) {
  if (ms === null || ms === undefined) return "muted";
  if (ms < 3600000) return "live";
  if (ms < 6 * 3600000) return "accent";
  if (ms < 24 * 3600000) return "warn";
  return "err";
}
function fmtBuilder(agent, model) {
  const a = String(agent || "").trim().toLowerCase();
  const m = String(model || "").trim();
  if (!a && !m) return "";
  const agentName = a === "agy" ? "Antigravity" : a === "claude" ? "Claude" : a === "codex" ? "Codex" : (a ? a.charAt(0).toUpperCase() + a.slice(1) : "");
  if (!m) return agentName;
  const cleanModel = m
    .replace(/^claude-/i, "")
    .replace(/-codex$/i, "")
    .replace(/(\\d)-(\\d)/g, "$1.$2")
    .replace(/^gpt-/i, "GPT-")
    .replace(/-(xhigh|high|medium|low)$/i, (_, lvl) => " (" + lvl.charAt(0).toUpperCase() + lvl.slice(1) + ")")
    .replace(/-/g, " ")
    .replace(/(^|\\s)([a-z])/g, (_, sp, ch) => sp + ch.toUpperCase());
  return agentName ? (agentName + " · " + cleanModel) : cleanModel;
}
function syncQueryUrl() {
  const url = new URL(window.location.href);
  const setOrDel = (k, v) => { if (v) url.searchParams.set(k, v); else url.searchParams.delete(k); };
  setOrDel("window", STATE.window === "30d" ? "" : STATE.window);
  setOrDel("app", STATE.app === "all" ? "" : STATE.app);
  setOrDel("train", STATE.train);
  setOrDel("include_ops", STATE.includeOps ? "1" : "");
  window.history.replaceState(null, "", url.toString());
}
function buildApiUrl() {
  const qs = new URLSearchParams();
  qs.set("window", STATE.window);
  if (STATE.app && STATE.app !== "all") qs.set("app", STATE.app);
  if (STATE.train) qs.set("train", STATE.train);
  if (STATE.includeOps) qs.set("include_ops", "1");
  return "/metrics.json?" + qs.toString();
}
function renderFilters() {
  const windows = [
    ["7d", "Last 7 days"],
    ["30d", "Last 30 days"],
    ["90d", "Last 90 days"],
    ["all", "All time"],
  ];
  const winEl = document.getElementById("windowFilters");
  winEl.innerHTML = '<span class="filter-label">Window</span>' +
    windows.map(([id, label]) =>
      '<button class="btn" data-window="' + id + '" aria-pressed="' + (STATE.window === id) + '" type="button">' + label + '</button>'
    ).join("") +
    '<button class="btn" id="includeOpsBtn" style="margin-left:auto" aria-pressed="' + STATE.includeOps + '" type="button">Show Release Ops</button>';
  winEl.querySelectorAll("button[data-window]").forEach((btn) => {
    btn.addEventListener("click", () => { STATE.window = btn.dataset.window; syncQueryUrl(); load(); });
  });
  document.getElementById("includeOpsBtn").addEventListener("click", () => {
    STATE.includeOps = !STATE.includeOps; syncQueryUrl(); load();
  });

  const targets = (PAYLOAD && PAYLOAD.facets && PAYLOAD.facets.targets) || [];
  const totalTargets = targets.reduce((acc, t) => acc + t.count, 0);
  const targetEl = document.getElementById("targetFilters");
  targetEl.innerHTML = '<span class="filter-label">App</span>' +
    '<button class="btn" data-app="all" aria-pressed="' + (STATE.app === "all") + '" type="button">All (' + totalTargets + ')</button>' +
    targets.map((t) =>
      '<button class="btn" data-app="' + esc(t.target) + '" aria-pressed="' + (STATE.app === t.target) + '" type="button">' +
      esc(formatAppName(t.target)) + ' (' + t.count + ')</button>'
    ).join("");
  targetEl.querySelectorAll("button[data-app]").forEach((btn) => {
    btn.addEventListener("click", () => { STATE.app = btn.dataset.app; syncQueryUrl(); load(); });
  });

  const trains = (PAYLOAD && PAYLOAD.facets && PAYLOAD.facets.trains) || [];
  const trainEl = document.getElementById("trainFilters");
  trainEl.innerHTML = '<span class="filter-label">Release Train</span>' +
    '<button class="btn" data-train="" aria-pressed="' + (!STATE.train) + '" type="button">All Trains</button>' +
    trains.map((t) =>
      '<button class="btn" data-train="' + esc(t.id) + '" aria-pressed="' + (STATE.train === t.id) + '" type="button">' +
      esc(t.label) + ' (' + t.count + ')</button>'
    ).join("");
  trainEl.querySelectorAll("button[data-train]").forEach((btn) => {
    btn.addEventListener("click", () => { STATE.train = btn.dataset.train; syncQueryUrl(); load(); });
  });
}
function renderTrendChart(points) {
  const wrap = document.getElementById("trendChart");
  const active = (points || []).filter((p) => p.p50_ms !== null);
  document.getElementById("trendCaption").textContent = active.length + " release day(s) in last " + (points || []).length + "d";
  if (!points || !points.length || !active.length) {
    wrap.innerHTML = '<div class="empty-box" style="width:100%">No released builds in this period yet.</div>';
    return;
  }
  const maxMs = Math.max(3600000, ...active.map((p) => p.p50_ms || 0));
  const w = 520;
  const h = 148;
  const padT = 14;
  const padB = 22;
  const plotH = h - padT - padB;
  const slot = w / points.length;
  const barW = Math.max(4, Math.min(18, slot * 0.68));

  const guides = [0.25, 0.5, 0.75, 1].map((frac) => {
    const y = padT + plotH * (1 - frac);
    return '<line x1="0" y1="' + y.toFixed(1) + '" x2="' + w + '" y2="' + y.toFixed(1) + '" stroke="var(--border)" stroke-dasharray="3 3" stroke-width="1"/>';
  }).join("");

  const bars = points.map((p, idx) => {
    const x = idx * slot + (slot - barW) / 2;
    if (p.p50_ms === null) {
      return '<rect x="' + x.toFixed(1) + '" y="' + (padT + plotH - 2).toFixed(1) + '" width="' + barW.toFixed(1) + '" height="2" rx="1" fill="var(--border)" opacity="0.5"><title>' + esc(p.date) + ': no releases</title></rect>';
    }
    const bh = Math.max(4, (p.p50_ms / maxMs) * plotH);
    const y = padT + plotH - bh;
    const cls = p.p50_ms < 3600000 ? "var(--live)" : p.p50_ms < 6 * 3600000 ? "var(--accent)" : p.p50_ms < 24 * 3600000 ? "var(--warn)" : "var(--err)";
    const tip = p.date + ": p50 " + fmtDur(p.p50_ms) + " · p90 " + fmtDur(p.p90_ms) + " (" + p.count + " released)";
    return '<rect x="' + x.toFixed(1) + '" y="' + y.toFixed(1) + '" width="' + barW.toFixed(1) + '" height="' + bh.toFixed(1) + '" rx="3" fill="' + cls + '"><title>' + esc(tip) + '</title></rect>';
  }).join("");

  const firstLbl = points[0].date.slice(5);
  const midLbl = points[Math.floor(points.length / 2)].date.slice(5);
  const lastLbl = points[points.length - 1].date.slice(5);
  const labels =
    '<text x="0" y="' + (h - 4) + '" fill="var(--text-dim)" font-size="11" font-family="var(--mono)">' + esc(firstLbl) + '</text>' +
    '<text x="' + (w / 2).toFixed(1) + '" y="' + (h - 4) + '" text-anchor="middle" fill="var(--text-dim)" font-size="11" font-family="var(--mono)">' + esc(midLbl) + '</text>' +
    '<text x="' + w + '" y="' + (h - 4) + '" text-anchor="end" fill="var(--text-dim)" font-size="11" font-family="var(--mono)">' + esc(lastLbl) + '</text>' +
    '<text x="' + w + '" y="' + (padT - 3) + '" text-anchor="end" fill="var(--text-dim)" font-size="10.5" font-family="var(--mono)">max ' + esc(fmtDur(maxMs)) + '</text>';

  wrap.innerHTML = '<svg viewBox="0 0 ' + w + ' ' + h + '" role="img" aria-label="Daily median lead time bar chart">' + guides + bars + labels + '</svg>';
}
function renderDashboard() {
  if (!PAYLOAD) return;
  const hero = PAYLOAD.hero;
  const sup = PAYLOAD.supporting;
  const [bCls, bLabel] = bandMeta(hero.health_band);

  const hBadge = document.getElementById("healthBadge");
  hBadge.className = "pill " + bCls;
  hBadge.textContent = hero.lead_time.p50_ms !== null ? ("p50 " + fmtDur(hero.lead_time.p50_ms) + " · " + bLabel) : bLabel;

  document.getElementById("heroP50").textContent = fmtDur(hero.lead_time.p50_ms);
  const bandPill = document.getElementById("heroBandPill");
  bandPill.className = "pill " + bCls;
  bandPill.textContent = bLabel;

  const trendPill = document.getElementById("heroTrendPill");
  if (hero.trend_7d_vs_30d_pct !== null) {
    trendPill.style.display = "inline-flex";
    const faster = hero.trend_7d_vs_30d_pct <= 0;
    trendPill.className = "pill " + (faster ? "live" : "warn");
    const absPct = Math.abs(hero.trend_7d_vs_30d_pct).toFixed(1);
    trendPill.textContent = (faster ? "↓ " : "↑ ") + absPct + "% vs 30d";
  } else {
    trendPill.style.display = "none";
  }

  document.getElementById("heroP90").textContent = fmtDur(hero.lead_time.p90_ms);
  document.getElementById("heroMax").textContent = hero.lead_time.max_ms !== null ? ("max " + fmtDur(hero.lead_time.max_ms)) : "—";
  document.getElementById("heroMean").textContent = fmtDur(hero.lead_time.mean_ms);
  document.getElementById("heroMin").textContent = hero.lead_time.min_ms !== null ? ("min " + fmtDur(hero.lead_time.min_ms) + " · n=" + hero.lead_time.count) : "n=0";
  document.getElementById("hero7d").textContent = fmtDur(hero.last_7d.p50_ms);
  document.getElementById("hero7dCount").textContent = hero.last_7d.count + " released";
  document.getElementById("hero30d").textContent = fmtDur(hero.last_30d.p50_ms);
  document.getElementById("hero30dCount").textContent = hero.last_30d.count + " released";

  renderTrendChart(PAYLOAD.daily_trend);

  document.getElementById("buildP50").textContent = fmtDur(sup.build_time.p50_ms);
  document.getElementById("buildMeta").innerHTML =
    '<span>p90 <strong>' + esc(fmtDur(sup.build_time.p90_ms)) + '</strong></span>' +
    '<span>mean <strong>' + esc(fmtDur(sup.build_time.mean_ms)) + '</strong></span>' +
    '<span>n=' + sup.build_time.count + '</span>';

  document.getElementById("cycleP50").textContent = fmtDur(sup.cycle_time.p50_ms);
  document.getElementById("cycleMeta").innerHTML =
    '<span>p90 <strong>' + esc(fmtDur(sup.cycle_time.p90_ms)) + '</strong></span>' +
    '<span>mean <strong>' + esc(fmtDur(sup.cycle_time.mean_ms)) + '</strong></span>' +
    '<span>n=' + sup.cycle_time.count + '</span>';

  document.getElementById("waitingCount").textContent = String(sup.waiting_queue.count);
  document.getElementById("waitingMeta").innerHTML = sup.waiting_queue.count > 0
    ? ('<span>oldest <strong>' + esc(fmtDur(sup.waiting_queue.oldest_wait_ms)) + '</strong></span>' +
       '<span>median <strong>' + esc(fmtDur(sup.waiting_queue.median_wait_ms)) + '</strong></span>')
    : '<span class="pill live">Queue clear</span>';

  // Breakdown
  const bdEl = document.getElementById("breakdownList");
  const rows = PAYLOAD.breakdown || [];
  if (!rows.length) {
    bdEl.innerHTML = '<div class="empty-box">No release-train data for the active filters.</div>';
  } else {
    const scaleMax = Math.max(3600000, ...rows.map((r) => r.lead_time.p90_ms || r.lead_time.p50_ms || 0));
    bdEl.innerHTML = rows.map((r) => {
      const p50Pct = r.lead_time.p50_ms !== null ? Math.max(3, Math.min(100, (r.lead_time.p50_ms / scaleMax) * 100)) : 0;
      const p90Pct = r.lead_time.p90_ms !== null ? Math.max(p50Pct, Math.min(100, (r.lead_time.p90_ms / scaleMax) * 100)) : 0;
      const [rCls] = bandMeta(r.health_band);
      return '<button class="breakdown-row" type="button" data-filter-target="' + esc(r.target) + '" data-filter-train="' + esc(r.train) + '">' +
        '<div class="breakdown-name">' +
          '<span>' + esc(formatAppName(r.target)) + '</span>' +
          '<span class="pill muted">' + esc(r.train_label) + '</span>' +
          (r.waiting_count > 0 ? '<span class="pill warn">' + r.waiting_count + ' waiting</span>' : '') +
        '</div>' +
        '<div class="bar-track" aria-hidden="true">' +
          '<div class="bar-p90 bar-' + esc(r.health_band) + '" style="width:' + p90Pct.toFixed(1) + '%"></div>' +
          '<div class="bar-p50 bar-' + esc(r.health_band) + '" style="width:' + p50Pct.toFixed(1) + '%"></div>' +
        '</div>' +
        '<div class="breakdown-nums">' +
          '<span class="pill ' + rCls + '">p50 ' + esc(fmtDur(r.lead_time.p50_ms)) + '</span>' +
          '<span>p90 ' + esc(fmtDur(r.lead_time.p90_ms)) + '</span>' +
          '<span>build ' + esc(fmtDur(r.build_time.p50_ms)) + '</span>' +
          '<span>' + r.released_count + ' rel</span>' +
        '</div></button>';
    }).join("");
    bdEl.querySelectorAll("button[data-filter-target]").forEach((btn) => {
      btn.addEventListener("click", () => {
        STATE.app = btn.dataset.filterTarget;
        STATE.train = btn.dataset.filterTrain;
        syncQueryUrl();
        load();
      });
    });
  }

  // Two-hop dependency pipeline
  renderDependencyHops(PAYLOAD.dependency_hops);

  // Waiting queue
  const qBadge = document.getElementById("queueBadge");
  qBadge.textContent = sup.waiting_queue.count + " waiting";
  qBadge.className = "pill " + (sup.waiting_queue.count === 0 ? "live" : (sup.waiting_queue.oldest_wait_ms > 24 * 3600000 ? "err" : "warn"));
  const qEl = document.getElementById("waitingList");
  if (!sup.waiting_queue.items.length) {
    qEl.innerHTML = '<div class="empty-box">Every merged change is already in a cut release.</div>';
  } else {
    qEl.innerHTML = sup.waiting_queue.items.map((w) => {
      const waitCls = leadPillClass(w.waiting_ms);
      const bLbl = fmtBuilder(w.builder_agent, w.builder_model);
      const commitChip = (w.commits && w.commits[0])
        ? '<a class="chip-link" href="' + esc(w.commits[0].url) + '" target="_blank" rel="noopener noreferrer">' + esc(w.commits[0].sha.slice(0, 7)) + ' ↗</a>'
        : '';
      return '<div class="queue-row">' +
        '<span class="pill ' + waitCls + '">waiting ' + esc(fmtDur(w.waiting_ms)) + '</span>' +
        '<span class="pill muted">' + esc(formatAppName(w.target)) + ' · ' + esc(w.train_label) + '</span>' +
        (w.area ? '<span class="pill purple">' + esc(w.area) + '</span>' : '') +
        '<a class="queue-title" href="/changelog#' + esc(w.chat_id) + '">' + esc(w.headline) + '</a>' +
        (bLbl ? '<span class="pill muted">' + esc(bLbl) + '</span>' : '') +
        '<span class="queue-actions">' +
          commitChip +
          '<a class="chip-link accent" href="/board?app=' + encodeURIComponent(w.app) + '&chat=' + encodeURIComponent(w.chat_id) + '">Board ↗</a>' +
        '</span></div>';
    }).join("");
  }

  // Recent items table
  const rec = PAYLOAD.recent_items || [];
  document.getElementById("recentMeta").textContent = rec.length + " recent item(s)";
  const rWrap = document.getElementById("recentWrap");
  if (!rec.length) {
    rWrap.innerHTML = '<div class="empty-box">No shipped items match the selected filters.</div>';
  } else {
    rWrap.innerHTML = '<table class="recent-table"><thead><tr>' +
      '<th>Feature</th><th>Release / Train</th><th>Builder</th>' +
      '<th>Build (Open → Merge)</th><th>Lead (Merge → Release)</th><th>Cycle (Open → Release)</th>' +
      '</tr></thead><tbody>' +
      rec.map((item) => {
        const bLbl = fmtBuilder(item.builder_agent, item.builder_model);
        const relCell = item.release_tag
          ? (item.release_url
              ? '<a class="chip-link green" href="' + esc(item.release_url) + '" target="_blank" rel="noopener noreferrer">' + esc(item.release_tag) + ' ↗</a>'
              : '<span class="pill live">' + esc(item.release_tag) + '</span>')
          : '<span class="pill warn">Waiting on main</span>';
        const leadCell = item.status === "released"
          ? '<span class="pill ' + leadPillClass(item.lead_ms) + '" title="Merged ' + esc(fmtDateTime(item.merged_at)) + ' → Released ' + esc(fmtDateTime(item.released_at)) + '">' + esc(fmtDur(item.lead_ms)) + '</span>'
          : '<span class="pill ' + leadPillClass(item.waiting_ms) + '" title="Merged ' + esc(fmtDateTime(item.merged_at)) + '">+' + esc(fmtDur(item.waiting_ms)) + '</span>';
        return '<tr>' +
          '<td><div class="feature-cell">' +
            '<a class="feature-link" href="/changelog#' + esc(item.chat_id) + '">' + esc(item.headline) + '</a>' +
            '<div class="feature-meta">' +
              '<span>' + esc(formatAppName(item.target)) + '</span>' +
              (item.area ? '<span class="pill purple">' + esc(item.area) + '</span>' : '') +
              '<span>' + esc(fmtDateTime(item.released_at || item.merged_at)) + '</span>' +
            '</div>' +
          '</div></td>' +
          '<td data-label="Release">' + relCell + ' <span class="pill muted">' + esc(item.train_label) + '</span></td>' +
          '<td data-label="Builder">' + (bLbl ? '<span class="pill muted">' + esc(bLbl) + '</span>' : '<span class="meta-line">—</span>') + '</td>' +
          '<td class="num-cell" data-label="Build" title="Opened ' + esc(fmtDateTime(item.opened_at)) + '">' + esc(fmtDur(item.build_ms)) + '</td>' +
          '<td class="num-cell" data-label="Lead">' + leadCell + '</td>' +
          '<td class="num-cell" data-label="Cycle">' + esc(fmtDur(item.cycle_ms)) + '</td>' +
          '</tr>';
      }).join("") +
      '</tbody></table>';
  }
}

function renderDependencyHops(dh) {
  const sec = document.getElementById("depHopsSection");
  const badge = document.getElementById("depHopsBadge");
  const flow = document.getElementById("depHopFlow");
  const reposEl = document.getElementById("depHopRepos");
  const itemsWrap = document.getElementById("depHopItemsWrap");
  if (!dh || !dh.summary || dh.summary.total_count === 0) {
    badge.className = "pill muted";
    badge.textContent = "0 tracked";
    flow.innerHTML = "";
    reposEl.innerHTML = '<div class="empty-box">No cross-repo dependency releases in the active filters.</div>';
    itemsWrap.innerHTML = "";
    return;
  }
  const s = dh.summary;
  const inFlight = s.awaiting_kit_tag_count + s.awaiting_bump_count + s.awaiting_app_release_count;
  const [bCls] = bandMeta(s.health_band);
  badge.className = "pill " + (s.two_hop_total.p50_ms !== null ? bCls : "muted");
  badge.textContent = s.completed_count + " completed" + (inFlight > 0 ? (" · " + inFlight + " in flight") : "");

  flow.innerHTML =
    '<div class="hop-stage">' +
      '<div class="hop-stage-kicker"><span class="hop-dot kit"></span>Hop 1 · Kit Merge → Tag</div>' +
      '<div class="hop-stage-val">' + esc(fmtDur(s.kit_lead_time.p50_ms)) + '</div>' +
      '<div class="hop-stage-note">p90 ' + esc(fmtDur(s.kit_lead_time.p90_ms)) + ' · n=' + s.kit_lead_time.count + '</div>' +
    '</div>' +
    '<div class="hop-stage">' +
      '<div class="hop-stage-kicker"><span class="hop-dot lag"></span>Adoption · Tag → Bump</div>' +
      '<div class="hop-stage-val">' + esc(fmtDur(s.adoption_lag.p50_ms)) + '</div>' +
      '<div class="hop-stage-note">p90 ' + esc(fmtDur(s.adoption_lag.p90_ms)) + ' · n=' + s.adoption_lag.count + '</div>' +
    '</div>' +
    '<div class="hop-stage">' +
      '<div class="hop-stage-kicker"><span class="hop-dot app"></span>Hop 2 · Bump → App</div>' +
      '<div class="hop-stage-val">' + esc(fmtDur(s.downstream_lead_time.p50_ms)) + '</div>' +
      '<div class="hop-stage-note">p90 ' + esc(fmtDur(s.downstream_lead_time.p90_ms)) + ' · n=' + s.downstream_lead_time.count + '</div>' +
    '</div>' +
    '<div class="hop-stage total">' +
      '<div class="hop-stage-kicker">Total · Two-Hop End-to-End</div>' +
      '<div class="hop-stage-val">' + esc(fmtDur(s.two_hop_total.p50_ms)) + '</div>' +
      '<div class="hop-stage-note">p90 ' + esc(fmtDur(s.two_hop_total.p90_ms)) + ' · ' + s.completed_count + ' shipped</div>' +
    '</div>';

  const byRepo = dh.by_repo || [];
  const maxTot = Math.max(
    3600000,
    ...byRepo.map((r) => (r.kit_lead_time.p50_ms || 0) + (r.adoption_lag.p50_ms || 0) + (r.downstream_lead_time.p50_ms || 0)),
  );
  reposEl.innerHTML = byRepo.map((r) => {
    const k = r.kit_lead_time.p50_ms || 0;
    const l = r.adoption_lag.p50_ms || 0;
    const d = r.downstream_lead_time.p50_ms || 0;
    const kPct = (k / maxTot) * 100;
    const lPct = (l / maxTot) * 100;
    const dPct = (d / maxTot) * 100;
    const [rCls] = bandMeta(r.health_band);
    return '<div class="hop-row">' +
      '<div class="breakdown-name">' +
        '<span>' + esc(formatAppName(r.source_target)) + '</span>' +
        '<span class="meta-line">→</span>' +
        '<span>' + esc(formatAppName(r.downstream_target)) + '</span>' +
        (r.in_flight_count > 0 ? '<span class="pill warn">' + r.in_flight_count + ' in flight</span>' : '') +
      '</div>' +
      '<div class="hop-stack" title="Kit ' + esc(fmtDur(r.kit_lead_time.p50_ms)) + ' + Adoption ' + esc(fmtDur(r.adoption_lag.p50_ms)) + ' + App ' + esc(fmtDur(r.downstream_lead_time.p50_ms)) + '">' +
        (kPct > 0 ? '<div class="hop-seg-kit" style="width:' + kPct.toFixed(1) + '%"></div>' : '') +
        (lPct > 0 ? '<div class="hop-seg-lag" style="width:' + lPct.toFixed(1) + '%"></div>' : '') +
        (dPct > 0 ? '<div class="hop-seg-app" style="width:' + dPct.toFixed(1) + '%"></div>' : '') +
      '</div>' +
      '<div class="breakdown-nums">' +
        '<span class="pill ' + rCls + '">2-hop ' + esc(fmtDur(r.two_hop_total.p50_ms)) + '</span>' +
        '<span>kit ' + esc(fmtDur(r.kit_lead_time.p50_ms)) + '</span>' +
        '<span>lag ' + esc(fmtDur(r.adoption_lag.p50_ms)) + '</span>' +
        '<span>app ' + esc(fmtDur(r.downstream_lead_time.p50_ms)) + '</span>' +
      '</div></div>';
  }).join("");

  const items = dh.items || [];
  if (!items.length) {
    itemsWrap.innerHTML = "";
    return;
  }
  itemsWrap.innerHTML = '<div class="table-wrap"><table class="recent-table"><thead><tr>' +
    '<th>Dependency Change</th><th>Pipeline Path</th><th>Hop 1 (Kit)</th><th>Adoption Lag</th><th>Hop 2 (App)</th><th>Total 2-Hop</th>' +
    '</tr></thead><tbody>' +
    items.slice(0, 20).map((it) => {
      const stagePill = it.stage === "released"
        ? (it.downstream_release_url
            ? '<a class="chip-link green" href="' + esc(it.downstream_release_url) + '" target="_blank" rel="noopener noreferrer">' + esc(it.downstream_release_tag) + ' ↗</a>'
            : '<span class="pill live">' + esc(it.downstream_release_tag || "Released") + '</span>')
        : it.stage === "awaiting_app_release"
          ? '<span class="pill accent">Bump merged · awaiting app build</span>'
          : it.stage === "awaiting_bump"
            ? '<span class="pill warn">Kit cut · awaiting bump</span>'
            : '<span class="pill warn">On kit main · awaiting tag</span>';
      const kitLink = it.release_tag
        ? (it.release_url ? '<a class="chip-link" href="' + esc(it.release_url) + '" target="_blank" rel="noopener noreferrer">' + esc(it.release_tag) + '</a>' : '<span class="pill muted">' + esc(it.release_tag) + '</span>')
        : '<span class="meta-line">untagged</span>';
      const bumpLink = it.downstream_commit_sha
        ? (it.downstream_commit_url ? '<a class="chip-link" href="' + esc(it.downstream_commit_url) + '" target="_blank" rel="noopener noreferrer">' + esc(it.downstream_commit_sha.slice(0, 7)) + '</a>' : '<span class="pill muted">' + esc(it.downstream_commit_sha.slice(0, 7)) + '</span>')
        : '<span class="meta-line">—</span>';
      const totCell = it.two_hop_total_ms !== null
        ? '<span class="pill ' + leadPillClass(it.two_hop_total_ms) + '">' + esc(fmtDur(it.two_hop_total_ms)) + '</span>'
        : '<span class="pill ' + leadPillClass(it.waiting_ms) + '">+' + esc(fmtDur(it.waiting_ms)) + '</span>';
      return '<tr>' +
        '<td><div class="feature-cell">' +
          '<a class="feature-link" href="/changelog#' + esc(it.chat_id) + '">' + esc(it.headline) + '</a>' +
          '<div class="feature-meta"><span>' + esc(formatAppName(it.source_target)) + ' → ' + esc(formatAppName(it.downstream_target)) + '</span>' +
            (it.area ? '<span class="pill purple">' + esc(it.area) + '</span>' : '') + '</div>' +
        '</div></td>' +
        '<td data-label="Path">' + kitLink + ' → ' + bumpLink + ' → ' + stagePill + '</td>' +
        '<td class="num-cell" data-label="Hop 1">' + esc(fmtDur(it.kit_lead_ms)) + '</td>' +
        '<td class="num-cell" data-label="Adoption">' + esc(fmtDur(it.adoption_lag_ms)) + '</td>' +
        '<td class="num-cell" data-label="Hop 2">' + esc(fmtDur(it.downstream_lead_ms)) + '</td>' +
        '<td class="num-cell" data-label="Total">' + totCell + '</td>' +
      '</tr>';
    }).join("") +
    '</tbody></table></div>';
}

async function load() {
  const res = await fetch(buildApiUrl(), { headers: authHeaders() });
  if (res.status === 401) {
    document.getElementById("authBox").classList.add("open");
    document.getElementById("healthBadge").textContent = "Sign in required";
    return;
  }
  document.getElementById("authBox").classList.remove("open");
  if (!res.ok) {
    document.getElementById("healthBadge").textContent = "Load failed (" + res.status + ")";
    return;
  }
  PAYLOAD = await res.json();
  renderFilters();
  renderDashboard();
}

document.getElementById("unlockBtn").addEventListener("click", () => {
  const val = document.getElementById("tokenInput").value.trim();
  if (val) { try { localStorage.setItem(TOKEN_KEY, val); } catch {} load(); }
});
document.getElementById("tokenInput").addEventListener("keydown", (e) => {
  if (e.key === "Enter") document.getElementById("unlockBtn").click();
});

const savedSize = (() => { try { return localStorage.getItem(SIZE_KEY) || "normal"; } catch { return "normal"; } })();
function applySize(sz) {
  if (sz === "normal") document.documentElement.removeAttribute("data-size");
  else document.documentElement.setAttribute("data-size", sz);
  document.querySelectorAll(".size-btn").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.size === sz)));
  try { localStorage.setItem(SIZE_KEY, sz); } catch {}
}
applySize(savedSize);
document.querySelectorAll(".size-btn").forEach((b) => b.addEventListener("click", () => applySize(b.dataset.size)));

document.getElementById("themeBtn").addEventListener("click", () => {
  const cur = document.documentElement.getAttribute("data-theme");
  const isDark = cur === "dark" || (!cur && window.matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.setAttribute("data-theme", isDark ? "light" : "dark");
});

load();
</script>
</body>
</html>`;

/** Serves the public-safe self-contained `/metrics` HTML shell (zero embedded private chat data). */
export function metricsHtmlResponse(): Response {
  return new Response(METRICS_HTML, {
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Cache-Control": "no-store",
      "X-Robots-Tag": "noindex, nofollow",
    },
  });
}
