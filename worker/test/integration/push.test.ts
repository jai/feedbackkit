import assert from "node:assert/strict";

import { test } from "node:test";

import { type FeatureKitEnv, serveFeatureKit } from "../../src/featurekit.ts";

import { addFeedback, parseFeedbackInput, senderStore } from "../../src/feedback.ts";

import { type ApnsKey } from "../../src/push.ts";

import { memoryBucket, memoryD1 } from "./d1.ts";

/** A throwaway P-256 key as a .p8, and its public half to check signatures with. */
async function teamKey(): Promise<{ key: ApnsKey; publicKey: CryptoKey }> {
  const pair = (await crypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, true, [
    "sign",
    "verify",
  ])) as CryptoKeyPair;
  const der = new Uint8Array((await crypto.subtle.exportKey("pkcs8", pair.privateKey)) as ArrayBuffer);
  const body = btoa(String.fromCharCode(...der)).replace(/(.{64})/g, "$1\n");
  return {
    key: {
      keyId: "KEY1234567",
      teamId: "TEAM123456",
      p8: `-----BEGIN PRIVATE KEY-----\n${body}\n-----END PRIVATE KEY-----\n`,
    },
    publicKey: pair.publicKey,
  };
}

test("the runner's claim, result and the agent's reply push to the sender's devices, and only theirs", async () => {
  const { key } = await teamKey();
  const db = memoryD1();
  const e: FeatureKitEnv = {
    FEEDBACK: memoryBucket(),
    DB: db,
    CALLER_TOKEN: "caller",
    RUNNER_TOKEN: "runner",
    APPS: JSON.stringify({ pager: { repo: "acme/pager", owners: ["octocat", "hubot"], topic: "com.example.pager" } }),
    APNS_KEY_ID: key.keyId,
    APNS_TEAM_ID: key.teamId,
    APNS_KEY_P8: key.p8,
  };
  db.sqlite.exec(
    "INSERT INTO devices VALUES ('aa', 'pager', 'octocat', 'production', 0), ('bb', 'pager', 'hubot', 'production', 0)",
  );
  const chat = (await addFeedback(
    senderStore(db, e.FEEDBACK, "pager", "octocat"),
    null,
    parseFeedbackInput({ text: "Bigger clock" })!,
    Date.now(),
  ))!;
  const pushes: Array<{
    device: string;
    type: string | null;
    body: { aps: Record<string, unknown>; feedbackkit: Record<string, unknown> };
  }> = [];
  const real = globalThis.fetch;
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    pushes.push({
      device: url.split("/").at(-1)!,
      type: new Headers(init.headers).get("apns-push-type"),
      body: JSON.parse(String(init.body)),
    });
    return new Response(null, { status: 200 });
  }) as typeof fetch;
  try {
    const runner = (kind: string, body: unknown) =>
      serveFeatureKit(
        new Request(`https://kit.example/runner/${kind}`, {
          method: "POST",
          headers: { Authorization: "Bearer runner" },
          body: JSON.stringify(body),
        }),
        e,
      );
    const { work } = (await (await runner("poll", { orca: true })).json()) as { work: Array<{ message: string }> };
    const whose = { app: "pager", login: "octocat", chat };
    await runner("claim", { ...whose, message: work[0].message });
    await runner("result", { ...whose, message: work[0].message, status: "delivered" });
    const thread = { host: "builder-01", id: "orca-codex:1" };
    await runner("agent", { ...whose, messages: [], isWorking: true, activity: null, thread });
    await runner("agent", {
      ...whose,
      messages: [{ id: "a1", text: "Done: bigger clock.", at: null }],
      isWorking: false,
      activity: null,
      thread,
    });
    await runner("agent", {
      ...whose,
      messages: [{ id: "a1", text: "Done: bigger clock.", at: null }],
      isWorking: false,
      activity: null,
      thread,
    });
    await runner("agent", {
      ...whose,
      messages: [
        { id: "a1", text: "Done: bigger clock.", at: null },
        { id: "a2", text: "Bigger on the widget too?", at: null },
      ],
      isWorking: false,
      activity: null,
      thread,
      asks: true,
    });
  } finally {
    globalThis.fetch = real;
  }
  assert.deepEqual(
    pushes.map(({ device, type, body }) => [device, type, body.feedbackkit.kind, body.feedbackkit.status ?? null]),
    [
      ["aa", "background", "status", "delivering"],
      ["aa", "background", "status", "delivered"],
      ["aa", "alert", "taken", null],
      ["aa", "alert", "reply", null],
      ["aa", "alert", "reply", null],
    ],
    "hubot's device gets nothing, and the resent side pushes nothing",
  );
  assert.deepEqual(pushes[3].body.aps.alert, { title: "Bigger clock", body: "Done: bigger clock." });
  assert.deepEqual(
    [pushes[4].body.aps.alert, pushes[4].body.aps["interruption-level"], pushes[4].body.feedbackkit.asks],
    [{ title: "Bigger clock", subtitle: "Needs you", body: "Bigger on the widget too?" }, "time-sensitive", true],
    "a question says so",
  );
});

test("a release that carries the fix pushes once: the chat's own, a follow-up's, and the app's with a kit's fix", async () => {
  const { key } = await teamKey();
  const db = memoryD1();
  const e: FeatureKitEnv = {
    FEEDBACK: memoryBucket(),
    DB: db,
    CALLER_TOKEN: "caller",
    RUNNER_TOKEN: "runner",
    APPS: JSON.stringify({ pager: { repo: "acme/pager", owners: ["octocat"], topic: "com.example.pager" } }),
    APNS_KEY_ID: key.keyId,
    APNS_TEAM_ID: key.teamId,
    APNS_KEY_P8: key.p8,
  };
  db.sqlite.exec("INSERT INTO devices VALUES ('aa', 'pager', 'octocat', 'production', 0)");
  const start = async (text: string) =>
    (await addFeedback(
      senderStore(db, e.FEEDBACK, "pager", "octocat"),
      null,
      parseFeedbackInput({ text })!,
      Date.now(),
    ))!;
  const [own, viaKit] = [await start("Bigger clock"), await start("Chips wrap")];
  const pushes: Array<{ aps: { alert?: unknown }; feedbackkit: unknown }> = [];
  const real = globalThis.fetch;
  globalThis.fetch = (async (_url: string, init: RequestInit) => {
    pushes.push(JSON.parse(String(init.body)));
    return new Response(null, { status: 200 });
  }) as typeof fetch;
  try {
    const runner = async (path: string, body: unknown) => {
      const answer = await serveFeatureKit(
        new Request(`https://kit.example/runner/${path}`, {
          method: "POST",
          headers: { Authorization: "Bearer runner" },
          body: JSON.stringify(body),
        }),
        e,
      );
      assert.equal(answer.status, 200, `${path}: ${await answer.text()}`);
    };
    const pushed = () => pushes.splice(0).map(({ aps, feedbackkit }) => [aps.alert, feedbackkit]);
    const fixed = (chat: string, title: string, release: string) => [
      [
        { title, body: `Fixed in ${release}.` },
        { chat, app: "pager", kind: "fixed" },
      ],
    ];
    const side = (chat: string, repo: string, tag: string | null) => ({
      app: "pager",
      login: "octocat",
      chat,
      messages: [],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: "a".repeat(40),
            title: "fix: it",
            at: "2026-12-29T07:00:00Z",
            url: `https://github.com/${repo}/commit/${"a".repeat(40)}`,
            ci: null,
            release: tag && {
              tag,
              name: tag,
              url: `https://github.com/${repo}/releases/tag/${tag}`,
              prerelease: false,
              published_at: "2026-12-29T08:00:00Z",
            },
          },
        ],
        prs: [],
      },
    });

    // As the runner's sync-releases sends it: the side it had, with the release found since.
    await runner("agent", side(own, "acme/pager", null));
    assert.deepEqual(pushed(), [], "on main only");
    await runner("agent", side(own, "acme/pager", "ios-v2.8.0"));
    await runner("agent", side(own, "acme/pager", "ios-v2.8.0"));
    assert.deepEqual(pushed(), fixed(own, "Bigger clock", "ios-v2.8.0"));

    const followup = { chat_id: `${own}_widget`, verified_sha: "b".repeat(40) };
    await runner("changelog/entry", { ...followup, headline: "Widget too", source_repo: "acme/pager" });
    assert.deepEqual(pushed(), []);
    await runner("changelog/entry", {
      chat_id: followup.chat_id,
      release_for_sha: followup.verified_sha,
      release_tag: "ios-v2.9.0",
      release_name: "Pager 2.9.0",
      release_url: "https://github.com/acme/pager/releases/tag/ios-v2.9.0",
      release_published_at: "2026-12-29T09:00:00Z",
    });
    assert.deepEqual(pushed(), fixed(own, "Bigger clock", "Pager 2.9.0"));

    await runner("agent", side(viaKit, "acme/kit", "v0.5.0"));
    const hop = { chat_id: viaKit, source_repo: "acme/kit", downstream_repo: "acme/pager" };
    await runner("changelog/entry", hop);
    assert.deepEqual(pushed(), [], "the app has not released the kit's fix");
    const arrived = {
      ...hop,
      downstream_release_tag: "ios-v2.9.0",
      downstream_release_url: "https://github.com/acme/pager/releases/tag/ios-v2.9.0",
      downstream_released_at: "2026-12-29T09:00:00Z",
    };
    await runner("changelog/entry", arrived);
    await runner("changelog/entry", arrived);
    assert.deepEqual(pushed(), fixed(viaKit, "Chips wrap", "ios-v2.9.0"));
  } finally {
    globalThis.fetch = real;
  }
});
