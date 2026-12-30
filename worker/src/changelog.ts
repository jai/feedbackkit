/**
 * FeedbackKit `/changelog` API, signed Range-capable media streaming, runner upload/sync routes, and self-contained
 * Before/After visual release changelog UI (`GET /changelog`, `GET /changelog.json`, `/changelog/media/*`,
 * `/runner/changelog/*`).
 */

import {
  AREA_NORMALIZATION_RULES,
  CANONICAL_AREAS,
  compareAreas,
  normalizeArea,
  OTHER_AREA,
  type AreaNormalizationRule,
  type CanonicalArea,
} from "./area.ts";
import type { AppConfig, FeatureKitEnv } from "./featurekit.ts";
import { isFeedbackId, isVideo, newId, type AgentSide, type FeedbackImage } from "./feedback.ts";
import { computeLeadTimeSummary, type MetricsSourceItem } from "./metrics.ts";
import { parseShipped, type Shipped, type ShippedCommit, type ShippedRelease } from "./shipped.ts";

export {
  AREA_NORMALIZATION_RULES,
  CANONICAL_AREAS,
  compareAreas,
  normalizeArea,
  OTHER_AREA,
  type AreaNormalizationRule,
  type CanonicalArea,
};

export type ChangelogCategory = "feature" | "fix" | "design" | "perf" | "ops";
export type ChangelogTrack = "ios" | "mac" | "worker" | "web";
export type ChangelogGrade = "verified" | "partial" | "unverified";
export type ChangelogMediaSide = "before" | "after";
export type ChangelogMediaKind = "image" | "video" | "contact_sheet";

export const MAX_CHANGELOG_IMAGE_BYTES = 10 * 1024 * 1024;
export const MAX_CHANGELOG_VIDEO_BYTES = 50 * 1024 * 1024;
export const MEDIA_SIG_TTL_SEC = 6 * 3600;
const MEDIA_SIG_BUCKET_SEC = 3600;
const UNRELEASED_SORT_KEY = 9_999_999_999_999;
const DEFAULT_PAGE_LIMIT = 40;
const MAX_PAGE_LIMIT = 100;
/** Bound parameters per `IN (...)` lookup, under D1's 100-per-statement limit. */
const MEDIA_LOOKUP_CHUNK = 90;
const FOCUS_ID_RE = /^[\w-]{1,80}$/;

// Only changelog entries and their media accept run IDs. Feedback APIs still require a real chat ID.
function changelogParent(id: string): string | null {
  if (isFeedbackId(id)) return id;
  return /^(fb_[0-9a-f]{16})[_-][\w-]{1,60}$/.exec(id)?.[1] ?? null;
}

const APP_SLUG_RE = /^[a-z][a-z0-9-]{0,39}$/;
const REPO_SLUG_RE = /^[\w.-]+\/[\w.-]+$/;
const MEDIA_ID_RE = /^cm_[0-9a-f]{16}$/;
const MESSAGE_ID_RE = /^m_[0-9a-f]{16}$/;
const SHA_RE = /^[0-9a-f]{7,40}$/i;
const GITHUB_URL_RE = /^https:\/\/github\.com\/[\w.-]+\/[\w.-]+\/[\w./%-]+$/;
const CONVENTIONAL_PREFIX_RE =
  /^(feat|feature|fix|perf|style|design|refactor|chore|ci|build|docs|ops)(?:\(([\w.,/-]+)\))?!?:[\s]+/i;
const RELEASE_CLOCK_RE = /^\[release clock\]/i;

const CATEGORIES = new Set<ChangelogCategory>(["feature", "fix", "design", "perf", "ops"]);
const TRACKS = new Set<ChangelogTrack>(["ios", "mac", "worker", "web"]);
const GRADES = new Set<ChangelogGrade>(["verified", "partial", "unverified"]);
const MEDIA_SIDES = new Set<ChangelogMediaSide>(["before", "after"]);
const MEDIA_KINDS = new Set<ChangelogMediaKind>(["image", "video", "contact_sheet"]);

const ALLOWED_MEDIA_TYPES: Record<string, { ext: string; defaultKind: ChangelogMediaKind; maxBytes: number }> = {
  "image/png": { ext: "png", defaultKind: "image", maxBytes: MAX_CHANGELOG_IMAGE_BYTES },
  "image/jpeg": { ext: "jpg", defaultKind: "image", maxBytes: MAX_CHANGELOG_IMAGE_BYTES },
  "image/webp": { ext: "webp", defaultKind: "image", maxBytes: MAX_CHANGELOG_IMAGE_BYTES },
  "image/gif": { ext: "gif", defaultKind: "image", maxBytes: MAX_CHANGELOG_IMAGE_BYTES },
  "video/mp4": { ext: "mp4", defaultKind: "video", maxBytes: MAX_CHANGELOG_VIDEO_BYTES },
  "video/quicktime": { ext: "mov", defaultKind: "video", maxBytes: MAX_CHANGELOG_VIDEO_BYTES },
};

export interface ChangelogMediaItem {
  id: string;
  side: ChangelogMediaSide;
  kind: ChangelogMediaKind;
  media_type: string;
  size: number | null;
  width: number | null;
  height: number | null;
  duration_ms: number | null;
  caption: string | null;
  url: string;
}

export interface ChangelogEntryDto {
  chat_id: string;
  parent_chat_id?: string;
  app: string;
  repo: string | null;
  headline: string;
  summary: string | null;
  category: ChangelogCategory;
  area: string | null;
  release_tag: string | null;
  release_name: string | null;
  release_url: string | null;
  release_published_at: number | null;
  track: ChangelogTrack | null;
  verified_sha: string | null;
  platform: string | null;
  grade: ChangelogGrade | null;
  hidden: boolean;
  shipped_at: number;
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
  updated_at: number;
  commits: ShippedCommit[];
  prs: Shipped["prs"];
  before_media: ChangelogMediaItem[];
  after_media: ChangelogMediaItem[];
  has_media: boolean;
}

export interface ChangelogReleaseBucket {
  key: string;
  app: string | null;
  tag: string | null;
  name: string;
  url: string | null;
  published_at: number | null;
  track: ChangelogTrack | null;
  count: number;
}

export interface DerivedChangelogMetadata {
  headline: string;
  summary: string | null;
  category: ChangelogCategory;
  area: string | null;
  releaseTag: string | null;
  releaseName: string | null;
  releaseUrl: string | null;
  releasePublishedAt: number | null;
  track: ChangelogTrack | null;
  verifiedSha: string | null;
  hidden: boolean;
  shippedAt: number;
  mergedAt: number | null;
  releasedAt: number | null;
}

export interface ByteRange {
  start: number;
  end: number;
  length: number;
}

export interface ChangelogCursor {
  p: number;
  s: number;
  id: string;
}

/** Normalizes a builder agent identifier (e.g. `claude`, `codex`, `agy`) to concise single-line text (1..40 chars). */
export function normalizeBuilderAgent(raw: unknown): string | null {
  if (typeof raw !== "string") {
    return null;
  }
  const clean = raw.replace(/\s+/g, " ").trim();
  return clean.length > 0 && clean.length <= 40 ? clean : null;
}

/** Normalizes a builder model identifier (e.g. `claude-opus-4-6`) to concise single-line text (1..80 chars). */
export function normalizeBuilderModel(raw: unknown): string | null {
  if (typeof raw !== "string") {
    return null;
  }
  const clean = raw.replace(/\s+/g, " ").trim();
  return clean.length > 0 && clean.length <= 80 ? clean : null;
}

function normalizeRepoSlug(raw: unknown): string | null {
  if (typeof raw !== "string") {
    return null;
  }
  const clean = raw.trim();
  return clean.length <= 120 && REPO_SLUG_RE.test(clean) ? clean : null;
}

function extractCommitRepo(url: string): string | null {
  const m = /^https:\/\/github\.com\/([\w.-]+\/[\w.-]+)\/commit\//i.exec(url.trim());
  return m ? m[1] : null;
}

function clipText(raw: string, max: number): string {
  const clean = raw.replace(/\s+/g, " ").trim();
  return clean.length <= max ? clean : `${clean.slice(0, max - 1)}…`;
}

function parseIsoMs(iso: string | null | undefined): number | null {
  if (!iso) {
    return null;
  }
  const ms = Date.parse(iso);
  return Number.isFinite(ms) ? ms : null;
}

function capitalize(text: string): string {
  return text ? text.charAt(0).toUpperCase() + text.slice(1) : text;
}

function stripConventionalPrefix(title: string): string {
  const stripped = title.replace(CONVENTIONAL_PREFIX_RE, "").trim();
  return capitalize(stripped || title.trim());
}

/** Infers platform track (`ios`, `mac`, `worker`, `web`) from a GitHub Release tag or conventional commit scope. */
export function deriveTrack(releaseTag: string | null, commitTitle: string | null): ChangelogTrack | null {
  const tag = (releaseTag ?? "").toLowerCase();
  if (tag) {
    if (tag.startsWith("ios-")) {
      return "ios";
    }
    if (tag.startsWith("mac-") || tag.startsWith("macos-")) {
      return "mac";
    }
    if (tag.startsWith("worker-") || tag.includes("-worker-")) {
      return "worker";
    }
    if (tag.startsWith("web-") || tag.startsWith("frontend-")) {
      return "web";
    }
  }
  const match = CONVENTIONAL_PREFIX_RE.exec(commitTitle ?? "");
  const scope = (match?.[2] ?? "").toLowerCase();
  if (scope) {
    if (scope.includes("worker") || scope.includes("api") || scope.includes("d1")) {
      return "worker";
    }
    if (scope.includes("ios") || scope.includes("sdk") || scope.includes("ipad")) {
      return "ios";
    }
    if (scope.includes("mac")) {
      return "mac";
    }
    if (scope.includes("web") || scope.includes("board") || scope.includes("changelog")) {
      return "web";
    }
  }
  return null;
}

/** Infers a changelog category from conventional commit prefix or title. */
export function deriveCategory(chatTitle: string, commitTitle: string | null): ChangelogCategory {
  if (RELEASE_CLOCK_RE.test(chatTitle.trim()) || /\[release clock\]/i.test(commitTitle ?? "")) {
    return "ops";
  }
  const match = CONVENTIONAL_PREFIX_RE.exec(commitTitle ?? "");
  const kind = (match?.[1] ?? "").toLowerCase();
  if (kind === "feat" || kind === "feature") {
    return "feature";
  }
  if (kind === "perf") {
    return "perf";
  }
  if (kind === "style" || kind === "design") {
    return "design";
  }
  if (kind === "chore" || kind === "ci" || kind === "build" || kind === "ops") {
    return "ops";
  }
  if (/\b(redesign|polish|layout|spacing|contrast|typography|visual|dark mode|animation)\b/i.test(commitTitle ?? "")) {
    return "design";
  }
  return "fix";
}

function looksRawChatTitle(title: string): boolean {
  const trimmed = title.trim();
  if (!trimmed || trimmed === "Screenshot" || trimmed === "Video") {
    return true;
  }
  if (trimmed.endsWith("…") || trimmed.endsWith("...")) {
    return true;
  }
  if (/^(hey|hi|ok|so|what's|can we|please|i think|when i)\b/i.test(trimmed) && trimmed.length > 48) {
    return true;
  }
  return false;
}

/**
 * Derives clean changelog metadata from a chat's title, shipped commits, and optional area so every landed chat
 * auto-materializes cleanly into `changelog_entries` on `POST /runner/agent`.
 */
export function deriveChangelogMetadata(input: {
  chatTitle: string;
  commits: ShippedCommit[];
  area?: string | null;
  now: number;
}): DerivedChangelogMetadata {
  const firstCommit = input.commits[0] ?? null;
  const latestCommit = input.commits.at(-1) ?? firstCommit;
  const isOpsClock =
    RELEASE_CLOCK_RE.test(input.chatTitle.trim()) || input.commits.some((c) => /release[- ]clock/i.test(c.title));
  const category = isOpsClock ? "ops" : deriveCategory(input.chatTitle, firstCommit?.title ?? null);

  let headline = clipText(input.chatTitle, 140);
  if (firstCommit?.title && looksRawChatTitle(input.chatTitle)) {
    headline = clipText(stripConventionalPrefix(firstCommit.title), 140);
  }
  if (!headline) {
    headline = firstCommit ? clipText(firstCommit.sha.slice(0, 7), 140) : "Shipped update";
  }

  // Matches /board stage semantics: a chat is released only once every shipped commit carries a release.
  let release: ShippedRelease | null = null;
  let releasePublishedAt: number | null = null;
  let releasedAt: number | null = null;
  if (input.commits.length > 0 && input.commits.every((c) => c.release !== null)) {
    let best: { rel: ShippedRelease; at: number; exact: boolean } | null = null;
    for (const c of input.commits) {
      if (!c.release) {
        continue;
      }
      const exactAt = parseIsoMs(c.release.published_at);
      const isExact = exactAt !== null;
      const relAt = exactAt ?? parseIsoMs(c.at) ?? input.now;
      if (!best || (isExact && !best.exact) || (isExact === best.exact && relAt >= best.at)) {
        best = { rel: c.release, at: relAt, exact: isExact };
      }
    }
    if (best) {
      release = best.rel;
      releasePublishedAt = best.at;
      if (best.exact) {
        releasedAt = best.at;
      }
    }
  }

  let mergedAt: number | null = null;
  for (const c of input.commits) {
    const ms = parseIsoMs(c.at);
    if (ms !== null && (mergedAt === null || ms > mergedAt)) {
      mergedAt = ms;
    }
  }
  const shippedAt = mergedAt ?? input.now;

  const summary =
    firstCommit?.title && stripConventionalPrefix(firstCommit.title).toLowerCase() !== headline.toLowerCase()
      ? clipText(firstCommit.title, 280)
      : null;

  return {
    headline,
    summary,
    category,
    area: normalizeArea(input.area),
    releaseTag: release?.tag ?? null,
    releaseName: release?.name ?? null,
    releaseUrl: release?.url ?? null,
    releasePublishedAt,
    track: deriveTrack(release?.tag ?? null, firstCommit?.title ?? null),
    verifiedSha: latestCommit?.sha ?? null,
    hidden: isOpsClock,
    shippedAt,
    mergedAt,
    releasedAt,
  };
}

/** Parses an HTTP `Range: bytes=...` header against `totalSize`. Returns `null` when absent, `"invalid"` if unsatisfiable. */
export function parseByteRange(header: string | null, totalSize: number): ByteRange | "invalid" | null {
  if (!header) {
    return null;
  }
  if (totalSize <= 0) {
    return "invalid";
  }
  const match = /^bytes=(\d*)-(\d*)$/i.exec(header.trim());
  if (!match) {
    return "invalid";
  }
  const [, rawStart, rawEnd] = match;
  if (!rawStart && !rawEnd) {
    return "invalid";
  }
  let start: number;
  let end: number;
  if (!rawStart) {
    const suffix = Number(rawEnd);
    if (!Number.isInteger(suffix) || suffix <= 0) {
      return "invalid";
    }
    start = Math.max(0, totalSize - suffix);
    end = totalSize - 1;
  } else {
    start = Number(rawStart);
    end = rawEnd ? Number(rawEnd) : totalSize - 1;
    if (!Number.isInteger(start) || !Number.isInteger(end) || start < 0 || start >= totalSize || end < start) {
      return "invalid";
    }
    end = Math.min(end, totalSize - 1);
  }
  return { start, end, length: end - start + 1 };
}

function toBase64Url(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

function fromBase64Url(value: string): Uint8Array | null {
  if (!/^[A-Za-z0-9_-]+$/.test(value)) {
    return null;
  }
  try {
    const padded = value.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((value.length + 3) % 4);
    const bin = atob(padded);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) {
      bytes[i] = bin.charCodeAt(i);
    }
    return bytes;
  } catch {
    return null;
  }
}

export function encodeChangelogCursor(cursor: ChangelogCursor): string {
  return toBase64Url(new TextEncoder().encode(JSON.stringify(cursor)));
}

export function decodeChangelogCursor(raw: string | null): ChangelogCursor | null {
  if (!raw) {
    return null;
  }
  const bytes = fromBase64Url(raw);
  if (!bytes) {
    return null;
  }
  try {
    const parsed = JSON.parse(new TextDecoder().decode(bytes)) as Partial<ChangelogCursor>;
    if (
      typeof parsed.p === "number" &&
      Number.isFinite(parsed.p) &&
      typeof parsed.s === "number" &&
      Number.isFinite(parsed.s) &&
      typeof parsed.id === "string" &&
      changelogParent(parsed.id) !== null
    ) {
      return { p: parsed.p, s: parsed.s, id: parsed.id };
    }
    return null;
  } catch {
    return null;
  }
}

async function importHmacKey(secret: string): Promise<CryptoKey> {
  return crypto.subtle.importKey("raw", new TextEncoder().encode(secret), { name: "HMAC", hash: "SHA-256" }, false, [
    "sign",
    "verify",
  ]);
}

/** Secret used for short-lived scoped media signatures (`ACP_SECRET` preferred, fallback `RUNNER_TOKEN`). */
export function mediaSigningSecret(env: FeatureKitEnv): string {
  return env.ACP_SECRET || env.RUNNER_TOKEN;
}

/**
 * Signs a scoped media path with a WebCrypto HMAC-SHA256 signature (`?exp=<unix>&sig=<b64url>`) valid for 6-7h. The
 * expiry is rounded up to the next whole hour so a media URL stays the same for an hour and browsers reuse their
 * cached copy across page loads.
 */
export async function signMediaUrl(
  path: string,
  resourceKey: string,
  secret: string,
  nowMs: number,
  ttlSec = MEDIA_SIG_TTL_SEC,
): Promise<string> {
  const exp = Math.ceil((Math.floor(nowMs / 1000) + ttlSec) / MEDIA_SIG_BUCKET_SEC) * MEDIA_SIG_BUCKET_SEC;
  const key = await importHmacKey(secret);
  const sig = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(`${resourceKey}:${exp}`));
  return `${path}?exp=${exp}&sig=${toBase64Url(new Uint8Array(sig))}`;
}

/** Verifies a scoped media HMAC signature (`?exp=&sig=`) using WebCrypto constant-time verification. */
export async function verifyMediaSignature(
  resourceKey: string,
  expParam: string | null,
  sigParam: string | null,
  secret: string,
  nowMs: number,
): Promise<boolean> {
  if (!secret || !expParam || !sigParam || !/^\d{1,12}$/.test(expParam)) {
    return false;
  }
  const exp = Number(expParam);
  if (!Number.isInteger(exp) || exp <= Math.floor(nowMs / 1000)) {
    return false;
  }
  const sigBytes = fromBase64Url(sigParam);
  if (!sigBytes || sigBytes.byteLength !== 32) {
    return false;
  }
  const key = await importHmacKey(secret);
  return crypto.subtle.verify("HMAC", key, sigBytes, new TextEncoder().encode(`${resourceKey}:${exp}`));
}

/** Builds a signed URL for an existing chat message screenshot/video (`/changelog/media/chat/...`). */
export async function signedChatMediaUrl(
  chatId: string,
  msgId: string,
  idx: number,
  env: FeatureKitEnv,
  nowMs: number,
): Promise<string> {
  const path = `/changelog/media/chat/${encodeURIComponent(chatId)}/${encodeURIComponent(msgId)}/${idx}`;
  return signMediaUrl(path, `chat:${chatId}:${msgId}:${idx}`, mediaSigningSecret(env), nowMs);
}

/**
 * Prepares a D1 UPSERT statement to auto-materialize a `changelog_entries` row whenever `runnerAgent()` receives
 * `shipped.commits.length > 0`. Preserves curated copy/grade/hidden fields on existing rows while always promoting
 * release tags, track, and area when newly available.
 */
export function buildAutoChangelogUpsert(
  db: D1Database,
  input: {
    chatId: string;
    app: string;
    appRepo?: string | null;
    chatTitle: string;
    commits: ShippedCommit[];
    area?: string | null;
    openedAt?: number | null;
    builderAgent?: string | null;
    builderModel?: string | null;
    now: number;
  },
): D1PreparedStatement {
  const meta = deriveChangelogMetadata({
    chatTitle: input.chatTitle,
    commits: input.commits,
    area: input.area,
    now: input.now,
  });
  const openedAt =
    typeof input.openedAt === "number" && Number.isFinite(input.openedAt) ? Math.trunc(input.openedAt) : null;
  const builderAgent = normalizeBuilderAgent(input.builderAgent);
  const builderModel = normalizeBuilderModel(input.builderModel);
  const commitRepos = new Set(
    input.commits.map((c) => extractCommitRepo(c.url)).filter((r): r is string => r !== null),
  );
  const sourceRepo = commitRepos.size === 1 ? [...commitRepos][0] : normalizeRepoSlug(input.appRepo);
  const downstreamRepo =
    sourceRepo && input.appRepo && sourceRepo.toLowerCase() !== input.appRepo.toLowerCase()
      ? normalizeRepoSlug(input.appRepo)
      : null;
  return db
    .prepare(
      "INSERT INTO changelog_entries" +
        " (chat_id, app, headline, summary, category, area, release_tag, release_name, release_url," +
        "  release_published_at, track, verified_sha, hidden, shipped_at, opened_at, merged_at, released_at," +
        "  builder_agent, builder_model, source_repo, downstream_repo, updated_at)" +
        " VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19, ?20, ?21, ?22)" +
        " ON CONFLICT (chat_id) DO UPDATE SET" +
        "  area = COALESCE(excluded.area, changelog_entries.area)," +
        "  release_tag = CASE WHEN excluded.release_tag IS NOT NULL AND (changelog_entries.released_at IS NULL OR excluded.released_at IS NULL OR excluded.released_at >= changelog_entries.released_at) THEN excluded.release_tag ELSE COALESCE(changelog_entries.release_tag, excluded.release_tag) END," +
        "  release_name = CASE WHEN excluded.release_tag IS NOT NULL AND (changelog_entries.released_at IS NULL OR excluded.released_at IS NULL OR excluded.released_at >= changelog_entries.released_at) THEN excluded.release_name ELSE COALESCE(changelog_entries.release_name, excluded.release_name) END," +
        "  release_url = CASE WHEN excluded.release_tag IS NOT NULL AND (changelog_entries.released_at IS NULL OR excluded.released_at IS NULL OR excluded.released_at >= changelog_entries.released_at) THEN excluded.release_url ELSE COALESCE(changelog_entries.release_url, excluded.release_url) END," +
        "  release_published_at = CASE WHEN excluded.released_at IS NOT NULL THEN excluded.released_at ELSE COALESCE(changelog_entries.release_published_at, excluded.release_published_at) END," +
        "  track = COALESCE(excluded.track, changelog_entries.track)," +
        "  verified_sha = COALESCE(changelog_entries.verified_sha, excluded.verified_sha)," +
        "  shipped_at = CASE WHEN excluded.merged_at IS NOT NULL THEN excluded.merged_at ELSE MIN(changelog_entries.shipped_at, excluded.shipped_at) END," +
        "  opened_at = COALESCE(changelog_entries.opened_at, excluded.opened_at)," +
        "  merged_at = COALESCE(excluded.merged_at, changelog_entries.merged_at)," +
        "  released_at = COALESCE(excluded.released_at, changelog_entries.released_at)," +
        "  builder_agent = COALESCE(excluded.builder_agent, changelog_entries.builder_agent)," +
        "  builder_model = COALESCE(excluded.builder_model, changelog_entries.builder_model)," +
        "  source_repo = COALESCE(excluded.source_repo, changelog_entries.source_repo)," +
        "  downstream_repo = COALESCE(changelog_entries.downstream_repo, excluded.downstream_repo)," +
        "  updated_at = excluded.updated_at",
    )
    .bind(
      input.chatId,
      input.app,
      meta.headline,
      meta.summary,
      meta.category,
      meta.area,
      meta.releaseTag,
      meta.releaseName,
      meta.releaseUrl,
      meta.releasePublishedAt,
      meta.track,
      meta.verifiedSha,
      meta.hidden ? 1 : 0,
      meta.shippedAt,
      openedAt,
      meta.mergedAt,
      meta.releasedAt,
      builderAgent,
      builderModel,
      sourceRepo,
      downstreamRepo,
      input.now,
    );
}

// --- Runner changelog endpoints --------------------------------------------------------------------------------------

function parseOptionalInt(value: string | null, min: number, max: number): number | null {
  if (value === null || value.trim() === "") {
    return null;
  }
  const n = Number(value);
  return Number.isInteger(n) && n >= min && n <= max ? n : null;
}

function decodeHeaderText(raw: string | null, max: number): string | null {
  if (!raw) {
    return null;
  }
  let text = raw;
  try {
    text = decodeURIComponent(raw);
  } catch {
    // Plain UTF-8/ASCII header value.
  }
  const clean = text.replace(/\s+/g, " ").trim();
  return clean ? clipText(clean, max) : null;
}

/** `PUT /runner/changelog/media`: streams raw image (<=10MB) or video (<=50MB) bytes to R2 and records `changelog_media`. */
export async function runnerPutChangelogMedia(request: Request, env: FeatureKitEnv, now: number): Promise<Response> {
  const chatId = request.headers.get("X-Chat-Id")?.trim() ?? "";
  const parentId = changelogParent(chatId);
  if (!parentId) {
    return Response.json({ error: "Invalid or missing X-Chat-Id." }, { status: 400 });
  }
  const rawType = (request.headers.get("Content-Type") ?? "").split(";")[0].trim().toLowerCase();
  const typeSpec = ALLOWED_MEDIA_TYPES[rawType];
  if (!typeSpec) {
    return Response.json({ error: "Unsupported Content-Type for changelog media." }, { status: 415 });
  }
  const rawSide = (request.headers.get("X-Side") ?? "after").trim().toLowerCase();
  if (!MEDIA_SIDES.has(rawSide as ChangelogMediaSide)) {
    return Response.json({ error: "X-Side must be before or after." }, { status: 400 });
  }
  const side = rawSide as ChangelogMediaSide;

  const rawKind = (request.headers.get("X-Kind") ?? typeSpec.defaultKind).trim().toLowerCase();
  if (!MEDIA_KINDS.has(rawKind as ChangelogMediaKind)) {
    return Response.json({ error: "X-Kind must be image, video, or contact_sheet." }, { status: 400 });
  }
  const kind = rawKind as ChangelogMediaKind;

  const declaredLen = Number(request.headers.get("Content-Length") ?? NaN);
  if (Number.isFinite(declaredLen) && declaredLen > typeSpec.maxBytes) {
    return Response.json({ error: "Changelog media exceeds maximum allowed size." }, { status: 413 });
  }

  const chat = await env.DB.prepare("SELECT created_at FROM active_chats WHERE id = ?")
    .bind(parentId)
    .first<{ created_at: number }>();
  if (!chat) {
    return Response.json({ error: "No such chat." }, { status: 404 });
  }

  const bytes = await request.arrayBuffer();
  if (!bytes.byteLength) {
    return Response.json({ error: "Empty media body." }, { status: 400 });
  }
  if (bytes.byteLength > typeSpec.maxBytes) {
    return Response.json({ error: "Changelog media exceeds maximum allowed size." }, { status: 413 });
  }

  const width = parseOptionalInt(request.headers.get("X-Width"), 1, 16_384);
  const height = parseOptionalInt(request.headers.get("X-Height"), 1, 16_384);
  const durationMs = parseOptionalInt(request.headers.get("X-Duration-Ms"), 0, 86_400_000);
  const caption = decodeHeaderText(request.headers.get("X-Caption"), 300);
  const explicitIdx = parseOptionalInt(request.headers.get("X-Index"), 0, 1_000);

  let idx = explicitIdx;
  if (idx === null) {
    const countRow = await env.DB.prepare(
      "SELECT COALESCE(MAX(idx) + 1, 0) AS next_idx FROM changelog_media WHERE chat_id = ? AND side = ?",
    )
      .bind(chatId, side)
      .first<{ next_idx: number }>();
    idx = Number(countRow?.next_idx ?? 0);
  }

  const mediaId = newId("cm");
  const r2Key = `changelog/${chatId}/${mediaId}.${typeSpec.ext}`;
  await env.FEEDBACK.put(r2Key, bytes, { httpMetadata: { contentType: rawType } });
  const result = await env.DB.prepare(
    "INSERT INTO changelog_media" +
      " (id, chat_id, side, kind, r2_key, media_type, size, width, height, duration_ms, caption, idx, created_at)" +
      " SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?" +
      " FROM chats WHERE id = ? AND created_at = ? AND purge_started_at IS NULL",
  )
    .bind(
      mediaId,
      chatId,
      side,
      kind,
      r2Key,
      rawType,
      bytes.byteLength,
      width,
      height,
      durationMs,
      caption,
      idx,
      now,
      parentId,
      chat.created_at,
    )
    .run();
  if (!result.meta.changes) {
    await env.FEEDBACK.delete(r2Key);
    return Response.json({ error: "No such chat." }, { status: 404 });
  }

  return Response.json({
    ok: true,
    id: mediaId,
    chat_id: chatId,
    side,
    kind,
    media_type: rawType,
    size: bytes.byteLength,
    r2_key: r2Key,
    idx,
  });
}

/** A release that newly carries a chat's fix, though the chat's own commits do not say so. */
export interface FixRelease {
  app: string;
  login: string;
  chat: string;
  title: string;
  /** The release's name or tag, and its page on GitHub. */
  release: string;
  url: string;
}

/**
 * `POST /runner/changelog/entry`: upserts curated changelog entry metadata (and syncs `chats.area` when set).
 * `released` hears once of a follow-up's release, and of the host app's release that brings in a kit's fix.
 */
export async function runnerUpsertChangelogEntry(
  request: Request,
  env: FeatureKitEnv,
  now: number,
  released: (fix: FixRelease) => Promise<void>,
): Promise<Response> {
  let body: Record<string, unknown> | null = null;
  try {
    body = (await request.json()) as Record<string, unknown> | null;
  } catch {
    body = null;
  }
  const chatId = typeof body?.chat_id === "string" ? body.chat_id.trim() : "";
  const parentId = changelogParent(chatId);
  if (!parentId) {
    return Response.json({ error: "Invalid or missing chat_id." }, { status: 400 });
  }

  const chat = await env.DB.prepare(
    "SELECT id, app, login, title, created_at, area, agent FROM active_chats WHERE id = ?",
  )
    .bind(parentId)
    .first<{
      id: string;
      app: string;
      login: string;
      title: string;
      created_at: number;
      area: string | null;
      agent: string | null;
    }>();
  if (!chat) {
    return Response.json({ error: "No such chat." }, { status: 404 });
  }
  const whose = { app: chat.app, login: chat.login, chat: chat.id, title: chat.title };

  const followup = parentId !== chatId;
  if (body?.release_for_sha !== undefined) {
    // The run may have reported a different commit during the GitHub lookup.
    const sha = body.release_for_sha;
    const tag = typeof body.release_tag === "string" ? clipText(body.release_tag, 100) : "";
    const url = typeof body.release_url === "string" ? body.release_url : "";
    const published = typeof body.release_published_at === "string" ? parseIsoMs(body.release_published_at) : null;
    const merged = typeof body.merged_at === "string" ? parseIsoMs(body.merged_at) : null;
    if (!followup || typeof sha !== "string" || !SHA_RE.test(sha) || !tag || !GITHUB_URL_RE.test(url) || !published) {
      return Response.json({ error: "Invalid follow-up release." }, { status: 400 });
    }
    const name = typeof body.release_name === "string" ? clipText(body.release_name, 200) : tag;
    const result = await env.DB.prepare(
      "UPDATE changelog_entries SET release_tag = ?, release_name = ?, release_url = ?, release_published_at = ?," +
        " released_at = ?, merged_at = COALESCE(?, merged_at), track = COALESCE(?, track), updated_at = ?" +
        " WHERE chat_id = ? AND verified_sha = ? AND release_tag IS NULL",
    )
      .bind(tag, name, url, published, published, merged, deriveTrack(tag, null), now, chatId, sha.toLowerCase())
      .run();
    if (!result.meta.changes) {
      return Response.json({ error: "Follow-up changed or already released." }, { status: 409 });
    }
    await released({ ...whose, release: name || tag, url });
    return Response.json({ ok: true, chat_id: chatId, release_tag: tag });
  }

  const existing = await env.DB.prepare("SELECT * FROM changelog_entries WHERE chat_id = ?")
    .bind(chatId)
    .first<ChangelogEntryRow>();

  const agent = followup ? null : parseStoredAgent(chat.agent);
  const shipped = agent?.shipped ? (parseShipped(agent.shipped) ?? null) : null;
  const derived = deriveChangelogMetadata({
    chatTitle: followup ? `Follow-up: ${chatId.slice(parentId.length + 1)}` : chat.title,
    commits: shipped?.commits ?? [],
    area: followup ? null : chat.area,
    now,
  });

  if (body?.category !== undefined && body.category !== null) {
    if (typeof body.category !== "string" || !CATEGORIES.has(body.category as ChangelogCategory)) {
      return Response.json({ error: "Invalid category." }, { status: 400 });
    }
  }
  if (body?.track !== undefined && body.track !== null && body.track !== "") {
    if (typeof body.track !== "string" || !TRACKS.has(body.track as ChangelogTrack)) {
      return Response.json({ error: "Invalid track." }, { status: 400 });
    }
  }
  if (body?.grade !== undefined && body.grade !== null && body.grade !== "") {
    if (typeof body.grade !== "string" || !GRADES.has(body.grade as ChangelogGrade)) {
      return Response.json({ error: "Invalid grade." }, { status: 400 });
    }
  }
  if (
    body?.release_url !== undefined &&
    body.release_url !== null &&
    body.release_url !== "" &&
    (typeof body.release_url !== "string" || !GITHUB_URL_RE.test(body.release_url))
  ) {
    return Response.json({ error: "Invalid release_url." }, { status: 400 });
  }
  if (
    body?.verified_sha !== undefined &&
    body.verified_sha !== null &&
    body.verified_sha !== "" &&
    (typeof body.verified_sha !== "string" || !SHA_RE.test(body.verified_sha))
  ) {
    return Response.json({ error: "Invalid verified_sha." }, { status: 400 });
  }

  const headline =
    typeof body?.headline === "string" && body.headline.trim()
      ? clipText(body.headline, 180)
      : (existing?.headline ?? derived.headline);
  const summary =
    body?.summary !== undefined
      ? typeof body.summary === "string" && body.summary.trim()
        ? clipText(body.summary, 600)
        : null
      : (existing?.summary ?? derived.summary);
  const category = (
    typeof body?.category === "string" ? body.category : (existing?.category ?? derived.category)
  ) as ChangelogCategory;

  const areaProvided = body?.area !== undefined;
  const parsedArea = body?.area === null || body?.area === "" ? null : normalizeArea(body?.area);
  if (areaProvided && body?.area !== null && body?.area !== "" && parsedArea === null) {
    return Response.json({ error: "Invalid area (1..40 chars)." }, { status: 400 });
  }
  const area = areaProvided ? parsedArea : (normalizeArea(existing?.area) ?? derived.area);

  const verifiedSha =
    body?.verified_sha !== undefined
      ? typeof body.verified_sha === "string" && body.verified_sha.trim()
        ? body.verified_sha.trim().toLowerCase()
        : null
      : (existing?.verified_sha ?? derived.verifiedSha);
  const previousRelease = followup && verifiedSha !== existing?.verified_sha ? null : existing;
  const releaseTag =
    body?.release_tag !== undefined
      ? typeof body.release_tag === "string" && body.release_tag.trim()
        ? clipText(body.release_tag, 100)
        : null
      : (previousRelease?.release_tag ?? derived.releaseTag);
  const releaseName =
    body?.release_name !== undefined
      ? typeof body.release_name === "string" && body.release_name.trim()
        ? clipText(body.release_name, 200)
        : null
      : (previousRelease?.release_name ?? derived.releaseName ?? releaseTag);
  const releaseUrl =
    body?.release_url !== undefined
      ? typeof body.release_url === "string" && body.release_url.trim()
        ? body.release_url.trim()
        : null
      : (previousRelease?.release_url ?? derived.releaseUrl);
  const releasePublishedAt =
    body?.release_published_at !== undefined
      ? typeof body.release_published_at === "number" && Number.isFinite(body.release_published_at)
        ? Math.trunc(body.release_published_at)
        : typeof body.release_published_at === "string"
          ? parseIsoMs(body.release_published_at)
          : null
      : (previousRelease?.release_published_at ?? derived.releasePublishedAt);

  const explicitTrack =
    body?.track !== undefined
      ? typeof body.track === "string" && body.track.trim()
        ? (body.track as ChangelogTrack)
        : null
      : undefined;
  const track =
    explicitTrack !== undefined
      ? explicitTrack
      : (deriveTrack(releaseTag, shipped?.commits[0]?.title ?? null) ?? previousRelease?.track ?? derived.track);

  const platform =
    body?.platform !== undefined
      ? typeof body.platform === "string" && body.platform.trim()
        ? clipText(body.platform, 80)
        : null
      : (existing?.platform ?? null);
  const grade =
    body?.grade !== undefined
      ? typeof body.grade === "string" && body.grade.trim()
        ? (body.grade as ChangelogGrade)
        : null
      : (existing?.grade ?? null);
  const hidden =
    body?.hidden !== undefined
      ? body.hidden === true || body.hidden === 1
        ? 1
        : 0
      : (existing?.hidden ?? (derived.hidden ? 1 : 0));
  const shippedAt =
    typeof body?.shipped_at === "number" && Number.isFinite(body.shipped_at)
      ? Math.trunc(body.shipped_at)
      : typeof body?.shipped_at === "string"
        ? (parseIsoMs(body.shipped_at) ?? existing?.shipped_at ?? derived.shippedAt)
        : (existing?.shipped_at ?? derived.shippedAt ?? chat.created_at);
  const openedAt =
    body?.opened_at !== undefined
      ? typeof body.opened_at === "number" && Number.isFinite(body.opened_at)
        ? Math.trunc(body.opened_at)
        : typeof body.opened_at === "string"
          ? parseIsoMs(body.opened_at)
          : null
      : (existing?.opened_at ?? (Number(chat.created_at) || null));
  const mergedAt =
    body?.merged_at !== undefined
      ? typeof body.merged_at === "number" && Number.isFinite(body.merged_at)
        ? Math.trunc(body.merged_at)
        : typeof body.merged_at === "string"
          ? parseIsoMs(body.merged_at)
          : null
      : (previousRelease?.merged_at ?? derived.mergedAt);
  const releasedAt =
    body?.released_at !== undefined
      ? typeof body.released_at === "number" && Number.isFinite(body.released_at)
        ? Math.trunc(body.released_at)
        : typeof body.released_at === "string"
          ? parseIsoMs(body.released_at)
          : null
      : (previousRelease?.released_at ?? derived.releasedAt ?? (releaseTag ? releasePublishedAt : null));
  const builderAgent =
    body?.builder_agent !== undefined
      ? body.builder_agent === null || body.builder_agent === ""
        ? null
        : normalizeBuilderAgent(body.builder_agent)
      : (existing?.builder_agent ?? null);
  const builderModel =
    body?.builder_model !== undefined
      ? body.builder_model === null || body.builder_model === ""
        ? null
        : normalizeBuilderModel(body.builder_model)
      : (existing?.builder_model ?? null);

  const parseOptionalTs = (raw: unknown, fallback: number | null): number | null => {
    if (raw === undefined) {
      return fallback;
    }
    if (typeof raw === "number" && Number.isFinite(raw)) {
      return Math.trunc(raw);
    }
    if (typeof raw === "string") {
      return parseIsoMs(raw);
    }
    return null;
  };
  const sourceRepo =
    body?.source_repo !== undefined
      ? body.source_repo === null || body.source_repo === ""
        ? null
        : normalizeRepoSlug(body.source_repo)
      : (previousRelease?.source_repo ?? null);
  const downstreamRepo =
    body?.downstream_repo !== undefined
      ? body.downstream_repo === null || body.downstream_repo === ""
        ? null
        : normalizeRepoSlug(body.downstream_repo)
      : (existing?.downstream_repo ?? null);
  const downstreamCommitSha =
    body?.downstream_commit_sha !== undefined
      ? typeof body.downstream_commit_sha === "string" && SHA_RE.test(body.downstream_commit_sha.trim())
        ? body.downstream_commit_sha.trim().toLowerCase()
        : null
      : (existing?.downstream_commit_sha ?? null);
  const downstreamCommitUrl =
    body?.downstream_commit_url !== undefined
      ? typeof body.downstream_commit_url === "string" && GITHUB_URL_RE.test(body.downstream_commit_url.trim())
        ? body.downstream_commit_url.trim()
        : null
      : (existing?.downstream_commit_url ?? null);
  const downstreamMergedAt = parseOptionalTs(body?.downstream_merged_at, existing?.downstream_merged_at ?? null);
  const downstreamReleaseTag =
    body?.downstream_release_tag !== undefined
      ? typeof body.downstream_release_tag === "string" && body.downstream_release_tag.trim()
        ? clipText(body.downstream_release_tag, 100)
        : null
      : (existing?.downstream_release_tag ?? null);
  const downstreamReleaseUrl =
    body?.downstream_release_url !== undefined
      ? typeof body.downstream_release_url === "string" && GITHUB_URL_RE.test(body.downstream_release_url.trim())
        ? body.downstream_release_url.trim()
        : null
      : (existing?.downstream_release_url ?? null);
  const downstreamReleasedAt = parseOptionalTs(body?.downstream_released_at, existing?.downstream_released_at ?? null);

  const writes: D1PreparedStatement[] = [
    env.DB.prepare(
      "INSERT INTO changelog_entries" +
        " (chat_id, app, headline, summary, category, area, release_tag, release_name, release_url," +
        "  release_published_at, track, verified_sha, platform, grade, hidden, shipped_at," +
        "  opened_at, merged_at, released_at, builder_agent, builder_model," +
        "  source_repo, downstream_repo, downstream_commit_sha, downstream_commit_url, downstream_merged_at," +
        "  downstream_release_tag, downstream_release_url, downstream_released_at, updated_at)" +
        " VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19, ?20, ?21, ?22, ?23, ?24, ?25, ?26, ?27, ?28, ?29, ?30)" +
        " ON CONFLICT (chat_id) DO UPDATE SET" +
        "  headline = excluded.headline," +
        "  summary = excluded.summary," +
        "  category = excluded.category," +
        "  area = excluded.area," +
        "  release_tag = excluded.release_tag," +
        "  release_name = excluded.release_name," +
        "  release_url = excluded.release_url," +
        "  release_published_at = excluded.release_published_at," +
        "  track = excluded.track," +
        "  verified_sha = excluded.verified_sha," +
        "  platform = excluded.platform," +
        "  grade = excluded.grade," +
        "  hidden = excluded.hidden," +
        "  shipped_at = excluded.shipped_at," +
        "  opened_at = excluded.opened_at," +
        "  merged_at = excluded.merged_at," +
        "  released_at = excluded.released_at," +
        "  builder_agent = excluded.builder_agent," +
        "  builder_model = excluded.builder_model," +
        "  source_repo = excluded.source_repo," +
        "  downstream_repo = excluded.downstream_repo," +
        "  downstream_commit_sha = excluded.downstream_commit_sha," +
        "  downstream_commit_url = excluded.downstream_commit_url," +
        "  downstream_merged_at = excluded.downstream_merged_at," +
        "  downstream_release_tag = excluded.downstream_release_tag," +
        "  downstream_release_url = excluded.downstream_release_url," +
        "  downstream_released_at = excluded.downstream_released_at," +
        "  updated_at = excluded.updated_at",
    ).bind(
      chatId,
      chat.app,
      headline,
      summary,
      category,
      area,
      releaseTag,
      releaseName,
      releaseUrl,
      releasePublishedAt,
      track,
      verifiedSha,
      platform,
      grade,
      hidden,
      shippedAt,
      openedAt,
      mergedAt,
      releasedAt,
      builderAgent,
      builderModel,
      sourceRepo,
      downstreamRepo,
      downstreamCommitSha,
      downstreamCommitUrl,
      downstreamMergedAt,
      downstreamReleaseTag,
      downstreamReleaseUrl,
      downstreamReleasedAt,
      now,
    ),
  ];
  if (areaProvided && !followup) {
    writes.push(env.DB.prepare("UPDATE chats SET area = ? WHERE id = ?").bind(area, chatId));
  }
  await env.DB.batch(writes);
  if (downstreamReleasedAt && !existing?.downstream_released_at && downstreamReleaseTag && downstreamReleaseUrl) {
    await released({ ...whose, release: downstreamReleaseTag, url: downstreamReleaseUrl });
  }
  return Response.json({
    ok: true,
    chat_id: chatId,
    headline,
    area,
    release_tag: releaseTag,
    builder_agent: builderAgent,
    builder_model: builderModel,
  });
}

/**
 * `GET /runner/changelog/unreleased`: lists all shipped chats that still have at least one commit with
 * `release === null` (or a `changelog_entries` row missing `release_tag` / `merged_at` / `released_at`) so
 * `rex-runner sync-releases` can promote them against GitHub Releases without pulling all chats.
 * With `?backfill=1`, also includes released chats missing `commit.at`, `commit.release.published_at`, `opened_at`,
 * `builder_agent`, or with inconsistent `released_at < merged_at`.
 */
export async function runnerUnreleasedChangelog(
  request: Request,
  env: FeatureKitEnv,
  apps: Record<string, AppConfig>,
): Promise<Response> {
  const url = new URL(request.url);
  const backfill = url.searchParams.get("backfill") === "1" || url.searchParams.get("backfill") === "true";

  const after = url.searchParams.get("followup_after") ?? "";
  if (after && !changelogParent(after)) {
    return Response.json({ error: "Invalid follow-up cursor." }, { status: 400 });
  }
  const { results } = await env.DB.prepare(
    "SELECT c.id, c.app, c.login, c.title, c.area, c.agent, c.created_at," +
      " ce.release_tag AS entry_release_tag, ce.opened_at AS entry_opened_at," +
      " ce.merged_at AS entry_merged_at, ce.released_at AS entry_released_at," +
      " ce.builder_agent AS entry_builder_agent, ce.builder_model AS entry_builder_model," +
      " ce.source_repo AS entry_source_repo, ce.downstream_repo AS entry_downstream_repo," +
      " ce.downstream_merged_at AS entry_downstream_merged_at, ce.downstream_released_at AS entry_downstream_released_at" +
      " FROM active_chats c LEFT JOIN changelog_entries ce ON ce.chat_id = c.id" +
      " WHERE c.kind = 'agent' AND c.agent IS NOT NULL AND ? = ''" +
      " ORDER BY c.created_at DESC",
  )
    .bind(after)
    .all<{
      id: string;
      app: string;
      login: string;
      title: string;
      area: string | null;
      agent: string;
      created_at: number;
      entry_release_tag: string | null;
      entry_opened_at: number | null;
      entry_merged_at: number | null;
      entry_released_at: number | null;
      entry_builder_agent: string | null;
      entry_builder_model: string | null;
      entry_source_repo: string | null;
      entry_downstream_repo: string | null;
      entry_downstream_merged_at: number | null;
      entry_downstream_released_at: number | null;
    }>();

  const items: Array<{
    chat_id: string;
    app: string;
    login: string;
    repo: string;
    title: string;
    area: string | null;
    agent: AgentSide;
    commits: ShippedCommit[];
    entry_release_tag: string | null;
    entry_merged_at: number | null;
    entry_released_at: number | null;
    entry_builder_agent: string | null;
    entry_builder_model: string | null;
    entry_source_repo: string | null;
    entry_downstream_repo: string | null;
    entry_downstream_merged_at: number | null;
    entry_downstream_released_at: number | null;
  }> = [];

  for (const row of results ?? []) {
    const cfg = apps[row.app];
    if (!cfg || cfg.echo) {
      continue;
    }
    const agent = parseStoredAgent(row.agent);
    const shipped = agent?.shipped ? (parseShipped(agent.shipped) ?? null) : null;
    if (!agent || !shipped || shipped.commits.length === 0) {
      continue;
    }
    const hasUnreleasedCommit = shipped.commits.some((commit) => commit.release === null);
    const allReleased = !hasUnreleasedCommit;
    const entryMissingRelease = row.entry_release_tag === null;
    const entryMissingMilestones = row.entry_merged_at === null || (allReleased && row.entry_released_at === null);
    const missingCommitMetadata = shipped.commits.some(
      (commit) => commit.at === null || (commit.release !== null && !commit.release.published_at),
    );
    const commitRepos = new Set(
      shipped.commits.map((c) => extractCommitRepo(c.url)).filter((r): r is string => r !== null),
    );
    const isCrossRepo = commitRepos.size === 1 && [...commitRepos][0].toLowerCase() !== cfg.repo.toLowerCase();
    const isUnprefixedKitRelease = row.entry_release_tag !== null && /^v\d/i.test(row.entry_release_tag);
    const pendingDownstream =
      (isCrossRepo || row.entry_downstream_repo !== null) && row.entry_downstream_released_at === null;
    const invertedMilestones =
      row.entry_released_at !== null &&
      row.entry_merged_at !== null &&
      row.entry_released_at < row.entry_merged_at - 5 * 60_000;
    const needsBackfill =
      backfill &&
      (missingCommitMetadata ||
        row.entry_opened_at === null ||
        row.entry_builder_agent === null ||
        invertedMilestones ||
        row.entry_source_repo === null ||
        (isUnprefixedKitRelease && row.entry_downstream_released_at === null));
    if (
      !hasUnreleasedCommit &&
      !entryMissingRelease &&
      !entryMissingMilestones &&
      !pendingDownstream &&
      !needsBackfill
    ) {
      continue;
    }
    items.push({
      chat_id: row.id,
      app: row.app,
      login: row.login,
      repo: cfg.repo,
      title: row.title,
      area: row.area,
      agent: { ...agent, shipped },
      commits: shipped.commits,
      entry_release_tag: row.entry_release_tag,
      entry_merged_at: row.entry_merged_at,
      entry_released_at: row.entry_released_at,
      entry_builder_agent: row.entry_builder_agent,
      entry_builder_model: row.entry_builder_model,
      entry_source_repo: row.entry_source_repo,
      entry_downstream_repo: row.entry_downstream_repo,
      entry_downstream_merged_at: row.entry_downstream_merged_at,
      entry_downstream_released_at: row.entry_downstream_released_at,
    });
  }

  // Separate run-only entries keep older runners from replaying a parent agent for them.
  const runs = await env.DB.prepare(
    "SELECT ce.chat_id, ce.app, ce.source_repo, ce.verified_sha" +
      " FROM changelog_entries ce JOIN active_chats c ON c.id = ce.parent_chat_id" +
      " WHERE ce.parent_chat_id <> ce.chat_id AND ce.verified_sha IS NOT NULL AND ce.release_tag IS NULL" +
      " AND ce.chat_id > ? ORDER BY ce.chat_id LIMIT 101",
  )
    .bind(after)
    .all<{ chat_id: string; app: string; source_repo: string | null; verified_sha: string }>();
  const followups = [];
  for (const row of runs.results.slice(0, 100)) {
    const cfg = apps[row.app];
    if (!cfg || cfg.echo || !SHA_RE.test(row.verified_sha)) continue;
    followups.push({
      chat_id: row.chat_id,
      repo: row.source_repo || cfg.repo,
      verified_sha: row.verified_sha,
    });
  }
  const followup_after = runs.results.length > 100 ? runs.results[99].chat_id : undefined;
  return Response.json({ items, followups, followup_after }, { headers: { "Cache-Control": "no-store" } });
}

// --- Media streaming endpoints ---------------------------------------------------------------------------------------

function mediaHeaders(mediaType: string, contentLength: number, range?: { start: number; end: number; total: number }) {
  const headers: Record<string, string> = {
    "Content-Type": mediaType,
    "Content-Length": String(contentLength),
    "Accept-Ranges": "bytes",
    "Cache-Control": "private, no-store",
  };
  if (range) {
    headers["Content-Range"] = `bytes ${range.start}-${range.end}/${range.total}`;
  }
  return headers;
}

function serveBytesWithRange(request: Request, bytes: Uint8Array, mediaType: string): Response {
  const total = bytes.byteLength;
  const rangeHeader = request.headers.get("Range");
  const parsed = parseByteRange(rangeHeader, total);
  if (parsed === "invalid") {
    return new Response("Range Not Satisfiable\n", {
      status: 416,
      headers: { "Content-Range": `bytes */${total}`, "Accept-Ranges": "bytes" },
    });
  }
  if (parsed) {
    const slice = bytes.subarray(parsed.start, parsed.end + 1);
    return new Response(request.method === "HEAD" ? null : slice, {
      status: 206,
      headers: mediaHeaders(mediaType, slice.byteLength, { start: parsed.start, end: parsed.end, total }),
    });
  }
  return new Response(request.method === "HEAD" ? null : bytes, {
    status: 200,
    headers: mediaHeaders(mediaType, total),
  });
}

async function serveR2RawWithRange(
  request: Request,
  bucket: R2Bucket,
  r2Key: string,
  mediaType: string,
  knownSize: number | null,
): Promise<Response> {
  const rangeHeader = request.headers.get("Range");
  if (rangeHeader) {
    let total = knownSize;
    if (total === null || total <= 0) {
      const probe = await bucket.get(r2Key);
      if (!probe) {
        return new Response("not found\n", { status: 404 });
      }
      total = probe.size;
    }
    const parsed = parseByteRange(rangeHeader, total);
    if (parsed === "invalid") {
      return new Response("Range Not Satisfiable\n", {
        status: 416,
        headers: { "Content-Range": `bytes */${total}`, "Accept-Ranges": "bytes" },
      });
    }
    if (parsed) {
      const ranged = await bucket.get(r2Key, { range: { offset: parsed.start, length: parsed.length } });
      if (!ranged) {
        return new Response("not found\n", { status: 404 });
      }
      return new Response(request.method === "HEAD" ? null : (ranged.body as BodyInit), {
        status: 206,
        headers: mediaHeaders(mediaType, parsed.length, { start: parsed.start, end: parsed.end, total }),
      });
    }
  }
  const object = await bucket.get(r2Key);
  if (!object) {
    return new Response("not found\n", { status: 404 });
  }
  return new Response(request.method === "HEAD" ? null : (object.body as BodyInit), {
    status: 200,
    headers: mediaHeaders(mediaType, object.size),
  });
}

async function authorizeMediaRequest(
  request: Request,
  env: FeatureKitEnv,
  resourceKey: string,
  hasAuth: boolean,
  nowMs: number,
): Promise<boolean> {
  if (hasAuth) {
    return true;
  }
  const url = new URL(request.url);
  return verifyMediaSignature(
    resourceKey,
    url.searchParams.get("exp"),
    url.searchParams.get("sig"),
    mediaSigningSecret(env),
    nowMs,
  );
}

/** `GET /changelog/media/chat/:chatId/:msgId/:idx`: serves an original user screenshot or video with Range support. */
export async function changelogChatMediaResponse(
  request: Request,
  env: FeatureKitEnv,
  chatId: string,
  msgId: string,
  idx: number,
  hasAuth: boolean,
  nowMs: number,
): Promise<Response> {
  if (!isFeedbackId(chatId) || !MESSAGE_ID_RE.test(msgId) || !Number.isInteger(idx) || idx < 0) {
    return new Response("not found\n", { status: 404 });
  }
  const ok = await authorizeMediaRequest(request, env, `chat:${chatId}:${msgId}:${idx}`, hasAuth, nowMs);
  if (!ok) {
    return new Response("unauthorized\n", { status: 401 });
  }
  const row = await env.DB.prepare(
    "SELECT i.r2_key, i.media_type, i.size FROM images i JOIN messages m ON m.id = i.message" +
      " JOIN active_chats c ON c.id = m.chat WHERE m.chat = ? AND i.message = ? AND i.idx = ? AND (m.status IS NULL OR m.status != 'removed')",
  )
    .bind(chatId, msgId, idx)
    .first<{ r2_key: string; media_type: string; size: number | null }>();
  if (!row) {
    return new Response("not found\n", { status: 404 });
  }
  if (isVideo(row.media_type) || row.r2_key.startsWith("images/")) {
    return serveR2RawWithRange(request, env.FEEDBACK, row.r2_key, row.media_type, row.size);
  }
  const object = await env.FEEDBACK.get(row.r2_key);
  if (!object) {
    return new Response("not found\n", { status: 404 });
  }
  const image = await object.json<FeedbackImage>();
  const bytes = Uint8Array.from(atob(image.data), (char) => char.charCodeAt(0));
  return serveBytesWithRange(request, bytes, image.media_type || row.media_type);
}

/** `GET /changelog/media/after/:mediaId`: serves a `changelog_media` object raw from R2 with native HTTP Range support. */
export async function changelogAfterMediaResponse(
  request: Request,
  env: FeatureKitEnv,
  mediaId: string,
  hasAuth: boolean,
  nowMs: number,
): Promise<Response> {
  if (!MEDIA_ID_RE.test(mediaId)) {
    return new Response("not found\n", { status: 404 });
  }
  const ok = await authorizeMediaRequest(request, env, `after:${mediaId}`, hasAuth, nowMs);
  if (!ok) {
    return new Response("unauthorized\n", { status: 401 });
  }
  const row = await env.DB.prepare(
    "SELECT r2_key, media_type, size FROM changelog_media WHERE id = ? AND parent_chat_id IN (SELECT id FROM active_chats)",
  )
    .bind(mediaId)
    .first<{ r2_key: string; media_type: string; size: number }>();
  if (!row) {
    return new Response("not found\n", { status: 404 });
  }
  return serveR2RawWithRange(request, env.FEEDBACK, row.r2_key, row.media_type, row.size);
}

// --- GET /changelog.json ---------------------------------------------------------------------------------------------

interface ChangelogEntryRow {
  chat_id: string;
  parent_chat_id: string;
  app: string;
  headline: string;
  summary: string | null;
  category: ChangelogCategory;
  area: string | null;
  release_tag: string | null;
  release_name: string | null;
  release_url: string | null;
  release_published_at: number | null;
  track: ChangelogTrack | null;
  verified_sha: string | null;
  platform: string | null;
  grade: ChangelogGrade | null;
  hidden: number;
  shipped_at: number;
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
  updated_at: number;
  chat_created_at?: number | null;
  chat_area?: string | null;
  agent?: string | null;
  /** `chats.agent.shipped` only, as JSON text: the agent JSON also holds the whole transcript. */
  shipped_json?: string | null;
}

interface ChatImageRow {
  chat: string;
  message: string;
  idx: number;
  media_type: string;
  size: number | null;
  duration_ms: number | null;
}

interface ChangelogMediaRow {
  id: string;
  chat_id: string;
  side: ChangelogMediaSide;
  kind: ChangelogMediaKind;
  media_type: string;
  size: number;
  width: number | null;
  height: number | null;
  duration_ms: number | null;
  caption: string | null;
  idx: number;
  created_at: number;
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

function parseStoredShipped(raw: string | null | undefined): Shipped | null {
  if (!raw) {
    return null;
  }
  try {
    return parseShipped(JSON.parse(raw)) ?? null;
  } catch {
    return null;
  }
}

interface MediaCountRow {
  chat: string;
  n: number;
}

/** Loads full media rows for just these chats, in chunks that stay under D1's bound-parameter limit. */
async function loadMediaForChats(
  env: FeatureKitEnv,
  chatIds: string[],
): Promise<{ chatImgs: ChatImageRow[]; clMedia: ChangelogMediaRow[] }> {
  const chatImgs: ChatImageRow[] = [];
  const clMedia: ChangelogMediaRow[] = [];
  for (let i = 0; i < chatIds.length; i += MEDIA_LOOKUP_CHUNK) {
    const ids = chatIds.slice(i, i + MEDIA_LOOKUP_CHUNK);
    const marks = ids.map(() => "?").join(",");
    const [imgRes, clRes] = await Promise.all([
      env.DB.prepare(
        "SELECT m.chat AS chat, i.message AS message, i.idx AS idx, i.media_type AS media_type, i.size AS size, i.duration_ms AS duration_ms" +
          " FROM images i JOIN messages m ON m.id = i.message" +
          ` WHERE m.chat IN (${marks}) AND (m.status IS NULL OR m.status != 'removed')` +
          " ORDER BY m.at ASC, i.idx ASC",
      )
        .bind(...ids)
        .all<ChatImageRow>(),
      env.DB.prepare(
        "SELECT id, chat_id, side, kind, media_type, size, width, height, duration_ms, caption, idx, created_at" +
          ` FROM changelog_media WHERE chat_id IN (${marks}) ORDER BY idx ASC, created_at ASC`,
      )
        .bind(...ids)
        .all<ChangelogMediaRow>(),
    ]);
    chatImgs.push(...(imgRes.results ?? []));
    clMedia.push(...(clRes.results ?? []));
  }
  return { chatImgs, clMedia };
}

/** Serves cursor-paginated changelog entries, sticky release rail counts, facets, and 6h pre-signed media URLs. */
export async function changelogJsonResponse(
  request: Request,
  env: FeatureKitEnv,
  apps: Record<string, AppConfig>,
  nowMs: number,
): Promise<Response> {
  const url = new URL(request.url);
  const rawApp = url.searchParams.get("app");
  const appFilter = rawApp && rawApp !== "all" && APP_SLUG_RE.test(rawApp) ? rawApp : null;
  const rawTrack = url.searchParams.get("track");
  const trackFilter = rawTrack && TRACKS.has(rawTrack as ChangelogTrack) ? (rawTrack as ChangelogTrack) : null;
  const rawCategory = url.searchParams.get("category");
  const categoryFilter =
    rawCategory && CATEGORIES.has(rawCategory as ChangelogCategory) ? (rawCategory as ChangelogCategory) : null;
  const areaFilter = normalizeArea(url.searchParams.get("area"));
  const mediaOnly = url.searchParams.get("media") === "1" || url.searchParams.get("media") === "true";
  const includeOps = url.searchParams.get("include_ops") === "1" || url.searchParams.get("include_ops") === "true";
  const searchQuery = (url.searchParams.get("q") ?? "").trim().toLowerCase();
  const cursor = decodeChangelogCursor(url.searchParams.get("cursor"));
  // `focus`: a linked entry (`/changelog#<chat>`) the page wants on first load, wherever it falls in the list.
  const rawFocus = url.searchParams.get("focus");
  const focusId = rawFocus && FOCUS_ID_RE.test(rawFocus) ? rawFocus : null;
  const rawLimit = Number(url.searchParams.get("limit") ?? DEFAULT_PAGE_LIMIT);
  const limit = Number.isInteger(rawLimit) && rawLimit > 0 ? Math.min(rawLimit, MAX_PAGE_LIMIT) : DEFAULT_PAGE_LIMIT;

  const echoApps = new Set(
    Object.entries(apps)
      .filter(([, cfg]) => cfg.echo)
      .map(([slug]) => slug),
  );

  // Pull matching candidate entries ordered by (unreleased first, then release_published_at DESC, shipped_at DESC).
  const where: string[] = [];
  const binds: unknown[] = [];
  if (!includeOps) {
    where.push("ce.hidden = 0");
  }
  if (appFilter) {
    where.push("ce.app = ?");
    binds.push(appFilter);
  }
  const whereSql = where.length ? `WHERE ${where.join(" AND ")}` : "";

  // Only counts for every entry (facets, the media filter, card layout); full media rows are loaded below for the
  // page alone. `shipped` is pulled out in SQL: the agent JSON also carries the whole transcript.
  const [entryRes, chatImgCountRes, clMediaCountRes] = await Promise.all([
    env.DB.prepare(
      "SELECT ce.chat_id, ce.parent_chat_id, ce.app, ce.headline, ce.summary, ce.category, ce.area," +
        " ce.release_tag, ce.release_name, ce.release_url, ce.release_published_at, ce.track, ce.verified_sha," +
        " ce.platform, ce.grade, ce.hidden, ce.shipped_at, ce.opened_at, ce.merged_at, ce.released_at," +
        " ce.builder_agent, ce.builder_model, ce.updated_at, c.created_at AS chat_created_at," +
        " CASE WHEN ce.chat_id = c.id THEN c.area END AS chat_area," +
        " CASE WHEN ce.chat_id = c.id AND json_valid(c.agent) THEN json_extract(c.agent, '$.shipped') END AS shipped_json" +
        ` FROM changelog_entries ce JOIN active_chats c ON c.id = ce.parent_chat_id ${whereSql}` +
        ` ORDER BY COALESCE(ce.release_published_at, ${UNRELEASED_SORT_KEY}) DESC, ce.shipped_at DESC, ce.chat_id DESC`,
    )
      .bind(...binds)
      .all<ChangelogEntryRow>(),
    env.DB.prepare(
      "SELECT m.chat AS chat, COUNT(*) AS n" +
        " FROM images i JOIN messages m ON m.id = i.message" +
        " JOIN changelog_entries ce ON ce.chat_id = m.chat" +
        " WHERE (m.status IS NULL OR m.status != 'removed')" +
        " GROUP BY m.chat",
    ).all<MediaCountRow>(),
    env.DB.prepare("SELECT chat_id AS chat, COUNT(*) AS n FROM changelog_media GROUP BY chat_id").all<MediaCountRow>(),
  ]);

  const chatImgCount = new Map<string, number>();
  for (const row of chatImgCountRes.results ?? []) {
    chatImgCount.set(row.chat, Number(row.n));
  }
  const clMediaCount = new Map<string, number>();
  for (const row of clMediaCountRes.results ?? []) {
    clMediaCount.set(row.chat, Number(row.n));
  }

  // Filter rows and compute facet + sticky release rail counts.
  const appCounts = new Map<string, number>();
  const trackCounts = new Map<ChangelogTrack, number>();
  const categoryCounts = new Map<ChangelogCategory, number>();
  const areaCounts = new Map<string, number>();
  const releaseBuckets = new Map<string, ChangelogReleaseBucket>();

  interface PreparedRow {
    row: ChangelogEntryRow;
    effectiveArea: string | null;
    commits: ShippedCommit[];
    prs: Shipped["prs"];
    hasMedia: boolean;
    sortPublished: number;
  }

  const matched: PreparedRow[] = [];
  for (const row of entryRes.results ?? []) {
    if (echoApps.has(row.app) && appFilter !== row.app) {
      continue;
    }
    const shipped = parseStoredShipped(row.shipped_json);
    const commits = shipped?.commits ?? [];
    const prs = shipped?.prs ?? [];
    const effectiveArea = normalizeArea(row.area) ?? normalizeArea(row.chat_area);
    const beforeCount = chatImgCount.get(row.chat_id) ?? 0;
    const extraCount = clMediaCount.get(row.chat_id) ?? 0;
    const hasMedia = beforeCount + extraCount > 0;

    // Facets before narrowing by track/category/area/media/q so filter pills stay discoverable.
    appCounts.set(row.app, (appCounts.get(row.app) ?? 0) + 1);
    if (row.track) {
      trackCounts.set(row.track, (trackCounts.get(row.track) ?? 0) + 1);
    }
    categoryCounts.set(row.category, (categoryCounts.get(row.category) ?? 0) + 1);
    if (effectiveArea) {
      areaCounts.set(effectiveArea, (areaCounts.get(effectiveArea) ?? 0) + 1);
    }

    if (trackFilter && row.track !== trackFilter) {
      continue;
    }
    if (categoryFilter && row.category !== categoryFilter) {
      continue;
    }
    if (areaFilter && (effectiveArea ?? "").toLowerCase() !== areaFilter.toLowerCase()) {
      continue;
    }
    if (mediaOnly && !hasMedia) {
      continue;
    }
    if (searchQuery) {
      const hay = [
        row.chat_id,
        row.app,
        row.headline,
        row.summary ?? "",
        effectiveArea ?? "",
        row.release_tag ?? "",
        row.release_name ?? "",
        row.platform ?? "",
        row.builder_agent ?? "",
        row.builder_model ?? "",
        ...commits.map((c) => `${c.sha} ${c.title}`),
        ...prs.map((p) => `#${p.number} ${p.title}`),
      ]
        .join(" ")
        .toLowerCase();
      if (!hay.includes(searchQuery)) {
        continue;
      }
    }

    const relKey = row.release_tag ? `rel-${row.app}-${row.release_tag}` : "rel-unreleased";
    const bucket = releaseBuckets.get(relKey);
    if (bucket) {
      bucket.count += 1;
      if (
        row.release_published_at !== null &&
        (bucket.published_at === null || row.release_published_at > bucket.published_at)
      ) {
        bucket.published_at = row.release_published_at;
      }
    } else {
      releaseBuckets.set(relKey, {
        key: relKey,
        app: row.release_tag ? row.app : null,
        tag: row.release_tag,
        name: row.release_tag ? row.release_name || row.release_tag : "Unreleased / On main",
        url: row.release_url,
        published_at: row.release_published_at,
        track: row.track,
        count: 1,
      });
    }

    matched.push({
      row,
      effectiveArea,
      commits,
      prs,
      hasMedia,
      sortPublished: row.release_published_at ?? UNRELEASED_SORT_KEY,
    });
  }

  // Apply keyset cursor pagination on `(sortPublished DESC, shipped_at DESC, chat_id DESC)`.
  const afterCursor = cursor
    ? matched.filter((item) => {
        if (item.sortPublished !== cursor.p) {
          return item.sortPublished < cursor.p;
        }
        if (item.row.shipped_at !== cursor.s) {
          return item.row.shipped_at < cursor.s;
        }
        return item.row.chat_id < cursor.id;
      })
    : matched;

  const pageSlice = afterCursor.slice(0, limit);
  const hasMore = afterCursor.length > limit;
  const last = pageSlice.at(-1);
  const nextCursor =
    hasMore && last
      ? encodeChangelogCursor({ p: last.sortPublished, s: last.row.shipped_at, id: last.row.chat_id })
      : null;

  // The linked entry, when it matches the filters but is not on this page.
  const focusItem =
    focusId && !pageSlice.some((item) => item.row.chat_id === focusId)
      ? (matched.find((item) => item.row.chat_id === focusId) ?? null)
      : null;

  const mediaChats = pageSlice.map((item) => item.row.chat_id);
  if (focusItem) {
    mediaChats.push(focusItem.row.chat_id);
  }
  const { chatImgs: pageChatImgs, clMedia: pageClMedia } = await loadMediaForChats(env, mediaChats);
  const chatImgsByChat = new Map<string, ChatImageRow[]>();
  for (const row of pageChatImgs) {
    const list = chatImgsByChat.get(row.chat);
    if (list) {
      list.push(row);
    } else {
      chatImgsByChat.set(row.chat, [row]);
    }
  }
  const clMediaByChat = new Map<string, ChangelogMediaRow[]>();
  for (const row of pageClMedia) {
    const list = clMediaByChat.get(row.chat_id);
    if (list) {
      list.push(row);
    } else {
      clMediaByChat.set(row.chat_id, [row]);
    }
  }

  const secret = mediaSigningSecret(env);
  const toDto = async (item: PreparedRow): Promise<ChangelogEntryDto> => {
    const { row } = item;
    const chatImgs = chatImgsByChat.get(row.chat_id) ?? [];
    const extraMedia = clMediaByChat.get(row.chat_id) ?? [];

    const beforeFromChat: ChangelogMediaItem[] = await Promise.all(
      chatImgs.map(async (img) => ({
        id: `${img.message}-${img.idx}`,
        side: "before" as const,
        kind: isVideo(img.media_type) ? ("video" as const) : ("image" as const),
        media_type: img.media_type,
        size: img.size,
        width: null,
        height: null,
        duration_ms: img.duration_ms,
        caption: null,
        url: await signMediaUrl(
          `/changelog/media/chat/${encodeURIComponent(row.chat_id)}/${encodeURIComponent(img.message)}/${img.idx}`,
          `chat:${row.chat_id}:${img.message}:${img.idx}`,
          secret,
          nowMs,
        ),
      })),
    );

    const signedExtra = await Promise.all(
      extraMedia.map(async (m) => ({
        id: m.id,
        side: m.side,
        kind: m.kind,
        media_type: m.media_type,
        size: m.size,
        width: m.width,
        height: m.height,
        duration_ms: m.duration_ms,
        caption: m.caption,
        url: await signMediaUrl(`/changelog/media/after/${encodeURIComponent(m.id)}`, `after:${m.id}`, secret, nowMs),
      })),
    );

    const beforeMedia = [...beforeFromChat, ...signedExtra.filter((m) => m.side === "before")];
    const afterMedia = signedExtra.filter((m) => m.side === "after");

    return {
      chat_id: row.chat_id,
      ...(row.parent_chat_id !== row.chat_id ? { parent_chat_id: row.parent_chat_id } : {}),
      app: row.app,
      repo: apps[row.app]?.repo ?? null,
      headline: row.headline,
      summary: row.summary,
      category: row.category,
      area: item.effectiveArea,
      release_tag: row.release_tag,
      release_name: row.release_name,
      release_url: row.release_url,
      release_published_at: row.release_published_at,
      track: row.track,
      verified_sha: row.verified_sha,
      platform: row.platform,
      grade: row.grade,
      hidden: row.hidden === 1,
      shipped_at: row.shipped_at,
      opened_at: row.opened_at ?? (row.chat_created_at ? Number(row.chat_created_at) : null),
      merged_at: row.merged_at ?? row.shipped_at,
      released_at: row.release_tag ? (row.released_at ?? row.release_published_at) : null,
      builder_agent: row.builder_agent,
      builder_model: row.builder_model,
      updated_at: row.updated_at,
      commits: item.commits,
      prs: item.prs,
      before_media: beforeMedia,
      after_media: afterMedia,
      has_media: beforeMedia.length > 0 || afterMedia.length > 0,
    };
  };
  const entries: ChangelogEntryDto[] = await Promise.all(pageSlice.map(toDto));
  const focusEntry = focusItem ? await toDto(focusItem) : null;

  const metricsInputs: MetricsSourceItem[] = matched.map(({ row, effectiveArea, commits }) => ({
    chat_id: row.chat_id,
    app: row.app,
    app_repo: apps[row.app]?.repo ?? null,
    headline: row.headline,
    category: row.category,
    area: effectiveArea,
    release_tag: row.release_tag,
    release_url: row.release_url,
    track: row.track,
    hidden: row.hidden === 1,
    opened_at: row.opened_at ?? (row.chat_created_at ? Number(row.chat_created_at) : null),
    merged_at: row.merged_at ?? row.shipped_at,
    released_at: row.release_tag ? (row.released_at ?? row.release_published_at) : null,
    builder_agent: row.builder_agent,
    builder_model: row.builder_model,
    commits,
  }));
  const leadTimeSummary = computeLeadTimeSummary(metricsInputs, nowMs, 30);

  // Build app list preserving configured apps plus any observed in D1.
  const appList: Array<{ app: string; repo: string | null; count: number }> = [];
  const seenApps = new Set<string>();
  for (const [slug, cfg] of Object.entries(apps)) {
    if (cfg.echo && appFilter !== slug) {
      continue;
    }
    seenApps.add(slug);
    appList.push({ app: slug, repo: cfg.repo, count: appCounts.get(slug) ?? 0 });
  }
  for (const [slug, count] of appCounts.entries()) {
    if (!seenApps.has(slug)) {
      appList.push({ app: slug, repo: apps[slug]?.repo ?? null, count });
    }
  }

  const releases = [...releaseBuckets.values()].sort((a, b) => {
    const ap = a.tag === null ? UNRELEASED_SORT_KEY : (a.published_at ?? 0);
    const bp = b.tag === null ? UNRELEASED_SORT_KEY : (b.published_at ?? 0);
    if (ap !== bp) {
      return bp - ap;
    }
    return a.key.localeCompare(b.key);
  });

  const tracks = (["ios", "mac", "worker", "web"] as const)
    .filter((t) => (trackCounts.get(t) ?? 0) > 0)
    .map((t) => ({ track: t, count: trackCounts.get(t) ?? 0 }));

  const categories = (["feature", "fix", "design", "perf", "ops"] as const)
    .filter((c) => (categoryCounts.get(c) ?? 0) > 0)
    .map((c) => ({ category: c, count: categoryCounts.get(c) ?? 0 }));

  const areas = [...areaCounts.entries()]
    .sort((a, b) => compareAreas(a[0], b[0]))
    .map(([area, count]) => ({ area, count }));

  return Response.json(
    {
      now_ms: nowMs,
      total_count: matched.length,
      lead_time_summary: leadTimeSummary,
      apps: appList,
      tracks,
      categories,
      areas,
      releases,
      entries,
      next_cursor: nextCursor,
      focus_entry: focusEntry,
    },
    { headers: { "Cache-Control": "no-store" } },
  );
}

// --- Self-contained /changelog HTML UI -------------------------------------------------------------------------------

const CHANGELOG_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="robots" content="noindex, nofollow">
<title>FeedbackKit — Visual Changelog</title>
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
    --shadow-lg: 0 18px 48px rgba(31, 35, 40, 0.22);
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
      --shadow-lg: 0 20px 56px rgba(0, 0, 0, 0.56);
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
    --shadow-lg: 0 20px 56px rgba(0, 0, 0, 0.56);
  }
  html { -webkit-text-size-adjust: 100%; text-size-adjust: 100%; scroll-behavior: smooth; }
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
  a:focus-visible, button:focus-visible, input:focus-visible, select:focus-visible {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }
  .shell {
    max-width: 96rem;
    margin: 0 auto;
    padding: 1.1rem max(1rem, env(safe-area-inset-right, 0px)) 3rem max(1rem, env(safe-area-inset-left, 0px));
    display: flex;
    flex-direction: column;
    gap: 1rem;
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
    padding: 0.14rem 0.5rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    display: inline-flex;
    align-items: center;
    gap: 0.28rem;
    white-space: nowrap;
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
  .auth-box a { color: var(--accent); font-weight: 600; }
  .more-media { grid-column: 1 / -1; justify-self: start; }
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

  .filters-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 12px;
    padding: 0.85rem 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    box-shadow: var(--shadow);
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
  .search-row {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    align-items: center;
    justify-content: space-between;
  }
  .search-input {
    flex: 1 1 16rem;
    max-width: 28rem;
    min-height: 2.35rem;
    padding: 0.35rem 0.8rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--bg);
    color: var(--text);
    font-family: var(--sans);
    font-size: 0.92rem;
  }
  .meta-line { font-size: 0.84rem; color: var(--text-dim); font-variant-numeric: tabular-nums; }

  .mobile-jump {
    display: none;
    position: sticky;
    top: 0.4rem;
    z-index: 20;
    background: var(--surface);
    border: 1px solid var(--border-strong);
    border-radius: 10px;
    padding: 0.45rem 0.75rem;
    box-shadow: var(--shadow);
    align-items: center;
    gap: 0.5rem;
  }
  .mobile-jump select {
    flex: 1;
    font-family: var(--sans);
    font-size: 0.9rem;
    background: var(--bg);
    color: var(--text);
    border: 1px solid var(--border);
    border-radius: 6px;
    padding: 0.35rem 0.5rem;
  }

  .layout {
    display: grid;
    grid-template-columns: 14.5rem minmax(0, 1fr);
    gap: 1.4rem;
    align-items: start;
  }
  .rail {
    position: sticky;
    top: 1rem;
    max-height: calc(100vh - 2rem);
    overflow-y: auto;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 12px;
    padding: 0.75rem;
    box-shadow: var(--shadow);
  }
  .rail-title {
    margin: 0 0 0.5rem;
    font-size: 0.76rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.05em;
    color: var(--text-dim);
  }
  .rail-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }
  .rail-link {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem;
    padding: 0.42rem 0.55rem;
    border-radius: 8px;
    text-decoration: none;
    color: var(--text);
    font-size: 0.84rem;
    border: 1px solid transparent;
  }
  .rail-link:hover { background: var(--surface-2); color: var(--accent); }
  .rail-link.active {
    background: var(--accent-soft);
    border-color: var(--accent);
    color: var(--accent);
    font-weight: 650;
  }
  .rail-tag { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .rail-sub { display: block; font-size: 0.72rem; color: var(--text-dim); font-weight: 500; }
  .rail-count {
    font-size: 0.74rem;
    font-variant-numeric: tabular-nums;
    padding: 0.08rem 0.4rem;
    border-radius: 999px;
    background: var(--surface-2);
    color: var(--text-dim);
    flex-shrink: 0;
  }

  .timeline {
    display: flex;
    flex-direction: column;
    gap: 1.75rem;
    min-width: 0;
  }
  .release-section {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
    scroll-margin-top: 1rem;
  }
  .release-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
    padding-bottom: 0.45rem;
    border-bottom: 2px solid var(--border);
  }
  .release-head h2 {
    margin: 0;
    font-size: 1.2rem;
    font-weight: 700;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
  }
  .release-head a.rel-link {
    color: var(--accent);
    font-size: 0.82rem;
    font-weight: 600;
    text-decoration: none;
  }
  .release-head a.rel-link:hover { text-decoration: underline; }

  .entry-card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 12px;
    padding: 1rem 1.1rem;
    box-shadow: var(--shadow);
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
    scroll-margin-top: 1.2rem;
  }
  .entry-card.highlighted {
    border-color: var(--accent);
    box-shadow: 0 0 0 3px var(--accent-soft), var(--shadow);
  }
  .entry-top {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.35rem;
  }
  .entry-date { margin-left: auto; font-size: 0.8rem; color: var(--text-dim); font-variant-numeric: tabular-nums; }
  .entry-headline { margin: 0; font-size: 1.08rem; font-weight: 680; line-height: 1.32; overflow-wrap: anywhere; }
  .entry-summary { margin: 0; font-size: 0.92rem; color: var(--text-dim); overflow-wrap: anywhere; }

  .compare-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.85rem;
  }
  .compare-grid.single { grid-template-columns: minmax(0, 1fr); }
  .compare-pane {
    background: var(--col-bg);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 0.65rem;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    min-width: 0;
  }
  .pane-eyebrow {
    font-size: 0.74rem;
    font-weight: 750;
    text-transform: uppercase;
    letter-spacing: 0.05em;
    display: flex;
    align-items: center;
    gap: 0.35rem;
  }
  .pane-eyebrow.before { color: var(--err); }
  .pane-eyebrow.after { color: var(--live); }
  .media-strip {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(10.5rem, 1fr));
    gap: 0.55rem;
  }
  .media-tile {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 8px;
    overflow: hidden;
    display: flex;
    flex-direction: column;
  }
  .media-tile.sheet { grid-column: 1 / -1; }
  .media-btn {
    padding: 0;
    border: none;
    background: transparent;
    cursor: zoom-in;
    display: block;
    width: 100%;
    text-align: left;
  }
  .media-tile img {
    display: block;
    width: 100%;
    height: auto;
    max-height: 22rem;
    object-fit: contain;
    background: var(--surface-2);
  }
  .media-tile video {
    display: block;
    width: 100%;
    max-height: 24rem;
    background: #0d0f12;
  }
  .media-cap {
    padding: 0.35rem 0.5rem;
    font-size: 0.78rem;
    color: var(--text-dim);
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.4rem;
    border-top: 1px solid var(--border);
  }

  .compact-list {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 12px;
    overflow: hidden;
    box-shadow: var(--shadow);
  }
  .compact-row {
    padding: 0.68rem 0.95rem;
    border-bottom: 1px solid var(--border);
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.4rem 0.6rem;
    scroll-margin-top: 1.2rem;
  }
  .compact-row:last-child { border-bottom: none; }
  .compact-row.highlighted { background: var(--accent-soft); }
  .compact-headline { font-weight: 620; font-size: 0.95rem; }
  .compact-summary { font-size: 0.85rem; color: var(--text-dim); flex: 1 1 16rem; }
  .compact-links { display: inline-flex; flex-wrap: wrap; gap: 0.3rem; margin-left: auto; align-items: center; }

  .entry-foot {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.38rem;
    padding-top: 0.45rem;
    border-top: 1px solid var(--border);
    font-size: 0.8rem;
  }
  .chip-link {
    font-family: var(--mono);
    font-size: 0.75rem;
    font-weight: 600;
    padding: 0.14rem 0.48rem;
    border-radius: 6px;
    border: 1px solid var(--border-strong);
    background: var(--surface-2);
    color: var(--text);
    text-decoration: none;
    cursor: pointer;
  }
  .chip-link.green { border-color: var(--live); background: var(--live-soft); color: var(--live); }
  .chip-link.accent { border-color: var(--accent); background: var(--accent-soft); color: var(--accent); }
  .chip-link:hover { filter: brightness(0.92); text-decoration: underline; }

  .load-more-wrap { display: flex; justify-content: center; padding: 0.5rem 0 1rem; }
  .empty-box {
    background: var(--surface);
    border: 1px dashed var(--border-strong);
    border-radius: 12px;
    padding: 2rem 1.2rem;
    text-align: center;
    color: var(--text-dim);
  }

  .lightbox {
    position: fixed;
    inset: 0;
    background: rgba(10, 12, 16, 0.88);
    display: none;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 0.75rem;
    padding: 1rem;
    z-index: 80;
  }
  .lightbox.open { display: flex; }
  .lightbox-bar {
    width: min(72rem, 100%);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    color: #f3f5f8;
    font-size: 0.9rem;
  }
  .lightbox-stage {
    max-width: 94vw;
    max-height: 78vh;
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .lightbox-stage img {
    max-width: 94vw;
    max-height: 78vh;
    border-radius: 8px;
    box-shadow: var(--shadow-lg);
  }
  .lightbox-controls { display: flex; gap: 0.5rem; align-items: center; }

  @media (max-width: 860px) {
    .layout { grid-template-columns: 1fr; }
    .rail { display: none; }
    .mobile-jump { display: flex; }
    .compare-grid { grid-template-columns: 1fr; }
  }
</style>
</head>
<body data-signin-url="__SIGNIN_URL__">
<div class="shell">
  <header>
    <div>
      <div class="eyebrow">
        <span>FeedbackKit · Visual Changelog</span>
        <span class="pill live" id="summaryBadge">Loading…</span>
        <a class="pill accent" id="leadTimeChip" href="/metrics" style="text-decoration:none;display:none" title="View DORA Lead Time &amp; Release Pipeline Health"></a>
      </div>
      <h1>Release Changelog</h1>
      <p class="subtitle">Before &amp; After visual verification, release grouping, and deep links back to every feedback thread.</p>
    </div>
    <nav class="nav" aria-label="Dashboard navigation">
      <a class="btn" href="/board">Kanban Board</a>
      <a class="btn" href="/metrics">Metrics</a>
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

  <section class="auth-box" id="authBox" aria-label="Unlock changelog">
    <strong>Sign in required for changelog data</strong>
    <p class="subtitle"><a id="signinLink" href="#" style="display:none">Sign in to view the changelog</a> <span id="signinText">Open this page through your sign-in link, or enter a runner or admin token once (kept only in this browser).</span></p>
    <div class="auth-row">
      <input type="password" id="tokenInput" placeholder="Runner or Admin token…"/>
      <button class="btn" id="unlockBtn" type="button">Unlock</button>
    </div>
  </section>

  <section class="filters-card" aria-label="Changelog filters">
    <div class="filter-row" id="appFilters"></div>
    <div class="filter-row" id="trackCategoryFilters"></div>
    <div class="filter-row" id="areaFilters" style="display:none"></div>
    <div class="search-row">
      <input class="search-input" id="searchInput" type="search" placeholder="Search headlines, summaries, areas, commits, tags…"/>
      <div class="filter-row">
        <button class="btn" id="mediaOnlyBtn" aria-pressed="false" type="button">With Media Only</button>
        <button class="btn" id="includeOpsBtn" aria-pressed="false" type="button">Show Release Ops</button>
        <span class="meta-line" id="countStatus">Loading…</span>
      </div>
    </div>
  </section>

  <div class="mobile-jump" id="mobileJumpWrap">
    <label for="mobileReleaseSelect" class="filter-label">Jump</label>
    <select id="mobileReleaseSelect" aria-label="Jump to release"></select>
  </div>

  <div class="layout">
    <aside class="rail" aria-label="Releases">
      <h2 class="rail-title">Releases</h2>
      <ul class="rail-list" id="releaseRail"></ul>
    </aside>
    <main class="timeline" id="timelineRoot" aria-label="Changelog timeline"></main>
  </div>
  <div class="load-more-wrap" id="loadMoreWrap" style="display:none">
    <button class="btn" id="loadMoreBtn" type="button">Load more entries</button>
  </div>
</div>

<div class="lightbox" id="lightbox" role="dialog" aria-modal="true" aria-label="Media preview">
  <div class="lightbox-bar">
    <span id="lightboxCaption"></span>
    <div class="lightbox-controls">
      <span id="lightboxCounter"></span>
      <button class="btn" id="lbPrev" type="button">← Prev</button>
      <button class="btn" id="lbNext" type="button">Next →</button>
      <button class="btn" id="lbClose" type="button">Close (Esc)</button>
    </div>
  </div>
  <div class="lightbox-stage"><img id="lightboxImg" alt=""/></div>
</div>

<script>
const TOKEN_KEY = "fk_about_inspect_token";
const SIZE_KEY = "fk_text_size";
const params = new URLSearchParams(window.location.search);

let STATE = {
  app: params.get("app") || "all",
  track: params.get("track") || "",
  category: params.get("category") || "",
  area: params.get("area") || "",
  media: params.get("media") === "1",
  includeOps: params.get("include_ops") === "1",
  q: params.get("q") || "",
};
let PAYLOAD = null;
let ENTRIES = [];
let NEXT_CURSOR = null;
let LIGHTBOX_ITEMS = [];
let LIGHTBOX_INDEX = 0;
let ACTIVE_OBSERVER = null;
let SEARCH_TIMER = null;
// The entry a link points at (#<chat>), sent back by the server even when it is not on the first page.
let FOCUS_ENTRY = null;
// Media tiles a card shows before "+N more"; the rest load only when asked for.
const MEDIA_INLINE = 3;
const SIGNIN_URL = (document.body && document.body.dataset && document.body.dataset.signinUrl) || "";

function getToken() { try { return localStorage.getItem(TOKEN_KEY) || ""; } catch { return ""; } }
function authHeaders() { const t = getToken(); return t ? { Authorization: "Bearer " + t } : {}; }
function esc(s) {
  return String(s ?? "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
}
function formatAppName(slug) {
  return String(slug || "").split("-").map((p) => (p === "prhub" ? "PR Hub" : p.charAt(0).toUpperCase() + p.slice(1))).join(" ");
}
function fmtDate(ms) {
  if (!ms) return "";
  return new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}
function fmtDuration(ms) {
  if (ms === null || ms === undefined) return "";
  const totalSec = Math.max(0, Math.round(ms / 1000));
  const m = Math.floor(totalSec / 60);
  const s = totalSec % 60;
  return m + ":" + String(s).padStart(2, "0");
}
function fmtLeadDur(ms) {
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
function categoryStyle(cat) {
  switch (cat) {
    case "feature": return ["accent", "Feature"];
    case "design": return ["purple", "Design"];
    case "perf": return ["warn", "Perf"];
    case "ops": return ["muted", "Release Ops"];
    default: return ["live", "Fix"];
  }
}
function syncQueryUrl() {
  const url = new URL(window.location.href);
  const setOrDel = (k, v) => { if (v) url.searchParams.set(k, v); else url.searchParams.delete(k); };
  setOrDel("app", STATE.app === "all" ? "" : STATE.app);
  setOrDel("track", STATE.track);
  setOrDel("category", STATE.category);
  setOrDel("area", STATE.area);
  setOrDel("media", STATE.media ? "1" : "");
  setOrDel("include_ops", STATE.includeOps ? "1" : "");
  setOrDel("q", STATE.q);
  window.history.replaceState(null, "", url.toString());
}
function focusId() {
  let raw = "";
  try { raw = decodeURIComponent(window.location.hash.replace(/^#/, "")); } catch { return ""; }
  return /^[\\w-]{1,80}$/.test(raw) && !raw.startsWith("rel-") ? raw : "";
}
function signInHref() {
  if (!SIGNIN_URL) return "";
  try {
    const target = new URL(SIGNIN_URL);
    if ((target.protocol !== "https:" && target.protocol !== "http:") || target.origin === window.location.origin) return "";
    return target.origin + "/changelog" + window.location.search + window.location.hash;
  } catch { return ""; }
}
function showSignIn() {
  const badge = document.getElementById("summaryBadge");
  badge.textContent = "Sign in required";
  badge.className = "pill warn";
  document.getElementById("countStatus").textContent = "Not signed in";
  document.getElementById("loadMoreWrap").style.display = "none";
  document.getElementById("timelineRoot").innerHTML = "";
  const link = document.getElementById("signinLink");
  const href = signInHref();
  if (href) {
    link.href = href;
    link.style.display = "";
    document.getElementById("signinText").textContent = "Or enter a runner or admin token once (kept only in this browser).";
  } else {
    link.style.display = "none";
  }
  document.getElementById("authBox").classList.add("open");
}
function showLoadError(message) {
  const badge = document.getElementById("summaryBadge");
  badge.textContent = "Couldn't load";
  badge.className = "pill err";
  document.getElementById("countStatus").textContent = "Error: " + message;
}
function buildApiUrl(cursor) {
  const qs = new URLSearchParams();
  if (STATE.app && STATE.app !== "all") qs.set("app", STATE.app);
  if (STATE.track) qs.set("track", STATE.track);
  if (STATE.category) qs.set("category", STATE.category);
  if (STATE.area) qs.set("area", STATE.area);
  if (STATE.media) qs.set("media", "1");
  if (STATE.includeOps) qs.set("include_ops", "1");
  if (STATE.q) qs.set("q", STATE.q);
  if (cursor) qs.set("cursor", cursor);
  else if (focusId()) qs.set("focus", focusId());
  qs.set("limit", "40");
  return "/changelog.json?" + qs.toString();
}
function renderFilters() {
  if (!PAYLOAD) return;
  const totalAll = (PAYLOAD.apps || []).reduce((acc, a) => acc + (a.count || 0), 0);
  let appHtml = '<span class="filter-label">App</span>' +
    '<button class="btn" data-app="all" aria-pressed="' + (STATE.app === "all") + '" type="button">All Apps (' + totalAll + ')</button>';
  for (const a of PAYLOAD.apps || []) {
    appHtml += '<button class="btn" data-app="' + esc(a.app) + '" aria-pressed="' + (STATE.app === a.app) + '" type="button">' +
      esc(formatAppName(a.app)) + ' (' + a.count + ')</button>';
  }
  const appEl = document.getElementById("appFilters");
  appEl.innerHTML = appHtml;
  appEl.querySelectorAll("button[data-app]").forEach((btn) => {
    btn.addEventListener("click", () => { STATE.app = btn.dataset.app; syncQueryUrl(); load(false); });
  });

  let tcHtml = '<span class="filter-label">Track</span>' +
    '<button class="btn" data-track="" aria-pressed="' + (!STATE.track) + '" type="button">All</button>';
  for (const t of PAYLOAD.tracks || []) {
    const label = t.track === "ios" ? "iOS" : t.track === "mac" ? "macOS" : t.track.charAt(0).toUpperCase() + t.track.slice(1);
    tcHtml += '<button class="btn" data-track="' + esc(t.track) + '" aria-pressed="' + (STATE.track === t.track) + '" type="button">' +
      esc(label) + ' (' + t.count + ')</button>';
  }
  tcHtml += '<span class="filter-label" style="margin-left:0.55rem">Category</span>' +
    '<button class="btn" data-cat="" aria-pressed="' + (!STATE.category) + '" type="button">All</button>';
  for (const c of PAYLOAD.categories || []) {
    const [, label] = categoryStyle(c.category);
    tcHtml += '<button class="btn" data-cat="' + esc(c.category) + '" aria-pressed="' + (STATE.category === c.category) + '" type="button">' +
      esc(label) + ' (' + c.count + ')</button>';
  }
  const tcEl = document.getElementById("trackCategoryFilters");
  tcEl.innerHTML = tcHtml;
  tcEl.querySelectorAll("button[data-track]").forEach((btn) => {
    btn.addEventListener("click", () => { STATE.track = btn.dataset.track; syncQueryUrl(); load(false); });
  });
  tcEl.querySelectorAll("button[data-cat]").forEach((btn) => {
    btn.addEventListener("click", () => { STATE.category = btn.dataset.cat; syncQueryUrl(); load(false); });
  });

  const areaEl = document.getElementById("areaFilters");
  const areas = PAYLOAD.areas || [];
  if (areas.length > 0) {
    areaEl.style.display = "flex";
    let areaHtml = '<span class="filter-label">Area</span>' +
      '<button class="btn" data-area="" aria-pressed="' + (!STATE.area) + '" type="button">All Areas</button>';
    for (const item of areas) {
      const pressed = STATE.area.toLowerCase() === item.area.toLowerCase();
      areaHtml += '<button class="btn" data-area="' + esc(item.area) + '" aria-pressed="' + pressed + '" type="button">' +
        esc(item.area) + ' (' + item.count + ')</button>';
    }
    areaEl.innerHTML = areaHtml;
    areaEl.querySelectorAll("button[data-area]").forEach((btn) => {
      btn.addEventListener("click", () => { STATE.area = btn.dataset.area; syncQueryUrl(); load(false); });
    });
  } else {
    areaEl.style.display = "none";
  }

  document.getElementById("mediaOnlyBtn").setAttribute("aria-pressed", String(STATE.media));
  document.getElementById("includeOpsBtn").setAttribute("aria-pressed", String(STATE.includeOps));
  document.getElementById("searchInput").value = STATE.q;
}
function renderRail() {
  const releases = (PAYLOAD && PAYLOAD.releases) || [];
  const rail = document.getElementById("releaseRail");
  const jump = document.getElementById("mobileReleaseSelect");
  if (!releases.length) {
    rail.innerHTML = '<li class="meta-line">No releases</li>';
    jump.innerHTML = '<option value="">No releases</option>';
    return;
  }
  rail.innerHTML = releases.map((r, idx) => {
    const sub = r.tag ? (formatAppName(r.app) + (r.published_at ? " · " + fmtDate(r.published_at) : "")) : "On main";
    return '<li><a class="rail-link' + (idx === 0 ? ' active' : '') + '" href="#' + esc(r.key) + '" data-rel="' + esc(r.key) + '">' +
      '<span class="rail-tag">' + esc(r.tag || "Unreleased") + '<span class="rail-sub">' + esc(sub) + '</span></span>' +
      '<span class="rail-count">' + r.count + '</span></a></li>';
  }).join("");
  jump.innerHTML = releases.map((r) =>
    '<option value="' + esc(r.key) + '">' + esc((r.tag ? (formatAppName(r.app) + " · " + r.tag) : "Unreleased / On main") + " (" + r.count + ")") + '</option>'
  ).join("");
}
function renderMediaItem(m, groupIdx, itemIdx) {
  const isSheet = m.kind === "contact_sheet";
  const tileCls = "media-tile" + (isSheet ? " sheet" : "");
  const badge = m.kind === "video"
    ? (fmtDuration(m.duration_ms) || "Video")
    : (isSheet ? "Contact sheet" : (m.width && m.height ? (m.width + "×" + m.height) : ""));
  const cap = m.caption || (isSheet ? "10fps contact sheet" : (m.kind === "video" ? "Screen recording" : ""));
  if (m.kind === "video") {
    return '<div class="' + tileCls + '">' +
      '<video controls playsinline preload="none" src="' + esc(m.url) + '"></video>' +
      '<div class="media-cap"><span>' + esc(cap || "Video") + '</span>' +
      (badge ? '<span class="pill muted">' + esc(badge) + '</span>' : '') + '</div></div>';
  }
  return '<div class="' + tileCls + '">' +
    '<button class="media-btn" type="button" data-lb-group="' + groupIdx + '" data-lb-idx="' + itemIdx + '">' +
    '<img loading="lazy" decoding="async"' + (m.width && m.height ? ' width="' + Number(m.width) + '" height="' + Number(m.height) + '"' : '') +
    ' src="' + esc(m.url) + '" alt="' + esc(cap || "Screenshot") + '"/>' +
    '</button>' +
    ((cap || badge) ? '<div class="media-cap"><span>' + esc(cap) + '</span>' + (badge ? '<span class="pill muted">' + esc(badge) + '</span>' : '') + '</div>' : '') +
    '</div>';
}
// The first MEDIA_INLINE tiles, then the rest in a <template> (inert: nothing in it loads) behind a "+N more" button.
function renderMediaStrip(tiles) {
  if (tiles.length <= MEDIA_INLINE) return tiles.join("");
  const rest = tiles.slice(MEDIA_INLINE);
  return tiles.slice(0, MEDIA_INLINE).join("") +
    '<button class="btn more-media" type="button" data-more-media>+' + rest.length + ' more</button>' +
    '<template>' + rest.join("") + '</template>';
}
function renderFooterLinks(entry) {
  const chips = [];
  chips.push('<a class="chip-link accent" href="/board?app=' + encodeURIComponent(entry.app) + '&chat=' + encodeURIComponent(entry.parent_chat_id || entry.chat_id) + '">View on Board ↗</a>');
  if (entry.release_tag && entry.release_url) {
    chips.push('<a class="chip-link green" href="' + esc(entry.release_url) + '" target="_blank" rel="noopener noreferrer">' + esc(entry.release_tag) + ' ↗</a>');
  }
  for (const c of (entry.commits || []).slice(0, 3)) {
    chips.push('<a class="chip-link" href="' + esc(c.url) + '" target="_blank" rel="noopener noreferrer">' + esc(c.sha.slice(0, 7)) + ' ↗</a>');
  }
  for (const p of (entry.prs || []).slice(0, 2)) {
    chips.push('<a class="chip-link" href="' + esc(p.url) + '" target="_blank" rel="noopener noreferrer">PR #' + esc(p.number) + ' ↗</a>');
  }
  chips.push('<button class="chip-link" type="button" data-copy-anchor="' + esc(entry.chat_id) + '">#' + esc(entry.parent_chat_id ? entry.chat_id : entry.chat_id.slice(0, 10)) + '</button>');
  return chips.join("");
}
function renderVisualCard(e) {
  const [catCls, catLabel] = categoryStyle(e.category);
  const lbGroupIdx = window.__LB_GROUPS.length;
  const lbImgs = [];
  const beforeItems = (e.before_media || []).map((m) => {
    const idx = m.kind !== "video" ? lbImgs.push({ url: m.url, caption: "Before · " + (m.caption || e.headline) }) - 1 : -1;
    return renderMediaItem(m, lbGroupIdx, idx);
  });
  const afterItems = (e.after_media || []).map((m) => {
    const idx = m.kind !== "video" ? lbImgs.push({ url: m.url, caption: "After · " + (m.caption || e.headline) }) - 1 : -1;
    return renderMediaItem(m, lbGroupIdx, idx);
  });
  window.__LB_GROUPS.push(lbImgs);

  const hasBefore = (e.before_media || []).length > 0;
  const hasAfter = (e.after_media || []).length > 0;
  const builderLbl = fmtBuilder(e.builder_agent, e.builder_model);
  let html = '<article class="entry-card" id="' + esc(e.chat_id) + '">';
  html += '<div class="entry-top">' +
    '<span class="pill muted">' + esc(formatAppName(e.app)) + '</span>' +
    '<span class="pill ' + catCls + '">' + esc(catLabel) + '</span>' +
    (e.area ? '<span class="pill purple">' + esc(e.area) + '</span>' : '') +
    (e.grade === "verified" ? '<span class="pill live">Verified</span>' : e.grade === "partial" ? '<span class="pill warn">Partial</span>' : '') +
    (e.platform ? '<span class="pill muted">' + esc(e.platform) + '</span>' : '') +
    (builderLbl ? '<span class="pill muted" title="Built by ' + esc(builderLbl) + '">Built by ' + esc(builderLbl) + '</span>' : '') +
    '<span class="entry-date">' + esc(fmtDate(e.shipped_at)) + '</span></div>';
  html += '<h3 class="entry-headline">' + esc(e.headline) + '</h3>';
  if (e.summary) html += '<p class="entry-summary">' + esc(e.summary) + '</p>';
  html += '<div class="compare-grid' + (hasBefore && hasAfter ? '' : ' single') + '">';
  if (hasBefore) {
    html += '<div class="compare-pane"><div class="pane-eyebrow before">● Reported / Before</div><div class="media-strip">' + renderMediaStrip(beforeItems) + '</div></div>';
  }
  if (hasAfter) {
    html += '<div class="compare-pane"><div class="pane-eyebrow after">● Verified / After</div><div class="media-strip">' + renderMediaStrip(afterItems) + '</div></div>';
  }
  html += '</div>';
  html += '<div class="entry-foot">' + renderFooterLinks(e) + '</div>';
  html += '</article>';
  return html;
}
function renderCompactRow(e) {
  const [catCls, catLabel] = categoryStyle(e.category);
  const builderLbl = fmtBuilder(e.builder_agent, e.builder_model);
  return '<div class="compact-row" id="' + esc(e.chat_id) + '">' +
    '<span class="pill muted">' + esc(formatAppName(e.app)) + '</span>' +
    '<span class="pill ' + catCls + '">' + esc(catLabel) + '</span>' +
    (e.area ? '<span class="pill purple">' + esc(e.area) + '</span>' : '') +
    '<span class="compact-headline">' + esc(e.headline) + '</span>' +
    (e.summary ? '<span class="compact-summary">' + esc(e.summary) + '</span>' : '') +
    (builderLbl ? '<span class="pill muted" title="Built by ' + esc(builderLbl) + '">' + esc(builderLbl) + '</span>' : '') +
    '<span class="compact-links">' + renderFooterLinks(e) + '</span>' +
    '</div>';
}
// The linked entry on top when it is not among the loaded entries, so a #<chat> link shows it on first load.
function renderFocusSection() {
  if (!FOCUS_ENTRY || ENTRIES.some((e) => e.chat_id === FOCUS_ENTRY.chat_id)) return "";
  const e = FOCUS_ENTRY;
  return '<section class="release-section focus-section" id="linked-entry">' +
    '<div class="release-head"><h2><span class="pill accent">Linked entry</span>' +
    '<span>' + esc(e.release_tag ? (formatAppName(e.app) + " · " + e.release_tag) : "Unreleased / On main") + '</span></h2></div>' +
    (e.has_media ? renderVisualCard(e) : '<div class="compact-list">' + renderCompactRow(e) + '</div>') +
    '</section>';
}
function renderTimeline() {
  const root = document.getElementById("timelineRoot");
  const total = PAYLOAD ? PAYLOAD.total_count : 0;
  document.getElementById("summaryBadge").textContent = total + " shipped";
  const ltChip = document.getElementById("leadTimeChip");
  const lts = PAYLOAD && PAYLOAD.lead_time_summary;
  if (ltChip && lts && (lts.p50_ms !== null || lts.waiting_count > 0)) {
    const bandCls = lts.health_band === "elite" ? "live" : lts.health_band === "healthy" ? "accent" : lts.health_band === "moderate" ? "warn" : lts.health_band === "slow" ? "err" : "muted";
    const parts = [];
    if (lts.p50_ms !== null) parts.push("Lead Time p50: " + fmtLeadDur(lts.p50_ms));
    if (lts.waiting_count > 0) parts.push(lts.waiting_count + " waiting");
    ltChip.className = "pill " + bandCls;
    ltChip.textContent = parts.join(" · ") + " →";
    ltChip.href = STATE.app && STATE.app !== "all" ? ("/metrics?app=" + encodeURIComponent(STATE.app)) : "/metrics";
    ltChip.style.display = "inline-flex";
  } else if (ltChip) {
    ltChip.style.display = "none";
  }
  document.getElementById("countStatus").textContent = "Showing " + ENTRIES.length + " of " + total;
  document.getElementById("loadMoreWrap").style.display = NEXT_CURSOR ? "flex" : "none";

  window.__LB_GROUPS = [];
  const focusHtml = renderFocusSection();
  if (!ENTRIES.length && !focusHtml) {
    root.innerHTML = '<div class="empty-box">No changelog entries match these filters.</div>';
    return;
  }

  const groups = [];
  const byKey = new Map();
  for (const e of ENTRIES) {
    const key = e.release_tag ? ("rel-" + e.app + "-" + e.release_tag) : "rel-unreleased";
    let g = byKey.get(key);
    if (!g) {
      g = {
        key,
        app: e.release_tag ? e.app : null,
        tag: e.release_tag,
        name: e.release_tag ? (e.release_name || e.release_tag) : "Unreleased / On main",
        url: e.release_url,
        published_at: e.release_published_at,
        track: e.track,
        visual: [],
        compact: [],
      };
      byKey.set(key, g);
      groups.push(g);
    }
    if (e.has_media) g.visual.push(e);
    else g.compact.push(e);
  }

  let html = focusHtml;
  for (const g of groups) {
    html += '<section class="release-section" id="' + esc(g.key) + '">';
    html += '<div class="release-head"><h2>' +
      (g.app ? '<span class="pill muted">' + esc(formatAppName(g.app)) + '</span>' : '<span class="pill accent">On main</span>') +
      '<span>' + esc(g.name) + '</span>' +
      (g.track ? '<span class="pill muted">' + esc(g.track.toUpperCase()) + '</span>' : '') +
      '</h2><div class="entry-top">' +
      (g.published_at ? '<span class="meta-line">' + esc(fmtDate(g.published_at)) + '</span>' : '') +
      (g.url ? '<a class="rel-link" href="' + esc(g.url) + '" target="_blank" rel="noopener noreferrer">GitHub Release ↗</a>' : '') +
      '</div></div>';

    for (const e of g.visual) html += renderVisualCard(e);
    if (g.compact.length > 0) {
      html += '<div class="compact-list">' + g.compact.map(renderCompactRow).join("") + '</div>';
    }
    html += '</section>';
  }
  root.innerHTML = html;

  root.querySelectorAll("button[data-more-media]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const tpl = btn.nextElementSibling;
      if (tpl && tpl.content) {
        tpl.content.querySelectorAll("button[data-lb-group]").forEach((b) => {
          b.addEventListener("click", () => openLightbox(Number(b.dataset.lbGroup), Number(b.dataset.lbIdx)));
        });
        btn.parentNode.insertBefore(tpl.content, tpl);
        tpl.remove();
      }
      btn.remove();
    });
  });
  root.querySelectorAll("button[data-lb-group]").forEach((btn) => {
    btn.addEventListener("click", () => openLightbox(Number(btn.dataset.lbGroup), Number(btn.dataset.lbIdx)));
  });
  root.querySelectorAll("button[data-copy-anchor]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const id = btn.dataset.copyAnchor;
      const url = new URL(window.location.href);
      url.hash = id;
      window.history.replaceState(null, "", url.toString());
      if (navigator.clipboard) navigator.clipboard.writeText(url.toString()).catch(() => {});
      btn.textContent = "Copied!";
      setTimeout(() => { btn.textContent = "#" + id.slice(0, 10); }, 1200);
    });
  });

  setupScrollSpy();
  highlightHashTarget();
}
function setupScrollSpy() {
  if (ACTIVE_OBSERVER) ACTIVE_OBSERVER.disconnect();
  if (typeof IntersectionObserver === "undefined") return;
  ACTIVE_OBSERVER = new IntersectionObserver((obsEntries) => {
    for (const oe of obsEntries) {
      if (oe.isIntersecting) {
        const id = oe.target.id;
        document.querySelectorAll(".rail-link").forEach((a) => a.classList.toggle("active", a.dataset.rel === id));
        const sel = document.getElementById("mobileReleaseSelect");
        if (sel && [...sel.options].some((o) => o.value === id)) sel.value = id;
      }
    }
  }, { rootMargin: "-15% 0px -70% 0px" });
  document.querySelectorAll(".release-section").forEach((sec) => ACTIVE_OBSERVER.observe(sec));
}
function highlightHashTarget() {
  const hash = window.location.hash.replace(/^#/, "");
  if (!hash) return;
  const el = document.getElementById(hash);
  if (el) {
    el.classList.add("highlighted");
    el.scrollIntoView({ behavior: "smooth", block: "center" });
    setTimeout(() => el.classList.remove("highlighted"), 2600);
  }
}
function openLightbox(groupIdx, itemIdx) {
  const items = (window.__LB_GROUPS && window.__LB_GROUPS[groupIdx]) || [];
  if (!items.length) return;
  LIGHTBOX_ITEMS = items;
  LIGHTBOX_INDEX = Math.max(0, Math.min(itemIdx, items.length - 1));
  renderLightbox();
  document.getElementById("lightbox").classList.add("open");
}
function renderLightbox() {
  const item = LIGHTBOX_ITEMS[LIGHTBOX_INDEX];
  if (!item) return;
  document.getElementById("lightboxImg").src = item.url;
  document.getElementById("lightboxImg").alt = item.caption;
  document.getElementById("lightboxCaption").textContent = item.caption;
  document.getElementById("lightboxCounter").textContent = (LIGHTBOX_INDEX + 1) + " / " + LIGHTBOX_ITEMS.length;
}
function closeLightbox() { document.getElementById("lightbox").classList.remove("open"); }

async function load(append) {
  try {
    const res = await fetch(buildApiUrl(append ? NEXT_CURSOR : null), { headers: authHeaders(), cache: "no-store" });
    if (res.status === 401) {
      showSignIn();
      return;
    }
    if (!res.ok) throw new Error("HTTP " + res.status);
    document.getElementById("authBox").classList.remove("open");
    const data = await res.json();
    PAYLOAD = data;
    ENTRIES = append ? ENTRIES.concat(data.entries || []) : (data.entries || []);
    NEXT_CURSOR = data.next_cursor || null;
    if (!append) FOCUS_ENTRY = data.focus_entry || null;
    renderFilters();
    renderRail();
    renderTimeline();
  } catch (err) {
    showLoadError(err.message);
  }
}
window.addEventListener("hashchange", () => {
  const id = focusId();
  if (id && !document.getElementById(id)) load(false);
  else highlightHashTarget();
});

document.getElementById("mediaOnlyBtn").addEventListener("click", () => {
  STATE.media = !STATE.media;
  syncQueryUrl();
  load(false);
});
document.getElementById("includeOpsBtn").addEventListener("click", () => {
  STATE.includeOps = !STATE.includeOps;
  syncQueryUrl();
  load(false);
});
document.getElementById("searchInput").addEventListener("input", (e) => {
  clearTimeout(SEARCH_TIMER);
  const val = e.target.value.trim();
  SEARCH_TIMER = setTimeout(() => { STATE.q = val; syncQueryUrl(); load(false); }, 180);
});
document.getElementById("loadMoreBtn").addEventListener("click", () => load(true));
document.getElementById("mobileReleaseSelect").addEventListener("change", (e) => {
  const el = document.getElementById(e.target.value);
  if (el) el.scrollIntoView({ behavior: "smooth", block: "start" });
});
document.getElementById("unlockBtn").addEventListener("click", () => {
  const val = document.getElementById("tokenInput").value.trim();
  if (!val) return;
  try { localStorage.setItem(TOKEN_KEY, val); } catch {}
  document.getElementById("tokenInput").value = "";
  load(false);
});
document.getElementById("tokenInput").addEventListener("keydown", (e) => { if (e.key === "Enter") document.getElementById("unlockBtn").click(); });
document.getElementById("lbClose").addEventListener("click", closeLightbox);
document.getElementById("lbPrev").addEventListener("click", () => {
  if (!LIGHTBOX_ITEMS.length) return;
  LIGHTBOX_INDEX = (LIGHTBOX_INDEX - 1 + LIGHTBOX_ITEMS.length) % LIGHTBOX_ITEMS.length;
  renderLightbox();
});
document.getElementById("lbNext").addEventListener("click", () => {
  if (!LIGHTBOX_ITEMS.length) return;
  LIGHTBOX_INDEX = (LIGHTBOX_INDEX + 1) % LIGHTBOX_ITEMS.length;
  renderLightbox();
});
document.getElementById("lightbox").addEventListener("click", (e) => { if (e.target.id === "lightbox") closeLightbox(); });
document.addEventListener("keydown", (e) => {
  if (!document.getElementById("lightbox").classList.contains("open")) return;
  if (e.key === "Escape") closeLightbox();
  else if (e.key === "ArrowLeft") document.getElementById("lbPrev").click();
  else if (e.key === "ArrowRight") document.getElementById("lbNext").click();
});
document.getElementById("themeBtn").addEventListener("click", () => {
  const root = document.documentElement;
  const current = root.getAttribute("data-theme");
  const prefersDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
  root.setAttribute("data-theme", current ? (current === "dark" ? "light" : "dark") : (prefersDark ? "light" : "dark"));
});
function applySize(size) {
  const valid = size === "large" || size === "huge" ? size : "normal";
  if (valid === "normal") document.documentElement.removeAttribute("data-size");
  else document.documentElement.setAttribute("data-size", valid);
  document.querySelectorAll(".size-btn").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.size === valid)));
  try { localStorage.setItem(SIZE_KEY, valid); } catch {}
}
document.querySelectorAll(".size-btn").forEach((btn) => btn.addEventListener("click", () => applySize(btn.dataset.size)));
try { applySize(localStorage.getItem(SIZE_KEY) || "normal"); } catch {}

load(false);
</script>
</body>
</html>
`;

/** The sign-in origin the page links to on a 401, when it is an absolute http(s) URL; otherwise empty. */
function escapeAttr(value: string): string {
  return value.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

export function changelogSigninUrl(raw: string | undefined): string {
  try {
    const url = new URL((raw ?? "").trim());
    return url.protocol === "https:" || url.protocol === "http:" ? url.origin : "";
  } catch {
    return "";
  }
}

/**
 * Serves the public-safe self-contained `/changelog` HTML shell (zero embedded private chat data). `signinUrl`
 * (`SIGNIN_URL`, e.g. the same Worker behind an SSO proxy) is where the page sends a reader who gets a 401.
 */
export function changelogHtmlResponse(signinUrl?: string): Response {
  const html = CHANGELOG_HTML.replace("__SIGNIN_URL__", escapeAttr(changelogSigninUrl(signinUrl)));
  return new Response(html, {
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Cache-Control": "public, max-age=60",
      "X-Robots-Tag": "noindex, nofollow",
    },
  });
}
