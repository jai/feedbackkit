/**
 * Pushes from FeedbackKit's Worker (docs/api.md#pushes), straight to APNs with the team's key: one key pushes to
 * every app of the team, each to its own bundle id (`topic` in `APPS`). A visible push when an agent takes a chat (its
 * coding thread is found), writes something new, or the app's release carries the fix; a silent one when a message's
 * delivery state changes. Only to the sender's own devices; a device APNs says is gone is forgotten.
 */
import type { Shipped } from "./shipped.ts";

export interface ApnsKey {
  keyId: string;
  teamId: string;
  /** The .p8's PEM text. */
  p8: string;
}

export interface Device {
  token: string;
  environment: "production" | "sandbox";
}

export interface Push {
  /** Visible: a title and body the phone shows. Silent: only the data, and the app refreshes. */
  alert: { title: string; subtitle?: string; body: string } | null;
  /** Under `feedbackkit` in the payload: the chat, the app and why. `asks`: the reply is a question for the sender. */
  data: { chat: string; app: string; kind: "taken" | "reply" | "fixed" | "status"; status?: string; asks?: true };
}

const HOSTS = { production: "https://api.push.apple.com", sandbox: "https://api.sandbox.push.apple.com" };
/** APNs takes a provider token for up to an hour; a new one every 50 minutes. */
const TOKEN_SECONDS = 50 * 60;
const BODY_MAX = 180;
/** What APNs answers for a device token that will never work again. */
const GONE = new Set(["BadDeviceToken", "Unregistered", "DeviceTokenNotForTopic"]);

let cached: { key: string; token: string; at: number } | null = null;

function base64url(bytes: Uint8Array): string {
  let text = "";
  for (const byte of bytes) {
    text += String.fromCharCode(byte);
  }
  return btoa(text).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

async function signingKey(p8: string): Promise<CryptoKey> {
  const body = p8.replace(/-----(BEGIN|END) PRIVATE KEY-----/g, "").replace(/\s+/g, "");
  const der = Uint8Array.from(atob(body), (char) => char.charCodeAt(0));
  return crypto.subtle.importKey("pkcs8", der, { name: "ECDSA", namedCurve: "P-256" }, false, ["sign"]);
}

/** The ES256 provider token APNs wants, kept for 50 minutes. */
export async function providerToken(key: ApnsKey, now: number): Promise<string> {
  const id = `${key.teamId}/${key.keyId}`;
  const seconds = Math.floor(now / 1000);
  if (cached && cached.key === id && seconds - cached.at < TOKEN_SECONDS) {
    return cached.token;
  }
  const encode = (value: unknown) => base64url(new TextEncoder().encode(JSON.stringify(value)));
  const unsigned = `${encode({ alg: "ES256", kid: key.keyId })}.${encode({ iss: key.teamId, iat: seconds })}`;
  const signature = await crypto.subtle.sign(
    { name: "ECDSA", hash: "SHA-256" },
    await signingKey(key.p8),
    new TextEncoder().encode(unsigned),
  );
  const token = `${unsigned}.${base64url(new Uint8Array(signature))}`;
  cached = { key: id, token, at: seconds };
  return token;
}

/** Under a question's title, as the list's row says it. */
export const ASKS_SUBTITLE = "Needs you";

/**
 * The APNs payload: an alert grouped by chat, or only `content-available`; the data under `feedbackkit`. A question is
 * time-sensitive, so it shows through a Focus that lets such notifications in (an app without the entitlement shows
 * it as an ordinary alert).
 */
export function payload(push: Push): Record<string, unknown> {
  const aps = push.alert
    ? {
        alert: push.alert,
        sound: "default",
        "thread-id": push.data.chat,
        "mutable-content": 1,
        ...(push.data.asks ? { "interruption-level": "time-sensitive" } : {}),
      }
    : { "content-available": 1 };
  return { aps, feedbackkit: push.data };
}

/**
 * What a later push of the chat replaces on the phone. A question has its own, so the progress reply after it does
 * not take it off the Lock Screen.
 */
export function collapseId(push: Push): string {
  return `${push.data.chat}-${push.data.asks ? "ask" : push.data.kind}`.slice(0, 64);
}

export function clip(text: string): string {
  const line = text.replace(/\s+/g, " ").trim();
  return line.length > BODY_MAX ? `${line.slice(0, BODY_MAX - 1)}…` : line;
}

/**
 * Sends one push to each device; answers the tokens APNs says are gone. A failure is logged, never thrown: a push is
 * a nudge, and the chat itself is in D1.
 */
export async function sendPush(
  key: ApnsKey,
  topic: string,
  devices: Device[],
  push: Push,
  now: number,
  fetcher: typeof fetch = fetch,
): Promise<string[]> {
  if (devices.length === 0) {
    return [];
  }
  let token: string;
  try {
    token = await providerToken(key, now);
  } catch (error) {
    console.error("apns key unusable", error);
    return [];
  }
  const body = JSON.stringify(payload(push));
  const gone: string[] = [];
  await Promise.all(
    devices.map(async (device) => {
      try {
        const response = await fetcher(`${HOSTS[device.environment]}/3/device/${device.token}`, {
          method: "POST",
          headers: {
            authorization: `bearer ${token}`,
            "apns-topic": topic,
            "apns-push-type": push.alert ? "alert" : "background",
            "apns-priority": push.alert ? "10" : "5",
            "apns-collapse-id": collapseId(push),
          },
          body,
        });
        if (!response.ok) {
          const reason = ((await response.json().catch(() => ({}))) as { reason?: string }).reason ?? "";
          if (response.status === 410 || GONE.has(reason)) {
            gone.push(device.token);
          }
          console.error(
            JSON.stringify({ event: "apns_refused", status: response.status, reason, kind: push.data.kind }),
          );
        }
      } catch (error) {
        console.error("apns unreachable", error);
      }
    }),
  );
  return gone;
}

/** Whether a GitHub link is on that repo. */
export function isOnRepo(url: string, repo: string): boolean {
  return url.toLowerCase().startsWith(`https://github.com/${repo}/`.toLowerCase());
}

/**
 * The release of the app that carries everything the chat shipped; null while any commit waits for one. A kit's own
 * release is not the app's: that fix reaches the sender with the app's next release (`fixedPush` from the changelog).
 */
function fixedIn(shipped: Shipped | null | undefined, repo: string): string | null {
  const releases = (shipped?.commits ?? []).map((commit) => commit.release);
  const own = releases.find((release) => release && isOnRepo(release.url, repo));
  return own && releases.every((release) => release !== null) ? own.name || own.tag : null;
}

/** Tells the sender that what they reported is fixed, with the agent's words when it wrote some at the same time. */
export function fixedPush(app: string, chat: string, title: string, release: string, words?: string): Push {
  const fixed = `Fixed in ${release}`;
  return {
    alert: words ? { title, subtitle: fixed, body: words } : { title, body: `${fixed}.` },
    data: { chat, app, kind: "fixed" },
  };
}

/**
 * What to tell the sender about a new agent side, against the one before. A release that now carries the whole fix says
 * so once, in one push with the agent's new words; a question keeps its own push beside it.
 */
export function agentPushes(
  sender: { app: string; repo: string },
  chat: string,
  title: string,
  before: (Parameters<typeof agentPush>[3] & { shipped?: Shipped | null }) | null,
  after: Parameters<typeof agentPush>[4] & { shipped?: Shipped | null },
): Push[] {
  const news = agentPush(sender.app, chat, title, before, after);
  const release = fixedIn(after.shipped, sender.repo);
  if (release === null || fixedIn(before?.shipped, sender.repo) !== null) {
    return news ? [news] : [];
  }
  const reply = news?.data.kind === "reply" ? news : null;
  return reply?.data.asks
    ? [fixedPush(sender.app, chat, title, release), reply]
    : [fixedPush(sender.app, chat, title, release, reply?.alert?.body)];
}

/**
 * The push for the agent's own news: taken, a new reply, or nothing. A reply the agent sent as a question (`asks`)
 * says "Needs you" under the chat's title.
 */
export function agentPush(
  app: string,
  chat: string,
  title: string,
  before: { messages: Array<{ id: string }>; thread: unknown } | null,
  after: { messages: Array<{ id: string; text: string }>; thread: unknown; asks?: boolean },
): Push | null {
  const seen = new Set((before?.messages ?? []).map((one) => one.id));
  const fresh = after.messages.filter((one) => !seen.has(one.id));
  if (fresh.length > 0) {
    const body = clip(fresh.at(-1)!.text);
    return after.asks
      ? { alert: { title, subtitle: ASKS_SUBTITLE, body }, data: { chat, app, kind: "reply", asks: true } }
      : { alert: { title, body }, data: { chat, app, kind: "reply" } };
  }
  if (!before?.thread && after.thread) {
    return { alert: { title, body: "An agent has taken this and is starting." }, data: { chat, app, kind: "taken" } };
  }
  return null;
}

/**
 * Whether APNs takes the team key, per host: a push to a made-up device answers `BadDeviceToken` when the key is good,
 * `InvalidProviderToken` or `ExpiredProviderToken` when it is not. Nothing reaches a device.
 */
export async function checkKey(key: ApnsKey, topic: string, now: number, fetcher: typeof fetch = fetch) {
  const token = await providerToken(key, now);
  const answers: Record<string, { status: number; reason: string | null }> = {};
  for (const [name, host] of Object.entries(HOSTS)) {
    const response = await fetcher(`${host}/3/device/${"0".repeat(64)}`, {
      method: "POST",
      headers: {
        authorization: `bearer ${token}`,
        "apns-topic": topic,
        "apns-push-type": "background",
        "apns-priority": "5",
      },
      body: JSON.stringify({ aps: { "content-available": 1 } }),
    });
    answers[name] = {
      status: response.status,
      reason: ((await response.json().catch(() => ({}))) as { reason?: string }).reason ?? null,
    };
  }
  return answers;
}
