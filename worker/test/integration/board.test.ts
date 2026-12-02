import assert from "node:assert/strict";
import { test } from "node:test";
import { type FeatureKitEnv, serveFeatureKit } from "../../src/featurekit.ts";
import { memoryBucket, memoryD1 } from "./d1.ts";

const APPS = JSON.stringify({
  notes: { repo: "acme/notes", owners: ["octocat"], builders: ["hubot"], issues: true },
  pager: { repo: "acme/pager", owners: ["octocat"] },
  echoapp: { repo: "acme/notes", owners: ["bot"], echo: true },
});

const SHA_MAIN = "1".repeat(40);
const SHA_REL = "2".repeat(40);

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

function fromApp(e: FeatureKitEnv, path: string, login: string, body?: unknown, app = "notes") {
  return serveFeatureKit(
    new Request(`https://kit.example${path}`, {
      method: body === undefined ? "GET" : "POST",
      headers: { Authorization: "Bearer caller", "X-FeedbackKit-App": app, "X-FeedbackKit-Login": login },
      body: body === undefined ? undefined : JSON.stringify(body),
    }),
    e,
  );
}

function fromRunner(e: FeatureKitEnv, kind: string, body: unknown) {
  return serveFeatureKit(
    new Request(`https://kit.example/runner/${kind}`, {
      method: "POST",
      headers: { Authorization: "Bearer runner" },
      body: JSON.stringify(body),
    }),
    e,
  );
}

async function claimAndDeliver(e: FeatureKitEnv, app: string, login: string, chatId: string) {
  const poll = await (await fromRunner(e, "poll", { orca: true })).json();
  const item = poll.work.find((w: { chat: string }) => w.chat === chatId);
  assert.ok(item, `expected pending work for ${chatId}`);
  const claim = await (await fromRunner(e, "claim", { app, login, chat: chatId, message: item.message })).json();
  assert.equal(claim.ok, true);
  const res = await fromRunner(e, "result", { app, login, chat: chatId, message: item.message, status: "delivered" });
  assert.equal(res.status, 200);
  return { item, claim };
}

test("GET /board serves HTML shell, enforces dashboard auth on JSON routes, and groups D1 chats into all 5 Kanban columns", async () => {
  const e = makeEnv();

  // 1. Working (queued) in pager
  const queued = await (await fromApp(e, "/feedback", "octocat", { text: "Secret queued prompt" }, "pager")).json();

  // 2. Needs you (asks) in notes
  const asking = await (await fromApp(e, "/feedback", "octocat", { text: "Pick filter layout" }, "notes")).json();
  await claimAndDeliver(e, "notes", "octocat", asking.id);
  await fromRunner(e, "agent", {
    app: "notes",
    login: "octocat",
    chat: asking.id,
    title: "Choose filter layout",
    messages: [{ id: "a-ask", text: "Pills or segmented control?", at: new Date(Date.now() + 1_000).toISOString() }],
    isWorking: false,
    activity: null,
    thread: null,
    asks: true,
  });

  // 3. On main (shipped commit, no release yet) in notes
  const onMain = await (await fromApp(e, "/feedback", "octocat", { text: "Remember sort order" }, "notes")).json();
  await claimAndDeliver(e, "notes", "octocat", onMain.id);
  await fromRunner(e, "agent", {
    app: "notes",
    login: "octocat",
    chat: onMain.id,
    messages: [{ id: "a-main", text: "Merged to main.", at: new Date(Date.now() + 1_000).toISOString() }],
    isWorking: false,
    activity: null,
    thread: null,
    shipped: {
      commits: [
        {
          sha: SHA_MAIN,
          title: "fix: persist sort order",
          at: new Date().toISOString(),
          url: `https://github.com/acme/notes/commit/${SHA_MAIN}`,
          ci: "success",
          release: null,
        },
      ],
      prs: [],
    },
  });

  // 4. Released (commit in release tag) in pager
  const released = await (await fromApp(e, "/feedback", "octocat", { text: "Follow dark mode" }, "pager")).json();
  await claimAndDeliver(e, "pager", "octocat", released.id);
  await fromRunner(e, "agent", {
    app: "pager",
    login: "octocat",
    chat: released.id,
    messages: [{ id: "a-rel", text: "Shipped in v2.1.0.", at: new Date(Date.now() + 1_000).toISOString() }],
    isWorking: false,
    activity: null,
    thread: null,
    shipped: {
      commits: [
        {
          sha: SHA_REL,
          title: "fix: dark mode",
          at: new Date().toISOString(),
          url: `https://github.com/acme/pager/commit/${SHA_REL}`,
          ci: "success",
          release: {
            tag: "v2.1.0",
            name: "v2.1.0",
            url: "https://github.com/acme/pager/releases/tag/v2.1.0",
            prerelease: false,
          },
        },
      ],
      prs: [],
    },
  });

  // 5. Done / Idle (public GitHub issue chat stored directly in D1) + echo chat (excluded by default)
  const issueId = "fb_1111222233334444";
  await e.DB.batch([
    e.DB.prepare(
      "INSERT INTO chats (id, app, login, kind, title, created_at, issue_number, issue_url)" +
        " VALUES (?, 'notes', 'visitor', 'issue', 'Crash on rotate', ?, 99, 'https://github.com/acme/notes/issues/99')",
    ).bind(issueId, Date.now()),
    e.DB.prepare(
      "INSERT INTO messages (id, chat, at, text, images, status) VALUES ('m_issue1', ?, ?, 'Rotates and crashes', 0, NULL)",
    ).bind(issueId, Date.now()),
  ]);
  await fromApp(e, "/feedback", "bot", { text: "E2E ping" }, "echoapp");

  // HTML page is public shell without leaking chat content.
  const htmlRes = await serveFeatureKit(new Request("https://kit.example/board"), e);
  assert.equal(htmlRes.status, 200);
  assert.match(htmlRes.headers.get("Content-Type") ?? "", /^text\/html/);
  const html = await htmlRes.text();
  assert.match(html, /Feedback Kanban Board/);
  assert.doesNotMatch(html, /Secret queued prompt/);

  // Unauthenticated JSON reads return 401.
  assert.equal((await serveFeatureKit(new Request("https://kit.example/board.json"), e)).status, 401);
  assert.equal(
    (await serveFeatureKit(new Request(`https://kit.example/board/chats/${asking.id}.json`), e)).status,
    401,
  );

  // Authenticated with ADMIN_TOKEN succeeds and places all 5 chats into their exact columns.
  const boardRes = await serveFeatureKit(
    new Request("https://kit.example/board.json", { headers: { Authorization: "Bearer admin" } }),
    e,
  );
  assert.equal(boardRes.status, 200);
  const board = await boardRes.json();
  assert.deepEqual(
    board.columns.map((c: { id: string; count: number }) => [c.id, c.count]),
    [
      ["needs_you", 1],
      ["working", 1],
      ["on_main", 1],
      ["released", 1],
      ["done", 1],
    ],
  );
  assert.equal(
    board.cards.some((c: { app: string }) => c.app === "echoapp"),
    false,
    "echo apps are hidden by default",
  );

  const cardById = new Map<string, Record<string, unknown>>(
    board.cards.map((c: Record<string, unknown>) => [c.id as string, c]),
  );
  assert.equal(cardById.get(asking.id)?.column, "needs_you");
  assert.equal(cardById.get(queued.id)?.column, "working");
  assert.equal(cardById.get(onMain.id)?.column, "on_main");
  assert.equal(cardById.get(released.id)?.column, "released");
  assert.equal(cardById.get(issueId)?.column, "done");
  assert.deepEqual(cardById.get(issueId)?.issue, { number: 99, url: "https://github.com/acme/notes/issues/99" });

  // Filtering by app query param narrows cards cleanly.
  const pagerOnly = await (
    await serveFeatureKit(
      new Request("https://kit.example/board.json?app=pager", { headers: { Authorization: "Bearer runner" } }),
      e,
    )
  ).json();
  assert.equal(pagerOnly.cards.length, 2);
  assert.ok(pagerOnly.cards.every((c: { app: string }) => c.app === "pager"));

  // Detail endpoint returns full chronological conversation + GitHub links.
  const detailRes = await serveFeatureKit(
    new Request(`https://kit.example/board/chats/${released.id}.json`, { headers: { Authorization: "Bearer admin" } }),
    e,
  );
  assert.equal(detailRes.status, 200);
  const detail = await detailRes.json();
  assert.equal(detail.chat.id, released.id);
  assert.equal(detail.chat.releases[0].tag, "v2.1.0");
  assert.equal(detail.chat.messages.length, 2);
  assert.equal(detail.chat.messages[0].role, "user");
  assert.equal(detail.chat.messages[1].role, "agent");

  assert.equal(
    (
      await serveFeatureKit(
        new Request("https://kit.example/board/chats/not-a-chat-id.json", {
          headers: { Authorization: "Bearer admin" },
        }),
        e,
      )
    ).status,
    404,
  );
});

test("starting a coordinator chat marks it persistent, reuses it on repeat starts, and exposes coordinator metadata", async () => {
  const e = makeEnv();

  const first = await (
    await fromApp(e, "/feedback", "octocat", { text: "What is queued for release?", coordinator: true }, "notes")
  ).json();
  const list1 = await (await fromApp(e, "/feedback", "octocat", undefined, "notes")).json();
  assert.equal(list1.threads.length, 1);
  assert.equal(list1.threads[0].id, first.id);
  assert.equal(list1.threads[0].title, "Coordinator");
  assert.equal(list1.threads[0].coordinator, true);

  // Runner poll + claim carry coordinator: true.
  const { item, claim } = await claimAndDeliver(e, "notes", "octocat", first.id);
  assert.equal(item.coordinator, true);
  assert.equal(claim.coordinator, true);

  // A second POST /feedback with coordinator: true appends to the existing active coordinator chat rather than duplicating.
  const second = await (
    await fromApp(e, "/feedback", "octocat", { text: "Prioritize the dark mode fix", coordinator: true }, "notes")
  ).json();
  assert.equal(second.id, first.id);
  assert.equal(second.messages.length, 2);

  // Board surfaces coordinator: true on the card.
  const board = await (
    await serveFeatureKit(
      new Request("https://kit.example/board.json", { headers: { Authorization: "Bearer runner" } }),
      e,
    )
  ).json();
  const coordCard = board.cards.find((c: { id: string }) => c.id === first.id);
  assert.equal(coordCard?.coordinator, true);
});
