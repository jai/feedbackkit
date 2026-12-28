import { computeThreadAgentState, isWorkingFresh, WORKING_STALE_MS, type ThreadAgentState } from "./agent-state.ts";
import { buildAutoChangelogUpsert, normalizeArea, normalizeBuilderAgent, normalizeBuilderModel } from "./changelog.ts";
import type { Chat, ChatMessage } from "./chat.ts";
import { parsePreferredAgent, parsePreferredModel } from "./eval-parser.ts";
import { parseShipped, type Shipped } from "./shipped.ts";
import { applyTitleWrite, titleOwnerOf, type TitleOwner, type TitleWrite } from "./title-owner.ts";
import { sha256Hex } from "./util.ts";

export { isWorkingFresh, WORKING_STALE_MS, type ThreadAgentState };

/**
 * Feedback on the app, from the app (docs/api.md). The Worker only keeps it: each message waits here until
 * the owner's runner takes it, starts or tells a coding agent on the owner's Mac, and brings the agent's words back.
 * Nothing here calls a model. The runner reaches out to the Worker; the Worker never reaches the runner.
 */

const MAX_TEXT = 8_000;
/** Screenshots on one message: how many, and each one's size decoded. The app sends JPEGs of at most 1568 px. */
const MAX_IMAGES = 4;
const MAX_IMAGE_BYTES = 1_500_000;
/** What an image may be, and the base64 its bytes start with, so a mislabelled file is refused. */
const IMAGE_STARTS = { "image/jpeg": "/9j/", "image/png": "iVBORw0KGgo" } as const;
type ImageType = keyof typeof IMAGE_STARTS;
const BASE64 = /^[A-Za-z0-9+/]+={0,2}$/;
/** Videos on one message, what they may be, and each one's size: they go up first (`newUpload`, `putUpload`). */
export const MAX_VIDEOS = 2;
export const MAX_VIDEO_BYTES = 50 * 1024 * 1024;
export const VIDEO_TYPES = ["video/mp4", "video/quicktime"] as const;
/** Pictures and videos together, as the app's tray holds them. */
const MAX_ATTACHMENTS = 4;
/** A day's videos at most: one longer is refused. */
const MAX_VIDEO_MS = 86_400_000;
/** Uploads a sender may hold that no message took yet; ones a day old do not count, and `sweepUploads` drops them. */
const MAX_OPEN_UPLOADS = 10;
const UPLOAD_STALE_MS = 86_400_000;
const UPLOAD_ID = /^up_[0-9a-f]{16}$/;
const UPLOAD_URI = /^\/v2\/feedback\/uploads\/(up_[0-9a-f]{16})$/;
const CHAT_ID = /^fb_[0-9a-f]{16}$/;
const MESSAGE_ID = /^m_[0-9a-f]{16}$/;
/** The runner says it is alive on every poll; quieter than this, the builder is offline. */
const RUNNER_FRESH_MS = 90_000;
/** A claimed message the runner never reported on: it stopped mid-delivery, and the message is not sent again. */
const DELIVERY_STUCK_MS = 15 * 60_000;
/**
 * A claim's lease. A claimed message with no result after this (the claim's answer was lost, or the runner restarted)
 * is offered and can be claimed again, until DELIVERY_STUCK_MS, when its chat says it failed. The runner keeps each
 * message once by its id (docs/worker.md#the-runners-messages).
 */
const CLAIM_LEASE_MS = 5 * 60_000;
/** A message the runner may claim at `now`: pending, or claimed and its lease run out before the chat says it failed. */
const CLAIMABLE =
  "(m.status = 'pending' OR (m.status = 'delivering' AND m.claimed_at < ?1 - " +
  CLAIM_LEASE_MS +
  " AND m.claimed_at >= ?1 - " +
  DELIVERY_STUCK_MS +
  "))";
const MAX_AGENT_MESSAGES = 500;
const MAX_AGENT_TEXT = 20_000;

/** Under each sender's R2 prefix: a message's screenshots, as `{media_type, data}` JSON. */
export const imageKey = (prefix: string, chat: string, message: string, index: number) =>
  `${prefix}feedback/chats/${chat}/img/${message}/${index}.json`;

/** Under each sender's R2 prefix: an uploaded video's bytes, as they came. */
export const uploadKey = (prefix: string, upload: string) => `${prefix}feedback/uploads/${upload}`;

/** Where an upload's bytes go (`PUT`) and the `uri` a message's `videos` name it by: one path. */
export const uploadPath = (upload: string) => `/v2/feedback/uploads/${upload}`;

export interface FeedbackThread {
  id: string;
  title: string;
  createdAt: string;
  /** The sender's full initial message text, for the row's expandable preview; omitted when empty. */
  initialMessage?: string;
  /** The chat's coding thread, once the runner has found it; issue chats have none. */
  thread?: AgentSide["thread"];
  /** Where an agent chat stands, for its row: issue chats have none. */
  agent?: ThreadAgentState;
  /** What the chat's feedback shipped, for the row's accessories; null until the runner found any. */
  shipped?: Shipped | null;
  /** The runner tidied the agent's chat away: a reply can't reach it, so the chat is read-only. */
  ended?: true;
  /** Persistent coordinator chat for this app and sender, pinned separately from individual feedback threads. */
  coordinator?: true;
  /** Optional Feature Area tag (e.g. "Alerts", "Workspaces", "PR Diff") for chip display and grouping. */
  area?: string;
  /** Optional user-selected preferred builder agent for this thread. */
  preferredAgent?: string;
  /** Optional user-selected preferred builder model for this thread. */
  preferredModel?: string;
  /** ISO-8601 timestamp of the latest agent reply, omitted when the agent has not replied yet. */
  lastAgentAt?: string;
  /** ISO-8601 timestamp of the latest non-failed sender message, omitted when none exists. */
  lastSentAt?: string;
}

/**
 * Evaluates the explicit agent-state table (`worker/src/agent-state.ts`, `docs/agent-state.md`):
 * ended -> idle; unanswered asks -> needs_you (asks: true); fresh isWorking (< 12h) -> working;
 * waiting or unseen user reply -> working (queued: true); else idle.
 */
export function threadAgentState(
  agent: AgentSide | null,
  lastSentAt: number | null,
  _lastAgentAt: number | null,
  waiting: boolean,
  now: number = Date.now(),
): ThreadAgentState {
  return computeThreadAgentState({ agent, lastSentAt, waiting, now });
}

export interface FeedbackImage {
  media_type: ImageType;
  /** The bytes in base64. */
  data: string;
}

/** A video on a message: an upload of the sender's, put and not yet taken, and how long it runs when the app said. */
export interface FeedbackVideo {
  upload: string;
  duration_ms: number | null;
}

export interface FeedbackInput {
  text: string;
  /** The app's build, so the agent knows what Jai was looking at. */
  build: string | null;
  images: FeedbackImage[];
  /** After the pictures; absent from callers before videos. */
  videos?: FeedbackVideo[];
  /** True when starting or messaging the app's persistent coordinator conversation. */
  coordinator?: true;
  /** Optional preferred builder agent: omitted leaves existing chat setting, null resets to Auto. */
  preferredAgent?: string | null;
  /** Optional preferred builder model: omitted leaves existing chat setting, null resets to Auto. */
  preferredModel?: string | null;
}

export type MessageStatus = "pending" | "delivering" | "delivered" | "failed" | "removed";

/** One of Jai's messages, as kept. Only the app's POST writes a new one; only the runner's claim and result change it. */
export interface StoredMessage {
  id: string;
  /** Epoch ms when the Worker took it: orders the chat and the queue. */
  at: number;
  text: string;
  build: string | null;
  /** Its pictures and videos. */
  images: number;
  /** How many of `images` are videos. */
  videos: number;
  /** The chat's first message starts the agent; every other one is told to it. */
  first: boolean;
  status: MessageStatus;
  /** When the runner claimed it. */
  claimedAt: number | null;
  /** Why it was not delivered. */
  detail: string | null;
  preferredAgent?: string | null;
  preferredModel?: string | null;
}

/** The agent's side of a chat, written only by the runner. */
export interface AgentSide {
  messages: Array<{ id: string; text: string; at: string | null }>;
  isWorking: boolean;
  activity: string | null;
  /** Where the agent runs, as the runner names it: its Agents thread, so the app can link the two. */
  thread: { host: string; id: string } | null;
  updatedAt: number;
  /** What the chat's feedback shipped (shipped.ts); absent until the runner found any. */
  shipped?: Shipped | null;
  /** The runner tidied the agent's chat away, or it is gone: a reply can't reach it. */
  ended?: true;
  /** The agent's last word asks the sender a question; a message of the sender's after `updatedAt` answers it. */
  asks?: true;
}

/**
 * A message of the chat, with how many screenshots Jai sent on it. `images` counts its videos too, so an app from before
 * videos still says the message carries something; `videos` says how many of them are videos.
 */
export interface FeedbackMessage extends ChatMessage {
  images: number;
  videos?: number;
  /** The sender's persisted delivery state; absent on messages from the agent. */
  status?: MessageStatus;
}

export interface FeedbackChat extends Chat {
  messages: FeedbackMessage[];
  id: string;
  /** Whether the runner is taking work and the Mac it starts agents on answers. Without it a message waits here. */
  builderOnline: boolean;
  thread: AgentSide["thread"];
  /** What the chat's feedback shipped (docs/api.md#shipped); null until the runner found any. */
  shipped: Shipped | null;
  /** The agent's chat was tidied away: a reply can't reach it, so the chat is read-only. */
  ended: boolean;
  preferredAgent?: string;
  preferredModel?: string;
}

/** What a runner poll answers: Jai's messages it has not taken, oldest first. */
export interface RunnerWork {
  chat: string;
  message: string;
  first: boolean;
  at: number;
  /** How the sender's app names them ("Jai"); null: by their login. */
  name: string | null;
  /** True when this message belongs to the app's persistent coordinator conversation. */
  coordinator?: true;
  preferred_agent?: string;
  preferred_model?: string;
}

/** R2, as this needs it for screenshots and videos. */
export interface ImageBucket {
  put(
    key: string,
    value: string | ArrayBuffer,
    options?: { httpMetadata?: { contentType?: string } },
  ): Promise<unknown>;
  get(key: string): Promise<{ json<T>(): Promise<T>; body: ReadableStream | string | Uint8Array; size: number } | null>;
  delete(keys: string | string[]): Promise<unknown>;
}

/**
 * One sender's corner of FeedbackKit's store (docs/worker.md#storage): their chats in D1, their screenshots in R2
 * under `prefix`. `name` is how their app names them, when it does.
 */
export interface FeedbackStore {
  db: D1Database;
  bucket: ImageBucket;
  app: string;
  /** Lower-case. */
  login: string;
  prefix: string;
  name?: string | null;
}

export function senderStore(
  db: D1Database,
  bucket: ImageBucket,
  app: string,
  login: string,
  name: string | null = null,
): FeedbackStore {
  const lower = login.toLowerCase();
  return { db, bucket, app, login: lower, prefix: `apps/${app}/users/${lower}/`, name };
}

interface ChatRow {
  id: string;
  title: string;
  created_at: number;
  agent: string | null;
  thread_host: string | null;
  thread_id: string | null;
  sender_name: string | null;
  is_coordinator?: number;
  area?: string | null;
  preferred_agent?: string | null;
  preferred_model?: string | null;
  title_set_by?: string;
}

interface MessageRow {
  id: string;
  at: number;
  text: string;
  build: string | null;
  images: number;
  videos?: number;
  first: number;
  status: MessageStatus | null;
  claimed_at: number | null;
  detail: string | null;
  preferred_agent?: string | null;
  preferred_model?: string | null;
}

function stored(row: MessageRow): StoredMessage {
  return {
    id: row.id,
    at: row.at,
    text: row.text,
    build: row.build,
    images: row.images,
    videos: row.videos ?? 0,
    first: row.first === 1,
    status: row.status ?? "delivered",
    claimedAt: row.claimed_at,
    detail: row.detail,
    preferredAgent: row.preferred_agent ?? null,
    preferredModel: row.preferred_model ?? null,
  };
}

/** The sender's chat of this kind; null when it is not theirs or not there. */
async function chatRow(store: FeedbackStore, chat: string, kind: "agent" | "issue" = "agent"): Promise<ChatRow | null> {
  if (!CHAT_ID.test(chat)) {
    return null;
  }
  return store.db
    .prepare(
      "SELECT id, title, created_at, agent, thread_host, thread_id, sender_name, is_coordinator, area," +
        " preferred_agent, preferred_model, title_set_by FROM active_chats" +
        " WHERE id = ? AND app = ? AND login = ? AND kind = ?",
    )
    .bind(chat, store.app, store.login, kind)
    .first<ChatRow>();
}

/**
 * The chat a send with this `client_ref` went to, if one did: in `chat`, or with no chat named in any of the sender's
 * chats. A null chat reserves a deleted chat's receipt without exposing the chat or resending.
 * The message keeps the ref, and `messages_by_client_ref` (UNIQUE on chat and ref) refuses a second one.
 */
export async function chatOfRef(
  store: FeedbackStore,
  chat: string | null,
  ref: string,
): Promise<{ chat: string | null } | null> {
  return store.db
    .prepare(
      "SELECT CASE WHEN c.deleted_at IS NULL THEN m.chat END AS chat FROM messages m JOIN chats c ON c.id = m.chat" +
        " WHERE c.app = ? AND c.login = ? AND m.client_ref = ?" +
        (chat ? " AND m.chat = ?" : "") +
        " LIMIT 1",
    )
    .bind(store.app, store.login, ref, ...(chat ? [chat] : []))
    .first<{ chat: string | null }>();
}

/**
 * The id of the new chat a send with this `client_ref` opens: the same for every retry, so the chat's primary key
 * refuses a second one in the same transaction as the insert.
 */
export async function chatIdOfRef(store: FeedbackStore, ref: string): Promise<string> {
  return `fb_${(await sha256Hex(`${store.app}:${store.login}:${ref}`)).slice(0, 16)}`;
}

export function isFeedbackId(id: string): boolean {
  return CHAT_ID.test(id);
}

export function newId(prefix: string): string {
  const bytes = crypto.getRandomValues(new Uint8Array(8));
  return `${prefix}_${Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("")}`;
}

/** Words, screenshots, videos or any of them; `null` for anything the agent should not get. */
export function parseFeedbackInput(body: unknown): FeedbackInput | null {
  const { text, build, images, videos, coordinator, preferredAgent, preferredModel } = (body ?? {}) as {
    text?: unknown;
    build?: unknown;
    images?: unknown;
    videos?: unknown;
    coordinator?: unknown;
    preferredAgent?: unknown;
    preferredModel?: unknown;
  };
  const pictures = parseImages(images);
  const films = parseVideos(videos);
  const parsedAgent = parsePreferredAgent(preferredAgent);
  const parsedModel = parsePreferredModel(preferredModel);
  if (
    typeof text !== "string" ||
    text.length > MAX_TEXT ||
    pictures === null ||
    films === null ||
    parsedAgent === null ||
    parsedModel === null ||
    pictures.length + films.length > MAX_ATTACHMENTS ||
    (!text.trim() && !pictures.length && !films.length) ||
    (coordinator !== undefined && typeof coordinator !== "boolean")
  ) {
    return null;
  }
  return {
    text: text.trim(),
    build: typeof build === "string" && /^[\w.-]{1,20}$/.test(build) ? build : null,
    images: pictures,
    videos: films,
    ...(coordinator === true ? { coordinator: true as const } : {}),
    ...(preferredAgent !== undefined ? { preferredAgent: parsedAgent ?? null } : {}),
    ...(preferredModel !== undefined ? { preferredModel: parsedModel ?? null } : {}),
  };
}

/** `[{uri, mimeType, size, duration_ms?}]`, each naming an upload by the `uri` its ticket gave. */
function parseVideos(value: unknown): FeedbackVideo[] | null {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value) || value.length > MAX_VIDEOS) {
    return null;
  }
  const videos: FeedbackVideo[] = [];
  for (const item of value) {
    const { uri, duration_ms: duration } = (item ?? {}) as { uri?: unknown; duration_ms?: unknown };
    const upload = typeof uri === "string" ? UPLOAD_URI.exec(uri)?.[1] : undefined;
    if (
      !upload ||
      videos.some((video) => video.upload === upload) ||
      (duration !== undefined &&
        duration !== null &&
        (typeof duration !== "number" || !Number.isInteger(duration) || duration < 0 || duration > MAX_VIDEO_MS))
    ) {
      return null;
    }
    videos.push({ upload, duration_ms: typeof duration === "number" ? duration : null });
  }
  return videos;
}

function parseImages(value: unknown): FeedbackImage[] | null {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value) || value.length > MAX_IMAGES) {
    return null;
  }
  const images: FeedbackImage[] = [];
  for (const item of value) {
    const { media_type: type, data } = (item ?? {}) as { media_type?: unknown; data?: unknown };
    if (
      typeof type !== "string" ||
      !(type in IMAGE_STARTS) ||
      typeof data !== "string" ||
      data.length % 4 !== 0 ||
      data.length > Math.ceil(MAX_IMAGE_BYTES / 3) * 4 ||
      !BASE64.test(data) ||
      !data.startsWith(IMAGE_STARTS[type as ImageType])
    ) {
      return null;
    }
    images.push({ media_type: type as ImageType, data });
  }
  return images;
}

export function titleOf(text: string, untitled = "Screenshot"): string {
  if (!text.trim()) {
    return untitled;
  }
  const line = text.split("\n")[0].trim();
  return line.length > 60 ? `${line.slice(0, 59)}…` : line;
}

async function threads(
  store: FeedbackStore,
  kind: "agent" | "issue" = "agent",
  now: number = Date.now(),
): Promise<FeedbackThread[]> {
  const { results } = await store.db
    .prepare(
      "SELECT id, title, created_at, thread_host, thread_id, agent, is_coordinator, area," +
        " preferred_agent, preferred_model," +
        " (SELECT text FROM messages WHERE chat = chats.id AND (status IS NULL OR status != 'removed')" +
        " ORDER BY first DESC, at ASC, id ASC LIMIT 1) AS initial_message," +
        // A message that failed waits for nothing: it never makes the row Queued.
        " (SELECT max(at) FROM messages WHERE chat = chats.id AND (status IS NULL OR status NOT IN ('removed', 'failed')))" +
        " AS last_sent_at," +
        " (SELECT count(*) FROM messages WHERE chat = chats.id AND status IN ('pending', 'delivering')) AS waiting," +
        " (SELECT max(at) FROM agent_messages WHERE chat = chats.id) AS last_agent_at" +
        " FROM active_chats AS chats WHERE app = ? AND login = ? AND kind = ? ORDER BY created_at DESC",
    )
    .bind(store.app, store.login, kind)
    .all<
      ChatRow & {
        initial_message: string | null;
        last_sent_at: number | null;
        waiting: number;
        last_agent_at: string | null;
      }
    >();
  return results.map((row) => {
    const initialMessage = row.initial_message?.trim() ?? "";
    const area = normalizeArea(row.area);
    const parsedAgentAt = row.last_agent_at ? Date.parse(row.last_agent_at) : Number.NaN;
    const lastAgentAt = Number.isFinite(parsedAgentAt) ? new Date(parsedAgentAt).toISOString() : undefined;
    const lastSentAt =
      row.last_sent_at !== null && Number.isFinite(row.last_sent_at)
        ? new Date(row.last_sent_at).toISOString()
        : undefined;
    return {
      id: row.id,
      title: row.title,
      createdAt: new Date(row.created_at).toISOString(),
      ...(initialMessage ? { initialMessage } : {}),
      ...(kind === "agent" ? agentRow(row, now) : {}),
      ...(row.is_coordinator === 1 ? { coordinator: true as const } : {}),
      ...(area ? { area } : {}),
      ...(row.preferred_agent ? { preferredAgent: row.preferred_agent } : {}),
      ...(row.preferred_model ? { preferredModel: row.preferred_model } : {}),
      ...(lastAgentAt ? { lastAgentAt } : {}),
      ...(lastSentAt ? { lastSentAt } : {}),
    };
  });
}

function agentRow(
  row: ChatRow & { last_sent_at: number | null; waiting: number; last_agent_at: string | null },
  now: number,
): Pick<FeedbackThread, "thread" | "shipped" | "agent" | "ended"> {
  const side = row.agent ? (JSON.parse(row.agent) as AgentSide) : null;
  return {
    thread: row.thread_host && row.thread_id ? { host: row.thread_host, id: row.thread_id } : null,
    shipped: side?.shipped ?? null,
    agent: threadAgentState(
      side,
      row.last_sent_at,
      row.last_agent_at ? Date.parse(row.last_agent_at) : null,
      row.waiting > 0,
      now,
    ),
    ...(side?.ended ? { ended: true as const } : {}),
  };
}

/** An issue sender's chats, newest first. */
export async function issueThreadList(store: FeedbackStore): Promise<FeedbackThread[]> {
  return threads(store, "issue");
}

/** The runner's last poll, as it left it: when, whether its Mac's Orca answered, and why not. */
interface RunnerBeat {
  at: number;
  orca: boolean;
  detail?: string | null;
}

/** Whether the builder is taking work, and why not: the runner's last poll and what it said about its Mac. */
export interface BuilderStatus {
  online: boolean;
  /** When the runner last polled, ISO 8601; null when it never has. */
  lastPollAt: string | null;
  /** Why it is offline, in a few words; null when it is online. */
  detail: string | null;
}

export function builderStatusOf(beat: RunnerBeat | null, now: number): BuilderStatus {
  if (!beat) {
    return { online: false, lastPollAt: null, detail: "The runner has never polled." };
  }
  const fresh = now - beat.at < RUNNER_FRESH_MS;
  const online = fresh && beat.orca;
  const detail = online
    ? null
    : !fresh
      ? `The runner has not polled for ${Math.round((now - beat.at) / 1000)} s.`
      : beat.detail || "The runner's Mac did not answer.";
  return { online, lastPollAt: new Date(beat.at).toISOString(), detail };
}

async function builderStatus(store: FeedbackStore, now: number): Promise<BuilderStatus> {
  const beat = await store.db
    .prepare("SELECT at, orca, detail FROM runner_beat WHERE id = 1")
    .first<{ at: number; orca: number; detail: string | null }>();
  return builderStatusOf(beat ? { at: beat.at, orca: beat.orca === 1, detail: beat.detail } : null, now);
}

async function builderOnline(store: FeedbackStore, now: number): Promise<boolean> {
  return (await builderStatus(store, now)).online;
}

export async function feedbackList(store: FeedbackStore, now: number) {
  const [list, status] = await Promise.all([threads(store, "agent", now), builderStatus(store, now)]);
  return { threads: list, builderOnline: status.online, builderStatus: status };
}

/** The one log line a list read leaves (`feedback_list_served`): what the app was told about the builder, and why. */
export function listServedLog(status: BuilderStatus, threadCount: number, now: number): string {
  const age = status.lastPollAt === null ? null : Math.round((now - Date.parse(status.lastPollAt)) / 1000);
  return JSON.stringify({
    event: "feedback_list_served",
    builderOnline: status.online,
    runnerPollAgeSeconds: age,
    detail: status.detail,
    threads: threadCount,
  });
}

async function messagesOf(store: FeedbackStore, chat: string): Promise<StoredMessage[]> {
  const { results } = await store.db
    .prepare(
      "SELECT id, at, text, build, images, first, status, claimed_at, detail," +
        " (SELECT count(*) FROM images i WHERE i.message = messages.id AND i.media_type LIKE 'video/%') AS videos" +
        " FROM messages WHERE chat = ? AND status IS NOT 'removed' ORDER BY at, id",
    )
    .bind(chat)
    .all<MessageRow>();
  return results.map(stored);
}

/** What the chat says of a message the runner took and never reported on. */
function effectiveStatus(message: StoredMessage, now: number): { status: MessageStatus; detail: string | null } {
  if (message.status === "delivering" && message.claimedAt !== null && now - message.claimedAt > DELIVERY_STUCK_MS) {
    return {
      status: "failed",
      detail: "The builder stopped while passing this on. Check the chat before sending again.",
    };
  }
  return { status: message.status, detail: message.detail };
}

/** Null for a chat that does not exist. */
export async function feedbackChat(store: FeedbackStore, chat: string, now: number): Promise<FeedbackChat | null> {
  const row = await chatRow(store, chat);
  if (!row) {
    return null;
  }
  const [mine, online] = await Promise.all([messagesOf(store, chat), builderOnline(store, now)]);
  const view = chatView(chat, mine, row.agent ? (JSON.parse(row.agent) as AgentSide) : null, online, now);
  return {
    ...view,
    ...(row.preferred_agent ? { preferredAgent: row.preferred_agent } : {}),
    ...(row.preferred_model ? { preferredModel: row.preferred_model } : {}),
  };
}

/**
 * Jai's messages and the agent's, in time order; working from a send until the agent's turn is over. An agent that asks
 * a question and works on is still working here: only the list's row says it needs the sender.
 */
export function chatView(
  id: string,
  mine: StoredMessage[],
  agent: AgentSide | null,
  online: boolean,
  now: number,
): FeedbackChat {
  const entries: Array<{ at: number; message: FeedbackMessage }> = mine.map((message) => ({
    at: message.at,
    message: {
      id: message.id,
      role: "you",
      text: message.text,
      anchor: null,
      images: message.images,
      ...(message.videos ? { videos: message.videos } : {}),
      status: message.status,
    },
  }));
  for (const message of agent?.messages ?? []) {
    entries.push({
      at: message.at ? Date.parse(message.at) : now,
      message: { id: message.id, role: "agent", text: message.text, anchor: null, images: 0 },
    });
  }
  entries.sort((a, b) => a.at - b.at);
  const statuses = mine.map((message) => ({ message, ...effectiveStatus(message, now) }));
  const waiting = statuses.some(({ status }) => status === "pending" || status === "delivering");
  // Delivered after the runner last looked: the agent's turn has started, whatever the last look said.
  const unseen = statuses.some(({ message, status }) => status === "delivered" && (agent?.updatedAt ?? 0) < message.at);
  const last = statuses.at(-1);
  const problem = last?.status === "failed" ? (last.detail ?? "This message could not be passed on.") : null;
  const isWorking = problem === null && !agent?.ended && (waiting || unseen || isWorkingFresh(agent, now));
  // Only a chat's first message starts its agent; a later one goes to the same agent, so it says so.
  const startsAgent = statuses.some(
    ({ message, status }) => message.first && (status === "pending" || status === "delivering"),
  );
  const activity = !isWorking
    ? null
    : waiting
      ? online
        ? startsAgent
          ? "Starting"
          : "Passing your message to the agent"
        : null
      : (agent?.activity ?? "Working");
  return {
    id,
    messages: entries.map(({ message }) => message),
    isWorking,
    activity,
    problem,
    costCents: null,
    model: null,
    effort: null,
    builderOnline: online,
    thread: agent?.thread ?? null,
    shipped: agent?.shipped ?? null,
    ended: agent?.ended === true,
  };
}

/**
 * A message from the sender: a new chat when `chat` is null, else the next in that chat. Null: no such chat. The
 * screenshots go to R2 first, then the chat and the message to D1 in one transaction: once this answers, the message
 * is kept (one checkmark). A `clientRef` goes on the message in that transaction: a second send with it is refused.
 */
export async function addFeedback(
  store: FeedbackStore,
  chat: string | null,
  input: FeedbackInput,
  now: number,
  clientRef: string | null = null,
): Promise<string | null> {
  return (await addMessage(store, chat, input, now, clientRef))?.chat ?? null;
}

/**
 * Bind the chat id and creation time read before uploading. A missing or purging chat yields NULL for the
 * NOT NULL parent column, rolling back the batch. Pending soft deletions continue to accept in-flight writes.
 */
export const writableChatId = "(SELECT id FROM chats WHERE id = ? AND created_at = ? AND purge_started_at IS NULL)";

/** Reclaim this attempt's new byte keys if the message did not commit. */
export async function recordMessage(
  store: FeedbackStore,
  writes: D1PreparedStatement[],
  message: string,
  keys: string[],
): Promise<void> {
  try {
    await store.db.batch(writes);
  } catch (error) {
    if (keys.length && !(await store.db.prepare("SELECT 1 FROM messages WHERE id = ?").bind(message).first())) {
      await store.bucket.delete(keys);
    }
    throw error;
  }
}

/** As `addFeedback`, answering the message's id too; `clientRef` is the app's own id for it (the live protocol's). */
export async function addMessage(
  store: FeedbackStore,
  chat: string | null,
  input: FeedbackInput,
  now: number,
  clientRef: string | null = null,
): Promise<{ chat: string; message: string } | null> {
  let target = chat;
  let createdAt = now;
  let existingAgent: AgentSide | null = null;
  if (target) {
    const found = await chatRow(store, target);
    if (!found) {
      return null;
    }
    createdAt = found.created_at;
    existingAgent = found.agent ? (JSON.parse(found.agent) as AgentSide) : null;
  }
  if (target === null && input.coordinator === true) {
    const existing = await store.db
      .prepare(
        "SELECT id, agent, created_at FROM active_chats WHERE app = ? AND login = ? AND kind = 'agent' AND is_coordinator = 1" +
          " ORDER BY created_at DESC LIMIT 1",
      )
      .bind(store.app, store.login)
      .first<{ id: string; agent: string | null; created_at: number }>();
    const coordinatorAgent = existing?.agent ? (JSON.parse(existing.agent) as AgentSide) : null;
    if (existing && !coordinatorAgent?.ended) {
      target = existing.id;
      createdAt = existing.created_at;
      existingAgent = coordinatorAgent;
    }
  }
  const videos = await readyUploads(store, input.videos ?? []);
  if (videos === null) {
    throw new Error("a video is not the sender's ready upload");
  }
  const id = target ?? (clientRef ? await chatIdOfRef(store, clientRef) : newId("fb"));
  const message = newId("m");
  const keys = input.images.map((_, index) => imageKey(store.prefix, id, message, index));
  await Promise.all(input.images.map((image, index) => store.bucket.put(keys[index], JSON.stringify(image))));
  const writes: D1PreparedStatement[] = [];
  if (target === null) {
    const isCoordinator = input.coordinator === true ? 1 : 0;
    const title =
      input.coordinator === true
        ? "Coordinator"
        : titleOf(input.text, !input.images.length && videos.length ? "Video" : "Screenshot");
    writes.push(
      store.db
        .prepare(
          "INSERT INTO chats (id, app, login, kind, title, title_set_by, created_at, sender_name, is_coordinator," +
            " preferred_agent, preferred_model) VALUES (?, ?, ?, 'agent', ?, ?, ?, ?, ?, ?, ?)",
        )
        .bind(
          id,
          store.app,
          store.login,
          title,
          // The coordinator's chat is named for what it is; any other chat waits for its first title.
          (isCoordinator ? "agent" : "unset") satisfies TitleOwner,
          now,
          store.name ?? null,
          isCoordinator,
          input.preferredAgent ?? null,
          input.preferredModel ?? null,
        ),
    );
  } else {
    const hasPreferenceUpdate = input.preferredAgent !== undefined || input.preferredModel !== undefined;
    if (store.name && hasPreferenceUpdate) {
      writes.push(
        store.db
          .prepare("UPDATE chats SET sender_name = ?, preferred_agent = ?, preferred_model = ? WHERE id = ?")
          .bind(store.name, input.preferredAgent ?? null, input.preferredModel ?? null, id),
      );
    } else if (hasPreferenceUpdate) {
      writes.push(
        store.db
          .prepare("UPDATE chats SET preferred_agent = ?, preferred_model = ? WHERE id = ?")
          .bind(input.preferredAgent ?? null, input.preferredModel ?? null, id),
      );
    } else if (store.name) {
      writes.push(store.db.prepare("UPDATE chats SET sender_name = ? WHERE id = ?").bind(store.name, id));
    }
    if (existingAgent?.asks) {
      const { asks: _cleared, ...withoutAsks } = existingAgent;
      writes.push(
        store.db
          .prepare("UPDATE chats SET agent = ? WHERE id = ? AND app = ? AND login = ? AND kind = 'agent'")
          .bind(JSON.stringify(withoutAsks), id, store.app, store.login),
      );
    }
  }
  writes.push(bump(store.db, id));
  writes.push(
    store.db
      .prepare(
        "INSERT INTO messages (id, chat, at, text, build, images, first, status, seq, client_ref, preferred_agent, preferred_model)" +
          ` VALUES (?, ${writableChatId}, ?, ?, ?, ?, ?, 'pending', (SELECT seq FROM chats WHERE id = ?), ?, ?, ?)`,
      )
      .bind(
        message,
        id,
        createdAt,
        now,
        input.text,
        input.build,
        input.images.length + videos.length,
        target === null ? 1 : 0,
        id,
        clientRef,
        input.preferredAgent ?? null,
        input.preferredModel ?? null,
      ),
  );
  input.images.forEach((image, index) =>
    writes.push(
      store.db
        .prepare("INSERT INTO images (message, idx, r2_key, media_type) VALUES (?, ?, ?, ?)")
        .bind(message, index, keys[index], image.media_type),
    ),
  );
  videos.forEach((video, index) =>
    writes.push(
      store.db
        .prepare("INSERT INTO images (message, idx, r2_key, media_type, size, duration_ms) VALUES (?, ?, ?, ?, ?, ?)")
        .bind(message, input.images.length + index, video.r2_key, video.media_type, video.size, video.duration_ms),
      store.db
        .prepare("UPDATE uploads SET message = ? WHERE id = ? AND app = ? AND login = ? AND message IS NULL")
        .bind(message, video.id, store.app, store.login),
    ),
  );
  await recordMessage(store, writes, message, keys);
  return { chat: id, message };
}

/**
 * The person's change to a message the runner has not claimed: new words, or taking it back (`removed`). False when it
 * is not theirs, not there, or no longer `pending`.
 */
export async function changePending(
  store: FeedbackStore,
  chat: string,
  message: string,
  change: { text: string } | "remove",
): Promise<boolean> {
  if (!MESSAGE_ID.test(message) || !(await chatRow(store, chat))) {
    return false;
  }
  const [, changed] = await store.db.batch([
    bump(store.db, chat, { message, status: "pending" }),
    change === "remove"
      ? store.db
          .prepare(
            "UPDATE messages SET status = 'removed', seq = (SELECT seq FROM chats WHERE id = ?)" +
              " WHERE id = ? AND chat = ? AND status = 'pending'",
          )
          .bind(chat, message, chat)
      : store.db
          .prepare(
            "UPDATE messages SET text = ?, seq = (SELECT seq FROM chats WHERE id = ?)" +
              " WHERE id = ? AND chat = ? AND status = 'pending'",
          )
          .bind(change.text, chat, message, chat),
  ]);
  return changed.meta.changes === 1;
}

// --- Videos ----------------------------------------------------------------------------------------------------------

/** An upload's ticket, as the live protocol's `_agentchatkit/upload` answers one: where to `PUT`, and the `uri`. */
export interface UploadTicket {
  uploadUrl: string;
  uri: string;
  headers: Record<string, string>;
}

interface UploadRow {
  id: string;
  media_type: string;
  size: number;
  put_at: number | null;
  r2_key: string;
  message: string | null;
}

/**
 * Room for one of the sender's videos (`POST /v2/feedback/uploads {name, mimeType, size}`): a ticket, or the status
 * that refuses it: `413` larger than 50 MB, `415` not MP4 or QuickTime, `429` too many not yet sent, `400` no size.
 * It deletes nothing: day-old uploads no message took go in the scheduled `sweepUploads`.
 */
export async function newUpload(
  store: FeedbackStore,
  body: unknown,
  now: number,
): Promise<UploadTicket | { status: 400 | 413 | 415 | 429; error: string }> {
  const { mimeType, size } = (body ?? {}) as { mimeType?: unknown; size?: unknown };
  if (typeof size !== "number" || !Number.isInteger(size) || size < 1) {
    return { status: 400, error: "An upload needs its size in bytes." };
  }
  if (size > MAX_VIDEO_BYTES) {
    return { status: 413, error: "A video can be at most 50 MB." };
  }
  const type = typeof mimeType === "string" ? mimeType.toLowerCase() : "";
  if (!(VIDEO_TYPES as readonly string[]).includes(type)) {
    return { status: 415, error: "Only MP4 and QuickTime videos can be sent." };
  }
  const open = await store.db
    .prepare("SELECT count(*) AS n FROM uploads WHERE app = ? AND login = ? AND message IS NULL AND created_at >= ?")
    .bind(store.app, store.login, now - UPLOAD_STALE_MS)
    .first<number>("n");
  if ((open ?? 0) >= MAX_OPEN_UPLOADS) {
    return { status: 429, error: "Too many videos waiting to be sent. Send or remove some first." };
  }
  const id = newId("up");
  await store.db
    .prepare("INSERT INTO uploads (id, app, login, media_type, size, created_at, r2_key) VALUES (?, ?, ?, ?, ?, ?, ?)")
    .bind(id, store.app, store.login, type, size, now, uploadKey(store.prefix, id))
    .run();
  return { uploadUrl: uploadPath(id), uri: uploadPath(id), headers: { "Content-Type": type } };
}

/** How many stale uploads one sweep deletes: R2 deletes up to 1,000 keys in one call. */
const SWEEP_BATCH = 1000;

/**
 * Every sender's uploads a day old that no message took, bytes and all: the Worker's cron trigger runs it
 * (deploy/wrangler.template.jsonc). Answers how many went; what is left goes at the next run.
 */
export async function sweepUploads(db: D1Database, bucket: R2Bucket, now: number): Promise<number> {
  // The rows first, in one statement that keeps any a message took meanwhile; then the bytes of those it deleted.
  const { results: gone } = await db
    .prepare(
      "DELETE FROM uploads WHERE id IN" +
        " (SELECT id FROM uploads WHERE message IS NULL AND created_at < ?1 LIMIT ?2)" +
        " AND message IS NULL RETURNING r2_key",
    )
    .bind(now - UPLOAD_STALE_MS, SWEEP_BATCH)
    .all<{ r2_key: string }>();
  if (gone.length) {
    await bucket.delete(gone.map((row) => row.r2_key));
  }
  return gone.length;
}

/**
 * An upload's bytes (`PUT /v2/feedback/uploads/{id}`), kept raw in R2 with their type. Again is fine until a message
 * takes it. `404`: not the sender's upload, or no such one; `409`: a message has it; `413`: more bytes than it asked
 * room for; `400`: no bytes.
 */
export async function putUpload(
  store: FeedbackStore,
  upload: string,
  bytes: ArrayBuffer,
  now: number,
): Promise<200 | 400 | 404 | 409 | 413> {
  const row = UPLOAD_ID.test(upload)
    ? await store.db
        .prepare(
          "SELECT id, media_type, size, put_at, r2_key, message FROM uploads WHERE id = ? AND app = ? AND login = ?",
        )
        .bind(upload, store.app, store.login)
        .first<UploadRow>()
    : null;
  if (!row) {
    return 404;
  }
  if (row.message !== null) {
    return 409;
  }
  if (!bytes.byteLength) {
    return 400;
  }
  if (bytes.byteLength > row.size) {
    return 413;
  }
  await store.bucket.put(row.r2_key, bytes, { httpMetadata: { contentType: row.media_type } });
  await store.db
    .prepare("UPDATE uploads SET put_at = ?, size = ? WHERE id = ? AND message IS NULL")
    .bind(now, bytes.byteLength, row.id)
    .run();
  return 200;
}

/** The declared size of one of the sender's uploads still open for its bytes; null for any other. */
export async function uploadRoom(store: FeedbackStore, upload: string): Promise<number | null> {
  if (!UPLOAD_ID.test(upload)) {
    return null;
  }
  return store.db
    .prepare("SELECT size FROM uploads WHERE id = ? AND app = ? AND login = ? AND message IS NULL")
    .bind(upload, store.app, store.login)
    .first<number>("size");
}

/** Each video's upload, when every one is the sender's, put, and taken by no message; null otherwise. */
async function readyUploads(
  store: FeedbackStore,
  videos: FeedbackVideo[],
): Promise<Array<UploadRow & { duration_ms: number | null }> | null> {
  const rows: Array<UploadRow & { duration_ms: number | null }> = [];
  for (const video of videos) {
    const row = await store.db
      .prepare(
        "SELECT id, media_type, size, put_at, r2_key, message FROM uploads" +
          " WHERE id = ? AND app = ? AND login = ? AND put_at IS NOT NULL AND message IS NULL",
      )
      .bind(video.upload, store.app, store.login)
      .first<UploadRow>();
    if (!row) {
      return null;
    }
    rows.push({ ...row, duration_ms: video.duration_ms });
  }
  return rows;
}

/** Whether a message may carry these videos: each the sender's upload, put, and not on another message. */
export async function videosReady(store: FeedbackStore, input: FeedbackInput): Promise<boolean> {
  return (await readyUploads(store, input.videos ?? [])) !== null;
}

// --- The runner ------------------------------------------------------------------------------------------------------

/** The runner's beat: it is alive, and whether its Mac's Orca answers. */
export async function runnerBeat(
  db: D1Database,
  orca: boolean,
  now: number,
  detail: string | null = null,
): Promise<void> {
  await db
    .prepare(
      "INSERT INTO runner_beat (id, at, orca, detail) VALUES (1, ?, ?, ?)" +
        " ON CONFLICT (id) DO UPDATE SET at = excluded.at, orca = excluded.orca, detail = excluded.detail",
    )
    .bind(now, orca ? 1 : 0, orca ? null : (detail?.slice(0, 200) ?? null))
    .run();
}

/** A poll for one sender: the runner is alive (and whether its Mac answers), and the messages it has not taken. */
export async function runnerPoll(
  store: FeedbackStore,
  orca: boolean,
  now: number,
  detail: string | null = null,
): Promise<RunnerWork[]> {
  await runnerBeat(store.db, orca, now, detail);
  return pendingWork(store, now);
}

export async function pendingWork(store: FeedbackStore, now = Date.now()): Promise<RunnerWork[]> {
  const { results } = await store.db
    .prepare(
      "SELECT m.chat AS chat, m.id AS message, m.first AS first, m.at AS at, c.sender_name AS name," +
        " c.is_coordinator AS is_coordinator," +
        " coalesce(m.preferred_agent, c.preferred_agent) AS preferred_agent," +
        " coalesce(m.preferred_model, c.preferred_model) AS preferred_model" +
        " FROM messages m JOIN active_chats c ON c.id = m.chat" +
        ` WHERE ${CLAIMABLE} AND c.app = ?2 AND c.login = ?3 AND c.kind = 'agent' ORDER BY m.at, m.id`,
    )
    .bind(now, store.app, store.login)
    .all<{
      chat: string;
      message: string;
      first: number;
      at: number;
      name: string | null;
      is_coordinator: number;
      preferred_agent: string | null;
      preferred_model: string | null;
    }>();
  return results.map((row) => ({
    chat: row.chat,
    message: row.message,
    first: row.first === 1,
    at: row.at,
    name: row.name,
    ...(row.is_coordinator === 1 ? { coordinator: true as const } : {}),
    ...(row.preferred_agent ? { preferred_agent: row.preferred_agent } : {}),
    ...(row.preferred_model ? { preferred_model: row.preferred_model } : {}),
  }));
}

async function findMessage(store: FeedbackStore, chat: string, id: string): Promise<StoredMessage | null> {
  if (!MESSAGE_ID.test(id) || !(await chatRow(store, chat))) {
    return null;
  }
  const row = await store.db
    .prepare(
      "SELECT id, at, text, build, images, first, status, claimed_at, detail, preferred_agent, preferred_model" +
        " FROM messages WHERE id = ? AND chat = ?",
    )
    .bind(id, chat)
    .first<MessageRow>();
  return row ? stored(row) : null;
}

/** A video on a claimed message: the runner fetches its bytes with `POST /runner/media` and its `index`. */
export interface ClaimedVideo {
  index: number;
  media_type: string;
  size: number | null;
  duration_ms: number | null;
}

export type ClaimAnswer =
  | {
      ok: true;
      text: string;
      build: string | null;
      first: boolean;
      images: FeedbackImage[];
      videos: ClaimedVideo[];
      title: string;
      coordinator?: true;
      preferred_agent?: string;
      preferred_model?: string;
    }
  | { ok: false; status: 404 | 409 };

/**
 * Pending → delivering, once: a second claim, or one racing it, is refused, unless the first claim's lease ran out with
 * no result (CLAIM_LEASE_MS). Answers what the agent is to be told.
 */
export async function runnerClaim(store: FeedbackStore, chat: string, id: string, now: number): Promise<ClaimAnswer> {
  const found = await findMessage(store, chat, id);
  if (!found) {
    return { ok: false, status: 404 };
  }
  const [, claimed] = await store.db.batch([
    bump(store.db, chat, { message: id, status: "pending" }),
    store.db
      .prepare(
        "UPDATE messages AS m SET status = 'delivering', claimed_at = ?1, seq = (SELECT seq FROM chats WHERE id = ?2)" +
          ` WHERE m.id = ?3 AND m.chat = ?2 AND EXISTS (SELECT 1 FROM active_chats WHERE id = ?2) AND ${CLAIMABLE}`,
      )
      .bind(now, chat, id),
  ]);
  if (!claimed.meta.changes) {
    return { ok: false, status: 409 };
  }
  const { results } = await store.db
    .prepare("SELECT idx, r2_key, media_type, size, duration_ms FROM images WHERE message = ? ORDER BY idx")
    .bind(id)
    .all<{ idx: number; r2_key: string; media_type: string; size: number | null; duration_ms: number | null }>();
  // The pictures inline, as before; a video's bytes are too many for JSON, so it is only named.
  const pictures = results.filter((row) => !isVideo(row.media_type));
  const images = await Promise.all(
    pictures.map(async ({ r2_key }) => (await (await store.bucket.get(r2_key))?.json<FeedbackImage>()) ?? undefined),
  );
  const info = await chatRow(store, chat);
  if (!info) {
    return { ok: false, status: 404 };
  }
  const title = info.title;
  const preferredAgent = found.preferredAgent ?? info?.preferred_agent ?? null;
  const preferredModel = found.preferredModel ?? info?.preferred_model ?? null;
  return {
    ok: true,
    text: found.text,
    build: found.build,
    first: found.first,
    images: images.filter((image) => image !== undefined),
    videos: results
      .filter((row) => isVideo(row.media_type))
      .map((row) => ({ index: row.idx, media_type: row.media_type, size: row.size, duration_ms: row.duration_ms })),
    title,
    ...(info?.is_coordinator === 1 ? { coordinator: true as const } : {}),
    ...(preferredAgent ? { preferred_agent: preferredAgent } : {}),
    ...(preferredModel ? { preferred_model: preferredModel } : {}),
  };
}

/** Delivering → delivered or failed. */
export async function runnerResult(
  store: FeedbackStore,
  chat: string,
  id: string,
  delivered: boolean,
  detail: string | null,
): Promise<404 | 409 | 200> {
  // A claim made before deletion still needs its receipt or undo can deliver the same work twice.
  const receipt = await store.db
    .prepare(
      "SELECT 1 FROM messages m JOIN chats c ON c.id = m.chat" +
        " WHERE m.id = ? AND m.chat = ? AND c.app = ? AND c.login = ? AND c.kind = 'agent'",
    )
    .bind(id, chat, store.app, store.login)
    .first();
  if (!receipt) {
    return 404;
  }
  const [, done] = await store.db.batch([
    bump(store.db, chat, { message: id, status: "delivering" }),
    store.db
      .prepare(
        "UPDATE messages SET status = ?, detail = ?, seq = (SELECT seq FROM chats WHERE id = ?)" +
          " WHERE id = ? AND chat = ? AND status = 'delivering'",
      )
      .bind(delivered ? "delivered" : "failed", delivered ? null : detail, chat, id, chat),
  ]);
  return done.meta.changes ? 200 : 409;
}

/**
 * An optional concise description/title from the runner (`POST /runner/agent`): accepts `title` (or `summary` as an
 * alias when `title` is omitted). Returns `undefined` when omitted or null, normalized single-line text up to 140
 * characters when valid, or `null` when invalid.
 */
export function parseAgentTitle(body: unknown): string | undefined | null {
  const { title, summary } = (body ?? {}) as Record<string, unknown>;
  const raw = title !== undefined ? title : summary;
  if (raw === undefined || raw === null) {
    return undefined;
  }
  if (typeof raw !== "string") {
    return null;
  }
  const normalized = raw.replace(/\s+/g, " ").trim();
  return normalized.length > 0 && normalized.length <= 140 ? normalized : null;
}

/**
 * An optional Feature Area tag from the runner (`POST /runner/agent`): accepts `area`. Returns `undefined` when
 * omitted or null, normalized single-line text up to 40 characters when valid, or `null` when invalid.
 */
export function parseAgentArea(body: unknown): string | undefined | null {
  const { area } = (body ?? {}) as Record<string, unknown>;
  if (area === undefined || area === null) {
    return undefined;
  }
  if (typeof area !== "string") {
    return null;
  }
  return normalizeArea(area);
}

/**
 * Optional builder attribution (`builder_agent` / `builder_model`) from the runner (`POST /runner/agent`).
 * Returns `null` when a supplied value is non-string or exceeds length bounds.
 */
export function parseAgentBuilder(body: unknown): { agent?: string; model?: string } | null {
  const { builder_agent: rawAgent, builder_model: rawModel } = (body ?? {}) as Record<string, unknown>;
  let agent: string | undefined;
  let model: string | undefined;
  if (rawAgent !== undefined && rawAgent !== null && rawAgent !== "") {
    const parsed = normalizeBuilderAgent(rawAgent);
    if (!parsed) {
      return null;
    }
    agent = parsed;
  }
  if (rawModel !== undefined && rawModel !== null && rawModel !== "") {
    const parsed = normalizeBuilderModel(rawModel);
    if (!parsed) {
      return null;
    }
    model = parsed;
  }
  return { ...(agent ? { agent } : {}), ...(model ? { model } : {}) };
}

/** The runner's look at the agent: its messages so far, whether it is working, and where it runs. */
export function parseAgentSide(body: unknown, now: number): AgentSide | null {
  const { messages, isWorking, activity, thread, shipped, ended, asks } = (body ?? {}) as Record<string, unknown>;
  const landed = shipped === undefined || shipped === null ? null : parseShipped(shipped);
  if (landed === undefined) {
    return null;
  }
  if (
    !Array.isArray(messages) ||
    messages.length > MAX_AGENT_MESSAGES ||
    typeof isWorking !== "boolean" ||
    (ended !== undefined && typeof ended !== "boolean") ||
    (asks !== undefined && typeof asks !== "boolean") ||
    (activity !== null && (typeof activity !== "string" || activity.length > 80))
  ) {
    return null;
  }
  const parsed: AgentSide["messages"] = [];
  for (const item of messages) {
    const { id, text, at } = (item ?? {}) as Record<string, unknown>;
    if (
      typeof id !== "string" ||
      id.length < 1 ||
      id.length > 200 ||
      typeof text !== "string" ||
      text.length > MAX_AGENT_TEXT ||
      (at !== null && (typeof at !== "string" || Number.isNaN(Date.parse(at))))
    ) {
      return null;
    }
    parsed.push({ id, text, at: at as string | null });
  }
  const place = thread as { host?: unknown; id?: unknown } | null | undefined;
  const where =
    place &&
    typeof place.host === "string" &&
    typeof place.id === "string" &&
    place.host.length <= 100 &&
    place.id.length <= 200
      ? { host: place.host, id: place.id }
      : null;
  return {
    messages: parsed,
    isWorking,
    activity: activity as string | null,
    thread: where,
    updatedAt: now,
    ...(landed ? { shipped: landed } : {}),
    ...(ended === true ? { ended: true as const } : {}),
    ...(asks === true ? { asks: true as const } : {}),
  };
}

export const isVideo = (mediaType: string) => mediaType.startsWith("video/");

/**
 * One of the sender's screenshots or videos: its bytes and type; null when the chat, message or attachment is not
 * theirs. A video comes as R2 streams it, never through base64.
 */
export async function messageImage(
  store: FeedbackStore,
  chat: string,
  message: string,
  index: number,
): Promise<{ bytes: Uint8Array | ReadableStream | string; mediaType: string; size?: number } | null> {
  if (!MESSAGE_ID.test(message) || !Number.isInteger(index) || index < 0 || !(await chatRow(store, chat))) {
    return null;
  }
  const row = await store.db
    .prepare(
      "SELECT i.r2_key AS r2_key, i.media_type AS media_type FROM images i JOIN messages m ON m.id = i.message" +
        " WHERE i.message = ? AND m.chat = ? AND i.idx = ?",
    )
    .bind(message, chat, index)
    .first<{ r2_key: string; media_type: string }>();
  const object = row ? await store.bucket.get(row.r2_key) : null;
  if (!row || !object) {
    return null;
  }
  if (isVideo(row.media_type)) {
    return { bytes: object.body, mediaType: row.media_type, size: object.size };
  }
  const image = await object.json<FeedbackImage>();
  return { bytes: Uint8Array.from(atob(image.data), (char) => char.charCodeAt(0)), mediaType: image.media_type };
}

/** A chat's title and who set it, area, creation time, and agent side as it stands, before the runner replaces the side. */
export async function chatSide(
  store: FeedbackStore,
  chat: string,
): Promise<{
  title: string;
  titleSetBy: TitleOwner;
  area: string | null;
  createdAt: number;
  agent: AgentSide | null;
} | null> {
  const row = await chatRow(store, chat);
  return row
    ? {
        title: row.title,
        titleSetBy: titleOwnerOf(row.title_set_by),
        area: row.area ?? null,
        createdAt: Number(row.created_at) || 0,
        agent: row.agent ? (JSON.parse(row.agent) as AgentSide) : null,
      }
    : null;
}

export async function runnerAgent(
  store: FeedbackStore,
  chat: string,
  agent: AgentSide,
  title?: string,
  area?: string,
  builder?: { agent?: string; model?: string },
  appRepo?: string | null,
  titleWrite: Exclude<TitleWrite, "user_rename"> = "agent_set",
  followupActivity = false,
): Promise<404 | 409 | 200> {
  const before = await chatSide(store, chat);
  if (!before) {
    return 404;
  }
  // Patch only activity at write time. A concurrent release can change the parent's shipped commits
  // between the read above and this statement.
  if (followupActivity) {
    const changed = before.agent?.isWorking !== agent.isWorking || before.agent?.activity !== agent.activity;
    const result = await store.db
      .prepare(
        "UPDATE chats SET agent = json_set(COALESCE(agent, ?), '$.isWorking', json(?), '$.activity', ?, '$.updatedAt', ?)," +
          " seq = seq + ? WHERE id = ? AND app = ? AND login = ? AND kind = 'agent' AND deleted_at IS NULL",
      )
      .bind(
        JSON.stringify({ messages: [], thread: null }),
        JSON.stringify(agent.isWorking),
        agent.activity,
        agent.updatedAt,
        changed ? 1 : 0,
        chat,
        store.app,
        store.login,
      )
      .run();
    return result.meta.changes ? 200 : 404;
  }
  // A reply resolves full SHAs, while a follow-up may have reported an abbreviated one.
  // Refuse the entire reply before either the agent snapshot or the parent release changes.
  const shippedChanged = JSON.stringify(before.agent?.shipped ?? null) !== JSON.stringify(agent.shipped ?? null);
  const priorCommits = before.agent?.shipped?.commits ?? [];
  const newlyShipped = agent.shipped?.commits.filter(
    (commit) => !priorCommits.some((prior) => prior.sha === commit.sha && prior.release?.tag === commit.release?.tag),
  );
  if (newlyShipped?.length) {
    const conflict = await store.db
      .prepare(
        "SELECT ce.chat_id FROM changelog_entries ce JOIN json_each(?) commit_sha" +
          " ON substr(commit_sha.value, 1, length(ce.verified_sha)) = lower(ce.verified_sha)" +
          " WHERE ce.chat_id GLOB ? AND length(ce.verified_sha) >= 7 LIMIT 1",
      )
      .bind(JSON.stringify(newlyShipped.map((commit) => commit.sha)), chat + "[-_]*")
      .first();
    if (conflict) return 409;
  }
  // A title the table refuses (a second `--title`, or any agent's over the sender's own name) changes nothing.
  const named =
    title === undefined
      ? { title: before.title, owner: before.titleSetBy, accepted: false }
      : applyTitleWrite({ title: before.title, owner: before.titleSetBy }, titleWrite, title);
  const { results } = await store.db
    .prepare("SELECT id, text, at FROM agent_messages WHERE chat = ?")
    .bind(chat)
    .all<{ id: string; text: string; at: string | null }>();
  const held = new Map(results.map((row) => [row.id, row]));
  // Each new or changed message takes its own seq; the chat's state takes the last, when anything moved.
  const changed = agent.messages.filter((one) => {
    const known = held.get(one.id);
    return !known || known.text !== one.text || known.at !== one.at;
  });
  const was = before.agent;
  const stateMoved =
    !was ||
    was.isWorking !== agent.isWorking ||
    was.activity !== agent.activity ||
    (was.asks ?? false) !== (agent.asks ?? false) ||
    was.thread?.host !== agent.thread?.host ||
    was.thread?.id !== agent.thread?.id ||
    shippedChanged ||
    named.title !== before.title ||
    (area !== undefined && area !== before.area);
  const steps = changed.length + (changed.length || stateMoved ? 1 : 0);
  const writes: D1PreparedStatement[] = [];
  if (steps) {
    writes.push(store.db.prepare("UPDATE chats SET seq = seq + ? WHERE id = ?").bind(steps, chat));
    changed.forEach((one, index) =>
      writes.push(
        store.db
          .prepare(
            "INSERT INTO agent_messages (chat, id, seq, text, at) VALUES (?, ?, (SELECT seq FROM chats WHERE id = ?) - ?, ?, ?)" +
              " ON CONFLICT (chat, id) DO UPDATE SET seq = excluded.seq, text = excluded.text, at = excluded.at",
          )
          .bind(chat, one.id, chat, steps - 1 - index, one.text, one.at),
      ),
    );
  }
  const nextTitle = named.title;
  const nextArea = area !== undefined ? area : before.area;
  writes.push(
    store.db
      .prepare(
        "UPDATE chats SET agent = ?, thread_host = ?, thread_id = ?, title = ?, title_set_by = ?, area = ?" +
          " WHERE id = ? AND app = ? AND login = ? AND kind = 'agent'",
      )
      .bind(
        JSON.stringify(agent),
        agent.thread?.host ?? null,
        agent.thread?.id ?? null,
        nextTitle,
        named.owner,
        nextArea,
        chat,
        store.app,
        store.login,
      ),
  );
  if (agent.shipped && agent.shipped.commits.length > 0) {
    writes.push(
      buildAutoChangelogUpsert(store.db, {
        chatId: chat,
        app: store.app,
        appRepo: appRepo ?? null,
        chatTitle: nextTitle,
        commits: agent.shipped.commits,
        area: nextArea,
        openedAt: before.createdAt || null,
        builderAgent: builder?.agent ?? null,
        builderModel: builder?.model ?? null,
        now: agent.updatedAt,
      }),
    );
  } else if (area !== undefined) {
    writes.push(store.db.prepare("UPDATE changelog_entries SET area = ? WHERE chat_id = ?").bind(area, chat));
  }
  await store.db.batch(writes);
  return 200;
}

/**
 * The sender renames one of their own agent chats (`PATCH /feedback/{id} {title}`). The sender's name always wins and
 * is never overwritten by an agent's title (worker/src/title-owner.ts). Answers 404 when the chat is not theirs, 400
 * for a title that is not one, else 200; the chat moves on so every list shows the new name.
 */
export async function renameChat(store: FeedbackStore, chat: string, body: unknown): Promise<400 | 404 | 200> {
  const title = parseAgentTitle(body);
  if (title === null || title === undefined || title === "") {
    return 400;
  }
  const before = await chatSide(store, chat);
  if (!before) {
    return 404;
  }
  const named = applyTitleWrite({ title: before.title, owner: before.titleSetBy }, "user_rename", title);
  if (!named.accepted) {
    return 400;
  }
  await store.db
    .prepare(
      "UPDATE chats SET seq = seq + 1, title = ?, title_set_by = ? WHERE id = ? AND app = ? AND login = ? AND kind = 'agent'",
    )
    .bind(named.title, named.owner, chat, store.app, store.login)
    .run();
  return 200;
}

/**
 * Moves the chat's change counter on by one, the seq the change it goes with takes. With `only`, it moves only while
 * that message still has that status, so a claim or result that loses its race moves nothing.
 */
function bump(db: D1Database, chat: string, only?: { message: string; status: MessageStatus }): D1PreparedStatement {
  return only
    ? db
        .prepare(
          "UPDATE chats SET seq = seq + 1 WHERE id = ? AND EXISTS (SELECT 1 FROM messages WHERE id = ? AND chat = ? AND status = ?)",
        )
        .bind(chat, only.message, chat, only.status)
    : db.prepare("UPDATE chats SET seq = seq + 1 WHERE id = ?").bind(chat);
}
