import assert from "node:assert/strict";
import { test } from "node:test";
import { agentPush, agentPushes, type ApnsKey, collapseId, payload, providerToken, sendPush } from "../../src/push.ts";

/** A throwaway P-256 key as a .p8, and its public half to check signatures with. */
async function teamKey(keyId = "KEY1234567"): Promise<{ key: ApnsKey; publicKey: CryptoKey }> {
  const pair = (await crypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, true, [
    "sign",
    "verify",
  ])) as CryptoKeyPair;
  const der = new Uint8Array((await crypto.subtle.exportKey("pkcs8", pair.privateKey)) as ArrayBuffer);
  const body = btoa(String.fromCharCode(...der)).replace(/(.{64})/g, "$1\n");
  return {
    key: {
      keyId,
      teamId: "TEAM123456",
      p8: `-----BEGIN PRIVATE KEY-----\n${body}\n-----END PRIVATE KEY-----\n`,
    },
    publicKey: pair.publicKey,
  };
}

function fromBase64url(text: string): Uint8Array {
  const padded = text.replaceAll("-", "+").replaceAll("_", "/") + "=".repeat((4 - (text.length % 4)) % 4);
  return Uint8Array.from(atob(padded), (char) => char.charCodeAt(0));
}

test("the provider token is ES256 over the team and key, and APNs could check it", async () => {
  const { key, publicKey } = await teamKey();
  const token = await providerToken(key, Date.parse("2026-11-15T07:00:00Z"));
  const [header, claims, signature] = token.split(".");
  assert.deepEqual(JSON.parse(new TextDecoder().decode(fromBase64url(header))), { alg: "ES256", kid: "KEY1234567" });
  assert.deepEqual(JSON.parse(new TextDecoder().decode(fromBase64url(claims))), {
    iss: "TEAM123456",
    iat: Date.parse("2026-11-15T07:00:00Z") / 1000,
  });
  assert.equal(
    await crypto.subtle.verify(
      { name: "ECDSA", hash: "SHA-256" },
      publicKey,
      fromBase64url(signature),
      new TextEncoder().encode(`${header}.${claims}`),
    ),
    true,
  );
});

test("a push goes to each device's APNs host with the app's topic; a gone device is named", async () => {
  const { key } = await teamKey("PUSH123456");
  const sent: Array<{ url: string; headers: Headers; body: unknown }> = [];
  const fetcher = (async (url: string, init: RequestInit) => {
    sent.push({ url, headers: new Headers(init.headers), body: JSON.parse(String(init.body)) });
    return url.includes("dead")
      ? Response.json({ reason: "Unregistered" }, { status: 410 })
      : new Response(null, { status: 200 });
  }) as typeof fetch;
  const push = {
    alert: { title: "Bigger clock", body: "Done: the clock is 20% bigger." },
    data: { chat: "fb_1", app: "pager", kind: "reply" as const },
  };
  const gone = await sendPush(
    key,
    "com.example.pager",
    [
      { token: "aa", environment: "production" },
      { token: "dead", environment: "sandbox" },
    ],
    push,
    Date.parse("2026-11-15T07:00:00Z"),
    fetcher,
  );
  assert.deepEqual(gone, ["dead"]);
  assert.deepEqual(
    sent.map(({ url }) => url),
    ["https://api.push.apple.com/3/device/aa", "https://api.sandbox.push.apple.com/3/device/dead"],
  );
  assert.equal(sent[0].headers.get("apns-topic"), "com.example.pager");
  assert.equal(sent[0].headers.get("apns-push-type"), "alert");
  assert.match(sent[0].headers.get("authorization") ?? "", /^bearer [\w-]+\.[\w-]+\.[\w-]+$/);
  assert.deepEqual(sent[0].body, payload(push));
  assert.deepEqual(
    payload({ alert: null, data: { chat: "fb_1", app: "pager", kind: "status", status: "delivered" } }),
    {
      aps: { "content-available": 1 },
      feedbackkit: { chat: "fb_1", app: "pager", kind: "status", status: "delivered" },
    },
  );
});

test("an agent side is worth a push when it is the agent's first thread or has new words, and not a resend", () => {
  const thread = { host: "builder-01", id: "orca-codex:1" };
  assert.deepEqual(
    agentPush("pager", "fb_1", "Clock", { messages: [], thread: null }, { messages: [], thread })?.data.kind,
    "taken",
  );
  const reply = agentPush(
    "pager",
    "fb_1",
    "Clock",
    { messages: [{ id: "a" }], thread },
    {
      messages: [
        { id: "a", text: "On it" },
        { id: "b", text: "Done.\n\nThe clock is bigger." },
      ],
      thread,
    },
  );
  assert.deepEqual(reply, {
    alert: { title: "Clock", body: "Done. The clock is bigger." },
    data: { chat: "fb_1", app: "pager", kind: "reply" },
  });
  assert.equal(
    agentPush(
      "pager",
      "fb_1",
      "Clock",
      { messages: [{ id: "a" }], thread },
      { messages: [{ id: "a", text: "On it" }], thread },
    ),
    null,
  );
});

test("a reply the agent sent as a question says Needs you, is time-sensitive and is not replaced by a later reply", () => {
  const before = { messages: [{ id: "a" }], thread: null };
  const messages = [
    { id: "a", text: "On it" },
    { id: "b", text: "Which clock: the Lock Screen's or the widget's?" },
  ];
  const question = agentPush("pager", "fb_1", "Clock", before, { messages, thread: null, asks: true })!;
  assert.deepEqual(question, {
    alert: { title: "Clock", subtitle: "Needs you", body: "Which clock: the Lock Screen's or the widget's?" },
    data: { chat: "fb_1", app: "pager", kind: "reply", asks: true },
  });
  assert.deepEqual(payload(question), {
    aps: {
      alert: question.alert,
      sound: "default",
      "thread-id": "fb_1",
      "mutable-content": 1,
      "interruption-level": "time-sensitive",
    },
    feedbackkit: { chat: "fb_1", app: "pager", kind: "reply", asks: true },
  });
  const progress = agentPush("pager", "fb_1", "Clock", before, { messages, thread: null })!;
  assert.deepEqual(progress.alert, { title: "Clock", body: "Which clock: the Lock Screen's or the widget's?" });
  assert.equal("interruption-level" in (payload(progress).aps as object), false);
  assert.equal(collapseId(question), "fb_1-ask");
  assert.equal(collapseId(progress), "fb_1-reply");
});

/** A commit the chat shipped, in the release `tag` of `repo`, or in none yet. */
function commit(sha: string, repo: string, tag: string | null, name = "") {
  return {
    sha: sha.repeat(40),
    title: "fix: bigger clock",
    at: null,
    url: `https://github.com/${repo}/commit/${sha.repeat(40)}`,
    ci: null,
    release: tag ? { tag, name, url: `https://github.com/${repo}/releases/tag/${tag}`, prerelease: false } : null,
  };
}

test("the app's release that carries the whole fix is told once, and a kit's own release is not it", () => {
  const thread = { host: "builder-01", id: "orca-codex:1" };
  const side = (...commits: Array<ReturnType<typeof commit>>) => ({
    messages: [{ id: "a", text: "On main." }],
    thread,
    shipped: { commits, prs: [] },
  });
  const pushes = (before: ReturnType<typeof side> | null, after: ReturnType<typeof side> & { asks?: boolean }) =>
    agentPushes({ app: "pager", repo: "acme/pager" }, "fb_1", "Clock", before, after);
  const onMain = side(commit("a", "acme/pager", null));
  const released = side(commit("a", "Acme/Pager", "ios-v2.8.0", "Pager 2.8.0"));
  const fixed = { chat: "fb_1", app: "pager", kind: "fixed" as const };

  assert.deepEqual(pushes(onMain, released), [
    { alert: { title: "Clock", body: "Fixed in Pager 2.8.0." }, data: fixed },
  ]);
  assert.equal(collapseId(pushes(onMain, released)[0]), "fb_1-fixed", "a later reply does not replace it");
  assert.deepEqual(pushes(released, released), [], "a resend");
  assert.deepEqual(pushes(side(), onMain), [], "on main, in no release");
  assert.deepEqual(
    pushes(onMain, side(commit("b", "acme/pager", null), commit("a", "acme/pager", "ios-v2.8.0"))),
    [],
    "half of it waits for a release",
  );
  const kit = side(commit("c", "acme/kit", "v0.5.0"));
  assert.deepEqual(pushes(side(commit("c", "acme/kit", null)), kit), [], "the app does not have the kit's release yet");

  const words = [...released.messages, { id: "b", text: "The clock is bigger." }];
  assert.deepEqual(pushes(onMain, { ...released, messages: words }), [
    { alert: { title: "Clock", subtitle: "Fixed in Pager 2.8.0", body: "The clock is bigger." }, data: fixed },
  ]);
  assert.deepEqual(
    pushes(onMain, { ...released, messages: words, asks: true }).map(({ data }) => [data.kind, data.asks ?? false]),
    [
      ["fixed", false],
      ["reply", true],
    ],
    "a question keeps its own push",
  );
});
