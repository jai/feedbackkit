/**
 * D1-backed Feedback Kanban Board (`GET /board`, authenticated `GET /board.json` and `GET /board/chats/:id.json`).
 * Reads chats, messages, agent state, shipped commits/PRs/releases, and issue links directly from D1 with zero
 * GitHub synchronization glue.
 */

import { normalizeArea, signedChatMediaUrl } from "./changelog.ts";
import type { AppConfig, FeatureKitEnv } from "./featurekit.ts";
import { isFeedbackId, isVideo, threadAgentState, type AgentSide } from "./feedback.ts";
import { parseShipped, type CiState, type Shipped, type ShippedRelease } from "./shipped.ts";

const MAX_BOARD_CHATS = 250;
const MAX_PREVIEW_CHARS = 180;
const MAX_MESSAGE_CHARS = 4_000;
const APP_SLUG_RE = /^[a-z][a-z0-9-]{0,39}$/;

export type BoardColumn = "needs_you" | "working" | "on_main" | "released" | "done";

export type BoardSubstatus =
  | "asks"
  | "needs_you"
  | "pr_open"
  | "working"
  | "queued"
  | "on_main"
  | "checks_failed"
  | "released"
  | "ended"
  | "issue"
  | "failed"
  | "idle";

export interface BoardColumnMeta {
  id: BoardColumn;
  label: string;
  description: string;
}

export const BOARD_COLUMNS: readonly BoardColumnMeta[] = [
  { id: "needs_you", label: "Needs you", description: "Waiting on your answer or review" },
  { id: "working", label: "Working", description: "Builder active or queued" },
  { id: "on_main", label: "On main", description: "Shipped commit awaiting release" },
  { id: "released", label: "Released", description: "Included in a release tag" },
  { id: "done", label: "Done / Idle", description: "Ended, idle, or public issue" },
] as const;

export interface ShippedSummary {
  stage: "released" | "on_main" | "pr_open" | null;
  releases: ShippedRelease[];
  ci: CiState | null;
}

export interface BoardClassificationInput {
  kind: "agent" | "issue";
  agent: AgentSide | null;
  shipped: Shipped | null;
  lastSentAt: number | null;
  lastAgentAt: number | null;
  waiting: boolean;
  latestUserFailed: boolean;
  now?: number;
}

export interface BoardClassification {
  column: BoardColumn;
  substatus: BoardSubstatus;
  asks: boolean;
  activity: string | null;
  releases: ShippedRelease[];
  ci: CiState | null;
}

export interface BoardCard {
  id: string;
  app: string;
  repo: string | null;
  kind: "agent" | "issue";
  coordinator: boolean;
  area: string | null;
  has_changelog: boolean;
  changelog_media_count: number;
  changelog_has_video: boolean;
  title: string;
  sender: string;
  created_at: number;
  updated_at: number;
  column: BoardColumn;
  substatus: BoardSubstatus;
  asks: boolean;
  activity: string | null;
  ended: boolean;
  initial_message: string | null;
  latest_preview: string;
  shipped: Shipped | null;
  releases: ShippedRelease[];
  ci: CiState | null;
  issue: { number: number; url: string } | null;
  counts: {
    user: number;
    agent: number;
    pending: number;
    delivering: number;
    failed: number;
  };
}

export interface BoardAppSummary {
  app: string;
  repo: string | null;
  total: number;
  needs_you: number;
  working: number;
  on_main: number;
  released: number;
  done: number;
}

export interface BoardDetailMessage {
  id: string;
  role: "user" | "agent";
  text: string;
  at: number | null;
  status: string | null;
  images: number;
  media?: Array<{ idx: number; media_type: string; is_video: boolean; url: string }>;
}

interface BoardChatRow {
  id: string;
  app: string;
  login: string;
  kind: "agent" | "issue";
  title: string;
  created_at: number;
  sender_name: string | null;
  issue_number: number | null;
  issue_url: string | null;
  agent: string | null;
  is_coordinator: number;
  area: string | null;
}

interface BoardMessageRow {
  chat: string;
  id: string;
  at: number;
  text: string;
  images: number;
  first: number;
  status: string | null;
  detail: string | null;
}

interface BoardAgentMsgRow {
  chat: string;
  id: string;
  text: string;
  at: string | null;
  seq: number;
}

function clipText(raw: string, max: number): string {
  const trimmed = raw.trim();
  return trimmed.length <= max ? trimmed : `${trimmed.slice(0, max - 1)}…`;
}

function parseIsoMs(iso: string | null | undefined): number | null {
  if (!iso) {
    return null;
  }
  const ms = Date.parse(iso);
  return Number.isFinite(ms) ? ms : null;
}

/**
 * Summarizes a chat's shipped commits and pull requests into its Kanban stage (`released`, `on_main`, `pr_open`),
 * unique release tags, and combined CI state. Mirrors the SDK's `FeedbackShipped.stage` logic.
 */
export function shippedSummary(shipped: Shipped | null): ShippedSummary {
  if (!shipped || (shipped.commits.length === 0 && shipped.prs.length === 0)) {
    return { stage: null, releases: [], ci: null };
  }
  const seenTags = new Set<string>();
  const releases: ShippedRelease[] = [];
  for (const commit of shipped.commits) {
    if (commit.release && !seenTags.has(commit.release.tag)) {
      seenTags.add(commit.release.tag);
      releases.push(commit.release);
    }
  }

  let stage: ShippedSummary["stage"] = null;
  if (shipped.prs.some((pr) => pr.state === "open") && shipped.commits.length === 0) {
    stage = "pr_open";
  } else if (shipped.commits.length > 0) {
    stage = shipped.commits.some((commit) => commit.release === null) ? "on_main" : "released";
  } else if (shipped.prs.some((pr) => pr.state === "merged")) {
    stage = "on_main";
  } else if (shipped.prs.length > 0) {
    stage = shipped.prs.some((pr) => pr.state === "open") ? "pr_open" : null;
  }

  const allChecks = [...shipped.commits.map((c) => c.ci), ...shipped.prs.map((p) => p.ci)].filter(
    (c): c is CiState => c !== null,
  );
  const ci: CiState | null = allChecks.includes("failure")
    ? "failure"
    : allChecks.includes("pending")
      ? "pending"
      : allChecks.length > 0
        ? "success"
        : null;

  return { stage, releases, ci };
}

/**
 * Maps one D1 chat row's live agent state and shipped metadata into its Kanban column and substatus.
 */
export function classifyBoardCard(input: BoardClassificationInput): BoardClassification {
  if (input.kind === "issue") {
    return { column: "done", substatus: "issue", asks: false, activity: null, releases: [], ci: null };
  }
  const ended = input.agent?.ended === true;
  const computed = threadAgentState(
    input.agent,
    input.lastSentAt,
    input.lastAgentAt,
    input.waiting,
    input.now ?? Date.now(),
  );
  const summary = shippedSummary(input.shipped);

  if (!ended) {
    if (computed.state === "working") {
      return {
        column: "working",
        substatus: computed.queued ? "queued" : "working",
        asks: false,
        activity: computed.queued ? "Queued for runner" : (computed.activity ?? "Working"),
        releases: summary.releases,
        ci: summary.ci,
      };
    }
    if (computed.state === "needs_you" && computed.asks) {
      return {
        column: "needs_you",
        substatus: "asks",
        asks: true,
        activity: null,
        releases: summary.releases,
        ci: summary.ci,
      };
    }
  }

  if (summary.stage === "released") {
    return {
      column: "released",
      substatus: "released",
      asks: false,
      activity: null,
      releases: summary.releases,
      ci: summary.ci,
    };
  }
  if (summary.stage === "on_main") {
    return {
      column: "on_main",
      substatus: summary.ci === "failure" ? "checks_failed" : "on_main",
      asks: false,
      activity: null,
      releases: summary.releases,
      ci: summary.ci,
    };
  }
  if (summary.stage === "pr_open") {
    return {
      column: ended ? "done" : "needs_you",
      substatus: ended ? "ended" : "pr_open",
      asks: false,
      activity: null,
      releases: summary.releases,
      ci: summary.ci,
    };
  }

  if (ended) {
    return { column: "done", substatus: "ended", asks: false, activity: null, releases: [], ci: null };
  }
  if (computed.state === "needs_you") {
    return { column: "needs_you", substatus: "needs_you", asks: false, activity: null, releases: [], ci: null };
  }
  if (input.latestUserFailed && (input.lastAgentAt === null || (input.lastSentAt ?? 0) > input.lastAgentAt)) {
    return { column: "done", substatus: "failed", asks: false, activity: null, releases: [], ci: null };
  }
  return { column: "done", substatus: "idle", asks: false, activity: null, releases: [], ci: null };
}

function cardSortWeight(card: BoardCard): number {
  if (card.column === "needs_you") {
    return card.asks ? 0 : card.substatus === "needs_you" ? 1 : 2;
  }
  if (card.column === "working") {
    return card.substatus === "working" ? 0 : 1;
  }
  if (card.column === "on_main") {
    return card.substatus === "checks_failed" ? 0 : 1;
  }
  return 0;
}

function parseStoredAgent(raw: string | null): AgentSide | null {
  if (!raw) {
    return null;
  }
  try {
    return JSON.parse(raw) as AgentSide;
  } catch {
    return null;
  }
}

/** Returns all D1-backed Kanban cards, column totals, and per-app counts (`GET /board.json`). */
export async function boardJsonResponse(
  env: FeatureKitEnv,
  apps: Record<string, AppConfig>,
  now: number,
  appFilterRaw: string | null = null,
): Promise<Response> {
  const appFilter = appFilterRaw && APP_SLUG_RE.test(appFilterRaw) ? appFilterRaw : null;

  const chatsStatement = appFilter
    ? env.DB.prepare(
        "SELECT id, app, login, kind, title, created_at, sender_name, issue_number, issue_url, agent, is_coordinator, area" +
          " FROM active_chats WHERE app = ? ORDER BY created_at DESC LIMIT ?",
      ).bind(appFilter, MAX_BOARD_CHATS)
    : env.DB.prepare(
        "SELECT id, app, login, kind, title, created_at, sender_name, issue_number, issue_url, agent, is_coordinator, area" +
          " FROM active_chats ORDER BY created_at DESC LIMIT ?",
      ).bind(MAX_BOARD_CHATS);

  const [chatRows, msgRows, agentMsgRows, changelogRows, changelogMediaRows] = await Promise.all([
    chatsStatement.all<BoardChatRow>(),
    env.DB.prepare(
      "SELECT chat, id, at, text, images, first, status, detail FROM messages" +
        " WHERE status IS NULL OR status != 'removed' ORDER BY at ASC, id ASC",
    ).all<BoardMessageRow>(),
    env.DB.prepare("SELECT chat, id, text, at, seq FROM agent_messages ORDER BY seq ASC").all<BoardAgentMsgRow>(),
    env.DB.prepare("SELECT chat_id, area FROM changelog_entries").all<{ chat_id: string; area: string | null }>(),
    env.DB.prepare(
      "SELECT chat_id, COUNT(*) AS media_count, SUM(CASE WHEN kind = 'video' THEN 1 ELSE 0 END) AS video_count" +
        " FROM changelog_media GROUP BY chat_id",
    ).all<{ chat_id: string; media_count: number; video_count: number }>(),
  ]);

  const changelogByChat = new Map<string, { area: string | null }>();
  for (const row of changelogRows.results ?? []) {
    changelogByChat.set(row.chat_id, { area: row.area });
  }
  const clMediaByChat = new Map<string, { count: number; hasVideo: boolean }>();
  for (const row of changelogMediaRows.results ?? []) {
    clMediaByChat.set(row.chat_id, {
      count: Number(row.media_count) || 0,
      hasVideo: (Number(row.video_count) || 0) > 0,
    });
  }

  const msgsByChat = new Map<string, BoardMessageRow[]>();
  for (const row of msgRows.results ?? []) {
    const bucket = msgsByChat.get(row.chat);
    if (bucket) {
      bucket.push(row);
    } else {
      msgsByChat.set(row.chat, [row]);
    }
  }

  const agentMsgsByChat = new Map<string, BoardAgentMsgRow[]>();
  for (const row of agentMsgRows.results ?? []) {
    const bucket = agentMsgsByChat.get(row.chat);
    if (bucket) {
      bucket.push(row);
    } else {
      agentMsgsByChat.set(row.chat, [row]);
    }
  }

  const appSummaries = new Map<string, BoardAppSummary>();
  for (const [slug, cfg] of Object.entries(apps)) {
    if (cfg.echo && appFilter !== slug) {
      continue;
    }
    if (appFilter && slug !== appFilter) {
      continue;
    }
    appSummaries.set(slug, {
      app: slug,
      repo: cfg.repo,
      total: 0,
      needs_you: 0,
      working: 0,
      on_main: 0,
      released: 0,
      done: 0,
    });
  }

  const cards: BoardCard[] = [];
  for (const row of chatRows.results ?? []) {
    const appCfg = apps[row.app];
    if (appCfg?.echo && appFilter !== row.app) {
      continue;
    }
    const agent = parseStoredAgent(row.agent);
    const shipped = agent?.shipped ? (parseShipped(agent.shipped) ?? null) : null;
    const userMsgs = msgsByChat.get(row.id) ?? [];
    const storedAgentMsgs = agentMsgsByChat.get(row.id) ?? [];
    const agentMsgs =
      storedAgentMsgs.length > 0
        ? storedAgentMsgs.map((m) => ({ text: m.text, at: m.at }))
        : Array.isArray(agent?.messages)
          ? agent.messages.map((m) => ({ text: m.text, at: m.at }))
          : [];

    let pending = 0;
    let delivering = 0;
    let failed = 0;
    let lastSentAt: number | null = null;
    let lastNonFailedSentAt: number | null = null;
    let latestUserFailed = false;
    let latestText = "";
    let latestAt = 0;
    let initialMessage: string | null = null;

    for (const m of userMsgs) {
      if (initialMessage === null && m.text.trim()) {
        initialMessage = m.text.trim();
      }
      if (m.status === "pending") {
        pending += 1;
      } else if (m.status === "delivering") {
        delivering += 1;
      } else if (m.status === "failed") {
        failed += 1;
      }
      if (lastSentAt === null || m.at >= lastSentAt) {
        lastSentAt = m.at;
        latestUserFailed = m.status === "failed";
      }
      if (m.status !== "failed" && (lastNonFailedSentAt === null || m.at >= lastNonFailedSentAt)) {
        lastNonFailedSentAt = m.at;
      }
      if (m.at >= latestAt && m.text.trim()) {
        latestAt = m.at;
        latestText = m.text;
      }
    }

    let lastAgentAt: number | null = null;
    for (const am of agentMsgs) {
      const parsedAt = parseIsoMs(am.at);
      if (parsedAt !== null && (lastAgentAt === null || parsedAt > lastAgentAt)) {
        lastAgentAt = parsedAt;
      }
      const compareAt = parsedAt ?? (typeof agent?.updatedAt === "number" ? agent.updatedAt : 0);
      if (compareAt >= latestAt && am.text.trim()) {
        latestAt = compareAt;
        latestText = am.text;
      }
    }
    if (lastAgentAt === null && agentMsgs.length > 0 && typeof agent?.updatedAt === "number") {
      lastAgentAt = agent.updatedAt;
    }

    const classification = classifyBoardCard({
      kind: row.kind,
      agent,
      shipped,
      lastSentAt: lastNonFailedSentAt,
      lastAgentAt,
      waiting: pending > 0 || delivering > 0,
      latestUserFailed,
      now,
    });

    const updatedAt = Math.max(
      Number(row.created_at) || 0,
      lastSentAt ?? 0,
      lastAgentAt ?? 0,
      typeof agent?.updatedAt === "number" ? agent.updatedAt : 0,
    );

    const clEntry = changelogByChat.get(row.id);
    const clMedia = clMediaByChat.get(row.id);
    const userImgCount = userMsgs.reduce((acc, m) => acc + (m.images || 0), 0);
    const area = normalizeArea(row.area) ?? normalizeArea(clEntry?.area);

    const card: BoardCard = {
      id: row.id,
      app: row.app,
      repo: appCfg?.repo ?? null,
      kind: row.kind,
      coordinator: row.is_coordinator === 1,
      area,
      has_changelog:
        clEntry !== undefined || classification.column === "on_main" || classification.column === "released",
      changelog_media_count: (clMedia?.count ?? 0) + userImgCount,
      changelog_has_video: clMedia?.hasVideo === true,
      title: clipText(row.title || initialMessage || row.id, 140),
      sender: row.sender_name || row.login,
      created_at: Number(row.created_at) || 0,
      updated_at: updatedAt,
      column: classification.column,
      substatus: classification.substatus,
      asks: classification.asks,
      activity: classification.activity,
      ended: agent?.ended === true,
      initial_message: initialMessage ? clipText(initialMessage, MAX_PREVIEW_CHARS) : null,
      latest_preview: latestText ? clipText(latestText.replace(/\s+/g, " "), MAX_PREVIEW_CHARS) : "",
      shipped,
      releases: classification.releases,
      ci: classification.ci,
      issue:
        row.issue_number !== null && row.issue_url ? { number: Number(row.issue_number), url: row.issue_url } : null,
      counts: {
        user: userMsgs.length,
        agent: agentMsgs.length,
        pending,
        delivering,
        failed,
      },
    };
    cards.push(card);

    let summary = appSummaries.get(row.app);
    if (!summary) {
      summary = {
        app: row.app,
        repo: appCfg?.repo ?? null,
        total: 0,
        needs_you: 0,
        working: 0,
        on_main: 0,
        released: 0,
        done: 0,
      };
      appSummaries.set(row.app, summary);
    }
    summary.total += 1;
    summary[card.column] += 1;
  }

  cards.sort((a, b) => {
    if (a.column === b.column) {
      const weightDiff = cardSortWeight(a) - cardSortWeight(b);
      if (weightDiff !== 0) {
        return weightDiff;
      }
    }
    return b.updated_at - a.updated_at;
  });

  const columnCounts: Record<BoardColumn, number> = {
    needs_you: 0,
    working: 0,
    on_main: 0,
    released: 0,
    done: 0,
  };
  for (const card of cards) {
    columnCounts[card.column] += 1;
  }

  return Response.json(
    {
      now_ms: now,
      columns: BOARD_COLUMNS.map((col) => ({ ...col, count: columnCounts[col.id] })),
      apps: [...appSummaries.values()],
      cards,
    },
    { headers: { "Cache-Control": "no-store" } },
  );
}

/** Returns one chat's full message history and GitHub links straight from D1 (`GET /board/chats/:id.json`). */
export async function boardChatJsonResponse(
  env: FeatureKitEnv,
  apps: Record<string, AppConfig>,
  chatId: string,
  now: number,
): Promise<Response> {
  if (!isFeedbackId(chatId)) {
    return Response.json({ error: "Not found." }, { status: 404 });
  }
  const row = await env.DB.prepare(
    "SELECT id, app, login, kind, title, created_at, sender_name, issue_number, issue_url, agent, is_coordinator, area" +
      " FROM active_chats WHERE id = ?",
  )
    .bind(chatId)
    .first<BoardChatRow>();
  if (!row) {
    return Response.json({ error: "Not found." }, { status: 404 });
  }

  const [msgRows, agentMsgRows, imageRows, clEntry] = await Promise.all([
    env.DB.prepare(
      "SELECT chat, id, at, text, images, first, status, detail FROM messages" +
        " WHERE chat = ? AND (status IS NULL OR status != 'removed') ORDER BY at ASC, id ASC",
    )
      .bind(chatId)
      .all<BoardMessageRow>(),
    env.DB.prepare("SELECT chat, id, text, at, seq FROM agent_messages WHERE chat = ? ORDER BY seq ASC")
      .bind(chatId)
      .all<BoardAgentMsgRow>(),
    env.DB.prepare(
      "SELECT i.message, i.idx, i.media_type FROM images i JOIN messages m ON m.id = i.message" +
        " WHERE m.chat = ? AND (m.status IS NULL OR m.status != 'removed') ORDER BY m.at ASC, i.idx ASC",
    )
      .bind(chatId)
      .all<{ message: string; idx: number; media_type: string }>(),
    env.DB.prepare("SELECT chat_id, area FROM changelog_entries WHERE chat_id = ?")
      .bind(chatId)
      .first<{ chat_id: string; area: string | null }>(),
  ]);

  const mediaByMessage = new Map<string, Array<{ idx: number; media_type: string; is_video: boolean; url: string }>>();
  for (const img of imageRows.results ?? []) {
    const signed = await signedChatMediaUrl(chatId, img.message, img.idx, env, now);
    const list = mediaByMessage.get(img.message);
    const entry = { idx: img.idx, media_type: img.media_type, is_video: isVideo(img.media_type), url: signed };
    if (list) {
      list.push(entry);
    } else {
      mediaByMessage.set(img.message, [entry]);
    }
  }

  const agent = parseStoredAgent(row.agent);
  const shipped = agent?.shipped ? (parseShipped(agent.shipped) ?? null) : null;
  const userMsgs = msgRows.results ?? [];
  const storedAgentMsgs = agentMsgRows.results ?? [];

  let pending = 0;
  let delivering = 0;
  let failed = 0;
  let lastSentAt: number | null = null;
  let lastNonFailedSentAt: number | null = null;
  let latestUserFailed = false;

  const messages: BoardDetailMessage[] = [];
  for (const m of userMsgs) {
    if (m.status === "pending") {
      pending += 1;
    } else if (m.status === "delivering") {
      delivering += 1;
    } else if (m.status === "failed") {
      failed += 1;
    }
    if (lastSentAt === null || m.at >= lastSentAt) {
      lastSentAt = m.at;
      latestUserFailed = m.status === "failed";
    }
    if (m.status !== "failed" && (lastNonFailedSentAt === null || m.at >= lastNonFailedSentAt)) {
      lastNonFailedSentAt = m.at;
    }
    const attachments = mediaByMessage.get(m.id);
    messages.push({
      id: m.id,
      role: "user",
      text: clipText(m.text, MAX_MESSAGE_CHARS),
      at: m.at,
      status: m.status,
      images: m.images || 0,
      ...(attachments?.length ? { media: attachments } : {}),
    });
  }

  const agentEntries =
    storedAgentMsgs.length > 0
      ? storedAgentMsgs.map((m) => ({ id: m.id, text: m.text, at: m.at }))
      : Array.isArray(agent?.messages)
        ? agent.messages.map((m) => ({ id: m.id, text: m.text, at: m.at }))
        : [];

  let lastAgentAt: number | null = null;
  for (const am of agentEntries) {
    const parsedAt = parseIsoMs(am.at);
    if (parsedAt !== null && (lastAgentAt === null || parsedAt > lastAgentAt)) {
      lastAgentAt = parsedAt;
    }
    messages.push({
      id: am.id,
      role: "agent",
      text: clipText(am.text, MAX_MESSAGE_CHARS),
      at: parsedAt ?? (typeof agent?.updatedAt === "number" ? agent.updatedAt : null),
      status: null,
      images: 0,
    });
  }
  if (lastAgentAt === null && agentEntries.length > 0 && typeof agent?.updatedAt === "number") {
    lastAgentAt = agent.updatedAt;
  }

  messages.sort((a, b) => (a.at ?? 0) - (b.at ?? 0));

  const classification = classifyBoardCard({
    kind: row.kind,
    agent,
    shipped,
    lastSentAt: lastNonFailedSentAt,
    lastAgentAt,
    waiting: pending > 0 || delivering > 0,
    latestUserFailed,
    now,
  });

  const updatedAt = Math.max(
    Number(row.created_at) || 0,
    lastSentAt ?? 0,
    lastAgentAt ?? 0,
    typeof agent?.updatedAt === "number" ? agent.updatedAt : 0,
  );

  return Response.json(
    {
      now_ms: now,
      chat: {
        id: row.id,
        app: row.app,
        repo: apps[row.app]?.repo ?? null,
        kind: row.kind,
        coordinator: row.is_coordinator === 1,
        area: normalizeArea(row.area) ?? normalizeArea(clEntry?.area),
        has_changelog: clEntry !== null || classification.column === "on_main" || classification.column === "released",
        title: clipText(row.title || userMsgs[0]?.text || row.id, 140),
        sender: row.sender_name || row.login,
        created_at: Number(row.created_at) || 0,
        updated_at: updatedAt,
        column: classification.column,
        substatus: classification.substatus,
        asks: classification.asks,
        activity: classification.activity,
        ended: agent?.ended === true,
        shipped,
        releases: classification.releases,
        ci: classification.ci,
        issue:
          row.issue_number !== null && row.issue_url ? { number: Number(row.issue_number), url: row.issue_url } : null,
        counts: {
          user: userMsgs.length,
          agent: agentEntries.length,
          pending,
          delivering,
          failed,
        },
        messages,
      },
    },
    { headers: { "Cache-Control": "no-store" } },
  );
}

const BOARD_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>FeedbackKit — Kanban Board</title>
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
    --shadow-lg: 0 18px 48px rgba(31, 35, 40, 0.18);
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
      --shadow-lg: 0 20px 56px rgba(0, 0, 0, 0.52);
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
    --shadow-lg: 0 20px 56px rgba(0, 0, 0, 0.52);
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
    max-width: 112rem;
    margin: 0 auto;
    padding: 1.1rem max(1rem, env(safe-area-inset-right, 0px)) 2.5rem max(1rem, env(safe-area-inset-left, 0px));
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
    font-size: 0.9rem;
    font-weight: 500;
    min-height: 2.5rem;
    padding: 0.4rem 0.8rem;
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
    font-size: 0.78rem;
    font-weight: 650;
    padding: 0.14rem 0.5rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    white-space: nowrap;
  }
  .pill.live { border-color: var(--live); color: var(--live); background: var(--live-soft); }
  .pill.warn { border-color: var(--warn); color: var(--warn); background: var(--warn-soft); }
  .pill.accent { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
  .pill.err { border-color: var(--err); color: var(--err); background: var(--err-soft); }
  .pill.purple { border-color: var(--purple); color: var(--purple); background: var(--purple-soft); }
  .pill.muted { border-color: var(--border); color: var(--text-dim); background: var(--surface-2); }
  .dot { width: 0.46rem; height: 0.46rem; border-radius: 50%; display: inline-block; background: currentColor; }
  @keyframes pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }
  @media (prefers-reduced-motion: no-preference) { .dot.pulsing { animation: pulse 2s ease-in-out infinite; } }

  .toolbar {
    display: flex;
    flex-wrap: wrap;
    gap: 0.6rem;
    align-items: center;
    justify-content: space-between;
  }
  .app-filters { display: flex; flex-wrap: wrap; gap: 0.4rem; align-items: center; }
  .search-wrap { display: flex; flex-wrap: wrap; gap: 0.45rem; align-items: center; flex: 1 1 16rem; justify-content: flex-end; }
  .search-input {
    flex: 1 1 14rem;
    max-width: 24rem;
    min-height: 2.5rem;
    padding: 0.4rem 0.8rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--surface);
    color: var(--text);
    font-family: var(--sans);
    font-size: 0.94rem;
  }
  .meta-line { font-size: 0.86rem; color: var(--text-dim); font-variant-numeric: tabular-nums; }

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

  .board {
    display: grid;
    grid-template-columns: repeat(5, minmax(16.5rem, 1fr));
    gap: 0.85rem;
    align-items: start;
    overflow-x: auto;
    padding-bottom: 0.5rem;
  }
  @media (max-width: 720px) {
    .board {
      grid-template-columns: 1fr;
      overflow-x: visible;
    }
  }
  .col {
    background: var(--col-bg);
    border: 1px solid var(--border);
    border-top: 4px solid var(--border-strong);
    border-radius: 12px;
    padding: 0.75rem;
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    min-height: 12rem;
  }
  .col.col-needs_you { border-top-color: var(--warn); }
  .col.col-working { border-top-color: var(--live); }
  .col.col-on_main { border-top-color: var(--accent); }
  .col.col-released { border-top-color: var(--live); }
  .col.col-done { border-top-color: var(--muted); }
  .col-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0.1rem 0.15rem 0.35rem;
    border-bottom: 1px solid var(--border);
  }
  .col-title { margin: 0; font-size: 1rem; font-weight: 700; display: flex; align-items: center; gap: 0.4rem; }
  .col-desc { margin: 0.15rem 0 0; font-size: 0.8rem; color: var(--text-dim); }
  .col-count {
    font-size: 0.82rem;
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    padding: 0.1rem 0.5rem;
    border-radius: 999px;
    background: var(--surface);
    border: 1px solid var(--border);
    color: var(--text-dim);
  }
  .col-cards { display: flex; flex-direction: column; gap: 0.55rem; }
  .col-empty {
    font-size: 0.86rem;
    color: var(--text-dim);
    text-align: center;
    padding: 1.4rem 0.6rem;
    border: 1px dashed var(--border);
    border-radius: 8px;
  }

  .card {
    width: 100%;
    text-align: left;
    font: inherit;
    color: inherit;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 0.72rem 0.8rem;
    box-shadow: var(--shadow);
    cursor: pointer;
    display: flex;
    flex-direction: column;
    gap: 0.42rem;
    transition: border-color 140ms ease, transform 140ms ease;
  }
  .card:hover { border-color: var(--accent); transform: translateY(-1px); }
  .card.is-coordinator { border-left: 4px solid var(--purple); }
  .card-top { display: flex; flex-wrap: wrap; align-items: center; gap: 0.32rem; }
  .card-age { margin-left: auto; font-size: 0.78rem; color: var(--text-dim); font-variant-numeric: tabular-nums; }
  .card-title { margin: 0; font-size: 0.96rem; font-weight: 650; line-height: 1.35; overflow-wrap: anywhere; }
  .card-activity { margin: 0; font-size: 0.84rem; color: var(--accent); font-weight: 600; }
  .card-preview {
    margin: 0;
    font-size: 0.84rem;
    color: var(--text-dim);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    overflow-wrap: anywhere;
  }
  .card-foot {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.78rem;
    color: var(--text-dim);
    margin-top: 0.1rem;
  }
  .gh-links { display: flex; flex-wrap: wrap; gap: 0.32rem; margin-top: 0.1rem; }
  .gh-chip {
    font-family: var(--mono);
    font-size: 0.76rem;
    font-weight: 600;
    padding: 0.14rem 0.45rem;
    border-radius: 6px;
    border: 1px solid var(--live);
    background: var(--live-soft);
    color: var(--live);
    text-decoration: none;
  }
  .gh-chip.pr { border-color: var(--warn); background: var(--warn-soft); color: var(--warn); }
  .gh-chip.issue { border-color: var(--accent); background: var(--accent-soft); color: var(--accent); }
  .gh-chip.fail { border-color: var(--err); background: var(--err-soft); color: var(--err); }
  .gh-chip:hover { filter: brightness(0.92); text-decoration: underline; }

  .backdrop {
    position: fixed;
    inset: 0;
    background: rgba(0, 0, 0, 0.42);
    display: none;
    z-index: 40;
  }
  .backdrop.open { display: block; }
  .drawer {
    position: fixed;
    top: 0;
    right: 0;
    bottom: 0;
    width: min(38rem, 100vw);
    background: var(--surface);
    border-left: 1px solid var(--border);
    box-shadow: var(--shadow-lg);
    transform: translateX(102%);
    transition: transform 180ms ease;
    z-index: 50;
    display: flex;
    flex-direction: column;
  }
  .drawer.open { transform: translateX(0); }
  .drawer-head {
    padding: 1rem 1.15rem;
    border-bottom: 1px solid var(--border);
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
  }
  .drawer-head h2 { margin: 0.25rem 0 0; font-size: 1.18rem; line-height: 1.3; }
  .drawer-body {
    padding: 1rem 1.15rem 2rem;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 0.95rem;
    flex: 1;
  }
  .drawer-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem 0.7rem;
    font-size: 0.85rem;
    color: var(--text-dim);
  }
  .drawer-section-title {
    margin: 0 0 0.4rem;
    font-size: 0.82rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-dim);
  }
  .msg-list { display: flex; flex-direction: column; gap: 0.55rem; }
  .msg-bubble {
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: 9px;
    padding: 0.65rem 0.82rem;
  }
  .msg-bubble.user { border-left: 4px solid var(--accent); }
  .msg-bubble.agent { border-left: 4px solid var(--live); }
  .msg-meta {
    display: flex;
    justify-content: space-between;
    gap: 0.6rem;
    font-size: 0.8rem;
    color: var(--text-dim);
    margin-bottom: 0.25rem;
  }
  .msg-text { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; font-size: 0.94rem; }
  .msg-media { display: flex; flex-wrap: wrap; gap: 0.45rem; margin-top: 0.45rem; }
  .msg-media img {
    max-width: 10.5rem;
    max-height: 11rem;
    border-radius: 6px;
    border: 1px solid var(--border);
    object-fit: cover;
    display: block;
  }
  .msg-media video {
    max-width: 14rem;
    max-height: 12rem;
    border-radius: 6px;
    border: 1px solid var(--border);
    background: #0d0f12;
  }
  .gh-chip.changelog { border-color: var(--purple); background: var(--purple-soft); color: var(--purple); }
</style>
</head>
<body>
<div class="shell">
  <header>
    <div>
      <div class="eyebrow">
        <span>FeedbackKit · Kanban Board</span>
        <span class="pill live" id="liveBadge"><span class="dot pulsing"></span>D1 Live · 15s</span>
      </div>
      <h1>Feedback Kanban Board</h1>
      <p class="subtitle">Backed directly by D1 chats. Filter by app and click any card to inspect messages and GitHub links.</p>
    </div>
    <nav class="nav" aria-label="Dashboard navigation">
      <a class="btn" href="/changelog">Changelog</a>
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
      <button class="btn" id="refreshBtn" type="button">Refresh</button>
      <button class="btn" id="themeBtn" type="button">Theme</button>
    </nav>
  </header>

  <section class="auth-box" id="authBox" aria-label="Unlock Kanban board">
    <strong>Sign in required for board data</strong>
    <p class="subtitle">Behind Cloudflare Access this unlocks automatically. Outside Access, enter your runner or admin token once (kept only in this browser).</p>
    <div class="auth-row">
      <input type="password" id="tokenInput" placeholder="Runner or Admin token…"/>
      <button class="btn" id="unlockBtn" type="button">Unlock</button>
    </div>
  </section>

  <section class="toolbar" aria-label="Board filters">
    <div class="app-filters" id="appFilters"></div>
    <div class="search-wrap">
      <input class="search-input" id="searchInput" type="search" placeholder="Filter by title, chat ID, commit, PR, or text…"/>
      <span class="meta-line" id="syncStatus">Loading D1 board…</span>
    </div>
  </section>

  <main class="board" id="boardRoot" aria-label="Feedback Kanban columns"></main>
</div>

<div class="backdrop" id="backdrop"></div>
<aside class="drawer" id="drawer" aria-label="Chat details" aria-hidden="true">
  <div class="drawer-head">
    <div>
      <div class="card-top" id="drawerBadges"></div>
      <h2 id="drawerTitle">Chat</h2>
    </div>
    <button class="btn" id="closeDrawerBtn" type="button" aria-label="Close details">Close</button>
  </div>
  <div class="drawer-body" id="drawerBody"></div>
</aside>

<script>
const TOKEN_KEY = "fk_about_inspect_token";
const SIZE_KEY = "fk_text_size";
const COLUMN_ORDER = [
  { id: "needs_you", icon: "🙋", label: "Needs you", desc: "Waiting on your answer or review" },
  { id: "working", icon: "⚙️", label: "Working", desc: "Builder active or queued" },
  { id: "on_main", icon: "✅", label: "On main", desc: "Shipped commit awaiting release" },
  { id: "released", icon: "🚀", label: "Released", desc: "Included in a release tag" },
  { id: "done", icon: "💤", label: "Done / Idle", desc: "Ended, idle, or public issue" },
];
let DATA = null;
let SELECTED_APP = new URLSearchParams(window.location.search).get("app") || "all";
let SEARCH_TEXT = "";
let OPEN_CHAT_ID = null;

function getToken() {
  try { return localStorage.getItem(TOKEN_KEY) || ""; } catch { return ""; }
}
function authHeaders() {
  const t = getToken();
  return t ? { Authorization: "Bearer " + t } : {};
}
function esc(s) {
  return String(s ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}
function fmtAge(ms) {
  if (!ms) return "—";
  const sec = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (sec < 60) return sec + "s ago";
  if (sec < 3600) return Math.floor(sec / 60) + "m ago";
  if (sec < 86400) return Math.floor(sec / 3600) + "h ago";
  return Math.floor(sec / 86400) + "d ago";
}
function formatAppName(slug) {
  return slug
    .split("-")
    .map((part) => (part === "prhub" ? "PR Hub" : part.charAt(0).toUpperCase() + part.slice(1)))
    .join(" ");
}
function substatusPill(card) {
  switch (card.substatus) {
    case "asks": return ["warn", "Question"];
    case "needs_you": return ["warn", "Reply waiting"];
    case "pr_open": return ["warn", "PR open"];
    case "working": return ["live", "Building"];
    case "queued": return ["accent", "Queued"];
    case "checks_failed": return ["err", "Checks failed"];
    case "on_main": return ["accent", "Merged"];
    case "released": return ["live", card.releases && card.releases[0] ? card.releases[0].tag : "Released"];
    case "ended": return ["muted", "Ended"];
    case "issue": return ["accent", card.issue ? ("Issue #" + card.issue.number) : "Issue"];
    case "failed": return ["err", "Delivery failed"];
    default: return ["muted", "Idle"];
  }
}
function renderGitHubChips(card, stopProp) {
  const stop = stopProp ? ' onclick="event.stopPropagation()"' : "";
  const chips = [];
  if (card.has_changelog || card.column === "on_main" || card.column === "released") {
    const mediaIcon = card.changelog_has_video ? "🎬 " : (card.changelog_media_count > 0 ? "📸 " : "");
    const href = "/changelog?app=" + encodeURIComponent(card.app) + "#" + encodeURIComponent(card.id);
    chips.push('<a class="gh-chip changelog" href="' + href + '"' + stop + '>' + mediaIcon + 'Changelog ↗</a>');
  }
  if (card.issue && card.issue.url) {
    chips.push('<a class="gh-chip issue" href="' + esc(card.issue.url) + '" target="_blank" rel="noopener noreferrer"' + stop + '>Issue #' + esc(card.issue.number) + ' ↗</a>');
  }
  for (const rel of card.releases || []) {
    chips.push('<a class="gh-chip" href="' + esc(rel.url) + '" target="_blank" rel="noopener noreferrer"' + stop + '>' + esc(rel.tag) + ' ↗</a>');
  }
  if (card.shipped) {
    for (const pr of card.shipped.prs || []) {
      const cls = pr.ci === "failure" ? "gh-chip fail" : "gh-chip pr";
      chips.push('<a class="' + cls + '" href="' + esc(pr.url) + '" target="_blank" rel="noopener noreferrer"' + stop + '>PR #' + esc(pr.number) + ' · ' + esc(pr.state) + ' ↗</a>');
    }
    for (const c of (card.shipped.commits || []).slice(0, 3)) {
      const cls = c.ci === "failure" ? "gh-chip fail" : "gh-chip";
      chips.push('<a class="' + cls + '" href="' + esc(c.url) + '" target="_blank" rel="noopener noreferrer"' + stop + '>' + esc(c.sha.slice(0, 7)) + ' ↗</a>');
    }
  }
  return chips.length ? '<div class="gh-links">' + chips.join("") + '</div>' : "";
}
function matchesCard(card) {
  if (SELECTED_APP !== "all" && card.app !== SELECTED_APP) return false;
  if (!SEARCH_TEXT) return true;
  const q = SEARCH_TEXT.toLowerCase();
  const extra = [
    card.id,
    card.app,
    card.area || "",
    card.title,
    card.sender,
    card.activity || "",
    card.latest_preview || "",
    card.issue ? ("#" + card.issue.number) : "",
    ...(card.releases || []).map((r) => r.tag + " " + r.name),
    ...((card.shipped && card.shipped.commits) || []).map((c) => c.sha + " " + c.title),
    ...((card.shipped && card.shipped.prs) || []).map((p) => "#" + p.number + " " + p.title),
  ].join(" ").toLowerCase();
  return extra.includes(q);
}
function render() {
  if (!DATA) return;
  const filtersEl = document.getElementById("appFilters");
  const totalAll = (DATA.cards || []).length;
  let filterHtml = '<button class="btn" data-app="all" aria-pressed="' + (SELECTED_APP === "all") + '" type="button">All Apps (' + totalAll + ')</button>';
  for (const a of DATA.apps || []) {
    filterHtml += '<button class="btn" data-app="' + esc(a.app) + '" aria-pressed="' + (SELECTED_APP === a.app) + '" type="button">' + esc(formatAppName(a.app)) + ' (' + a.total + ')</button>';
  }
  filtersEl.innerHTML = filterHtml;
  filtersEl.querySelectorAll("button[data-app]").forEach((btn) => {
    btn.addEventListener("click", () => {
      SELECTED_APP = btn.dataset.app;
      const url = new URL(window.location.href);
      if (SELECTED_APP === "all") url.searchParams.delete("app");
      else url.searchParams.set("app", SELECTED_APP);
      window.history.replaceState(null, "", url.toString());
      render();
    });
  });

  const visible = (DATA.cards || []).filter(matchesCard);
  const byCol = Object.fromEntries(COLUMN_ORDER.map((c) => [c.id, []]));
  for (const card of visible) {
    if (byCol[card.column]) byCol[card.column].push(card);
  }

  document.getElementById("syncStatus").textContent =
    visible.length + " chat" + (visible.length === 1 ? "" : "s") + " · Updated " + new Date(DATA.now_ms).toLocaleTimeString();

  const root = document.getElementById("boardRoot");
  let html = "";
  for (const col of COLUMN_ORDER) {
    const cards = byCol[col.id];
    html += '<section class="col col-' + col.id + '" data-column="' + col.id + '">';
    html += '<div class="col-head"><div><h2 class="col-title">' + col.icon + ' ' + esc(col.label) + '</h2><p class="col-desc">' + esc(col.desc) + '</p></div><span class="col-count">' + cards.length + '</span></div>';
    html += '<div class="col-cards">';
    if (cards.length === 0) {
      html += '<div class="col-empty">No chats here</div>';
    } else {
      for (const card of cards) {
        const [pillCls, pillLabel] = substatusPill(card);
        const totalMsgs = (card.counts.user || 0) + (card.counts.agent || 0);
        html += '<button class="card' + (card.coordinator ? ' is-coordinator' : '') + '" type="button" data-chat="' + esc(card.id) + '">';
        html += '<div class="card-top">' +
          '<span class="pill muted">' + esc(formatAppName(card.app)) + '</span>' +
          (card.area ? '<span class="pill purple">' + esc(card.area) + '</span>' : '') +
          '<span class="pill ' + pillCls + '">' + (card.substatus === "working" ? '<span class="dot pulsing"></span>' : '') + esc(pillLabel) + '</span>' +
          (card.coordinator ? '<span class="pill purple">Coordinator</span>' : '') +
          '<span class="card-age">' + esc(fmtAge(card.updated_at)) + '</span>' +
          '</div>';
        html += '<p class="card-title">' + esc(card.title) + '</p>';
        if (card.activity) {
          html += '<p class="card-activity">' + esc(card.activity) + '</p>';
        }
        if (card.latest_preview && card.latest_preview !== card.title) {
          html += '<p class="card-preview">' + esc(card.latest_preview) + '</p>';
        }
        html += renderGitHubChips(card, true);
        html += '<div class="card-foot"><span>' + totalMsgs + ' msg' + (totalMsgs === 1 ? '' : 's') + '</span><span>·</span><span>' + esc(card.id) + '</span></div>';
        html += '</button>';
      }
    }
    html += '</div></section>';
  }
  root.innerHTML = html;
  root.querySelectorAll(".card[data-chat]").forEach((el) => {
    el.addEventListener("click", () => openChat(el.dataset.chat));
  });
}

async function openChat(id) {
  OPEN_CHAT_ID = id;
  const drawer = document.getElementById("drawer");
  const backdrop = document.getElementById("backdrop");
  const titleEl = document.getElementById("drawerTitle");
  const badgesEl = document.getElementById("drawerBadges");
  const bodyEl = document.getElementById("drawerBody");
  drawer.classList.add("open");
  drawer.setAttribute("aria-hidden", "false");
  backdrop.classList.add("open");
  titleEl.textContent = "Loading…";
  badgesEl.innerHTML = "";
  bodyEl.innerHTML = '<p class="subtitle">Loading messages from D1…</p>';

  try {
    const res = await fetch("/board/chats/" + encodeURIComponent(id) + ".json", {
      headers: authHeaders(),
      cache: "no-store",
    });
    if (res.status === 401) {
      closeDrawer();
      document.getElementById("authBox").classList.add("open");
      return;
    }
    if (!res.ok) throw new Error("HTTP " + res.status);
    const payload = await res.json();
    const chat = payload.chat;
    if (OPEN_CHAT_ID !== id) return;
    const [pillCls, pillLabel] = substatusPill(chat);
    titleEl.textContent = chat.title;
    badgesEl.innerHTML =
      '<span class="pill muted">' + esc(formatAppName(chat.app)) + '</span>' +
      (chat.area ? '<span class="pill purple">' + esc(chat.area) + '</span>' : '') +
      '<span class="pill ' + pillCls + '">' + esc(pillLabel) + '</span>' +
      (chat.coordinator ? '<span class="pill purple">Coordinator</span>' : '');

    let detail = '<div class="drawer-meta">' +
      '<span>ID: <code>' + esc(chat.id) + '</code></span>' +
      '<span>Sender: ' + esc(chat.sender) + '</span>' +
      '<span>Updated ' + esc(fmtAge(chat.updated_at)) + '</span>' +
      (chat.has_changelog ? '<a href="/changelog?app=' + encodeURIComponent(chat.app) + '#' + encodeURIComponent(chat.id) + '">Changelog ↗</a>' : '') +
      (chat.kind === "agent" ? '<a href="/about/threads#chat=' + esc(chat.id) + '">Open in Live Threads ↗</a>' : '') +
      '</div>';

    const chips = renderGitHubChips(chat, false);
    if (chips) {
      detail += '<div><h3 class="drawer-section-title">Links</h3>' + chips + '</div>';
    }
    detail += '<div><h3 class="drawer-section-title">Messages (' + (chat.messages || []).length + ')</h3><div class="msg-list">';
    for (const m of chat.messages || []) {
      const who = m.role === "user" ? (chat.sender || "User") : "Agent";
      const extra = [
        m.status && m.status !== "delivered" ? m.status : "",
        m.images ? (m.images + " attachment" + (m.images === 1 ? "" : "s")) : "",
      ].filter(Boolean).join(" · ");
      const mediaHtml = (m.media && m.media.length)
        ? '<div class="msg-media">' + m.media.map((att) =>
            att.is_video
              ? '<video controls playsinline preload="metadata" src="' + esc(att.url) + '"></video>'
              : '<a href="' + esc(att.url) + '" target="_blank" rel="noopener noreferrer"><img loading="lazy" src="' + esc(att.url) + '" alt="Attachment"/></a>'
          ).join("") + '</div>'
        : "";
      detail += '<div class="msg-bubble ' + m.role + '">' +
        '<div class="msg-meta"><strong>' + esc(who) + (extra ? (" · " + esc(extra)) : "") + '</strong><span>' + esc(fmtAge(m.at)) + '</span></div>' +
        '<p class="msg-text">' + esc(m.text || "(attachment)") + '</p>' +
        mediaHtml +
        '</div>';
    }
    detail += '</div></div>';
    bodyEl.innerHTML = detail;
  } catch (err) {
    bodyEl.innerHTML = '<p class="subtitle">Could not load chat: ' + esc(err.message) + '</p>';
  }
}

function closeDrawer() {
  OPEN_CHAT_ID = null;
  const drawer = document.getElementById("drawer");
  drawer.classList.remove("open");
  drawer.setAttribute("aria-hidden", "true");
  document.getElementById("backdrop").classList.remove("open");
  const url = new URL(window.location.href);
  if (url.searchParams.has("chat")) {
    url.searchParams.delete("chat");
    window.history.replaceState(null, "", url.toString());
  }
}

let INITIAL_CHAT_HANDLED = false;
function requestedChatId() {
  const fromQuery = new URLSearchParams(window.location.search).get("chat");
  if (fromQuery) return fromQuery;
  const hashMatch = /^#chat=([^&]+)/.exec(window.location.hash || "");
  return hashMatch ? decodeURIComponent(hashMatch[1]) : null;
}

async function poll() {
  if (document.hidden && DATA) return;
  try {
    const res = await fetch("/board.json", { headers: authHeaders(), cache: "no-store" });
    if (res.status === 401) {
      document.getElementById("authBox").classList.add("open");
      document.getElementById("syncStatus").textContent = "Sign in or enter token to load board";
      return;
    }
    if (!res.ok) throw new Error("HTTP " + res.status);
    document.getElementById("authBox").classList.remove("open");
    DATA = await res.json();
    render();
    if (!INITIAL_CHAT_HANDLED) {
      INITIAL_CHAT_HANDLED = true;
      const target = requestedChatId();
      if (target) openChat(target);
    }
  } catch (err) {
    document.getElementById("syncStatus").textContent = "Sync error: " + err.message;
  }
}

document.getElementById("searchInput").addEventListener("input", (e) => {
  SEARCH_TEXT = e.target.value.trim();
  render();
});
document.getElementById("unlockBtn").addEventListener("click", () => {
  const val = document.getElementById("tokenInput").value.trim();
  if (!val) return;
  try { localStorage.setItem(TOKEN_KEY, val); } catch {}
  document.getElementById("tokenInput").value = "";
  poll();
});
document.getElementById("tokenInput").addEventListener("keydown", (e) => {
  if (e.key === "Enter") document.getElementById("unlockBtn").click();
});
document.getElementById("refreshBtn").addEventListener("click", poll);
document.getElementById("closeDrawerBtn").addEventListener("click", closeDrawer);
document.getElementById("backdrop").addEventListener("click", closeDrawer);
document.addEventListener("keydown", (e) => { if (e.key === "Escape") closeDrawer(); });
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

document.addEventListener("visibilitychange", () => { if (!document.hidden) poll(); });
poll();
setInterval(poll, 15000);
</script>
</body>
</html>
`;

/** Serves the self-contained D1 Kanban Board HTML shell (`GET /board`). */
export function boardHtmlResponse(): Response {
  return new Response(BOARD_HTML, {
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Cache-Control": "public, max-age=60",
    },
  });
}
