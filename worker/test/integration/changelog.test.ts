import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { purgeDeletedChats } from "../../src/deletion.ts";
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
// Minimal valid PNG bytes (starts with iVBORw0KGgo in base64).
const PNG_BYTES = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 1, 2, 3, 4]);
const PNG_B64 = Buffer.from(PNG_BYTES).toString("base64");
const MP4_BYTES = new Uint8Array(Array.from({ length: 120 }, (_, i) => i % 256));

function makeEnv(): FeatureKitEnv {
  return {
    FEEDBACK: memoryBucket(),
    DB: memoryD1(),
    APPS,
    CALLER_TOKEN: "caller",
    RUNNER_TOKEN: "runner",
    ADMIN_TOKEN: "admin",
    ACP_SECRET: "acp-secret-for-media",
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

function fromRunner(
  e: FeatureKitEnv,
  path: string,
  init: { method?: string; body?: BodyInit; headers?: Record<string, string> },
) {
  return serveFeatureKit(
    new Request(`https://kit.example${path}`, {
      method: init.method ?? "POST",
      headers: { Authorization: "Bearer runner", ...init.headers },
      body: init.body,
    }),
    e,
  );
}

test("changelog auto-materializes on shipped commits, supports media uploads with HTTP 206 Range streaming, filters, pagination, and board links", async () => {
  const e = makeEnv();

  // 1. Shipped released chat WITH a Before screenshot + After PNG + After MP4 + Feature Area
  const chat1 = await (
    await fromApp(
      e,
      "/feedback",
      "octocat",
      { text: "Fix paging banner overlap on Alerts", images: [{ media_type: "image/png", data: PNG_B64 }] },
      "pager",
    )
  ).json();
  const agent1 = await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "pager",
      login: "octocat",
      chat: chat1.id,
      title: "Fix paging banner overlap",
      area: "Alerts",
      messages: [{ id: "a1", text: "Fixed in ios-v1.22.0.", at: "2026-12-03T08:00:00Z" }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_1,
            title: "fix(ios): place paging banner above tab stack",
            at: "2026-12-03T07:30:00Z",
            url: `https://github.com/acme/pager/commit/${SHA_1}`,
            ci: "success",
            release: {
              tag: "ios-v1.22.0",
              name: "iOS 1.22.0",
              url: "https://github.com/acme/pager/releases/tag/ios-v1.22.0",
              prerelease: false,
              published_at: "2026-12-03T09:00:00Z",
            },
          },
        ],
        prs: [],
      },
    }),
  });
  assert.equal(agent1.status, 200);

  // Verify Feedback list exposes `area: "Alerts"` for the native SDK.
  const pagerList = await (await fromApp(e, "/feedback", "octocat", undefined, "pager")).json();
  assert.equal(pagerList.threads[0].area, "Alerts");

  // Upload After screenshot + After MP4 video via PUT /runner/changelog/media.
  const putImg = await fromRunner(e, "/runner/changelog/media", {
    method: "PUT",
    headers: {
      "Content-Type": "image/png",
      "X-Chat-Id": chat1.id,
      "X-Side": "after",
      "X-Kind": "image",
      "X-Caption": encodeURIComponent("Verified on iPhone simulator"),
      "X-Width": "1179",
      "X-Height": "2556",
    },
    body: PNG_BYTES,
  });
  assert.equal(putImg.status, 200);
  const putImgJson = await putImg.json();
  assert.match(putImgJson.id, /^cm_[0-9a-f]{16}$/);

  const putVid = await fromRunner(e, "/runner/changelog/media", {
    method: "PUT",
    headers: {
      "Content-Type": "video/mp4",
      "X-Chat-Id": chat1.id,
      "X-Side": "after",
      "X-Kind": "video",
      "X-Caption": "Smooth scroll clip",
      "X-Duration-Ms": "8400",
    },
    body: MP4_BYTES,
  });
  assert.equal(putVid.status, 200);
  const putVidJson = await putVid.json();

  // Polish changelog entry copy/grade/platform via POST /runner/changelog/entry.
  const upsertRes = await fromRunner(e, "/runner/changelog/entry", {
    body: JSON.stringify({
      chat_id: chat1.id,
      headline: "Stop done reminders from stacking paging banners",
      summary: "Reconciled alert attention state and placed banner above each tab stack.",
      category: "fix",
      grade: "verified",
      platform: "iOS + macOS",
    }),
  });
  assert.equal(upsertRes.status, 200);

  // 2. Unreleased on_main chat (no media) in notes + Feature Area "Workspaces"
  const chat2 = await (await fromApp(e, "/feedback", "octocat", { text: "Add workspace sort" }, "notes")).json();
  await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "notes",
      login: "octocat",
      chat: chat2.id,
      title: "Persist workspace sort order",
      area: "Workspaces",
      messages: [{ id: "a2", text: "Merged to main.", at: "2026-12-03T09:10:00Z" }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_2,
            title: "feat(mac): persist workspace sort order",
            at: "2026-12-03T09:05:00Z",
            url: `https://github.com/acme/notes/commit/${SHA_2}`,
            ci: "success",
            release: null,
          },
        ],
        prs: [],
      },
    }),
  });

  // 3. Automated [Release Clock] ops thread — auto-hidden unless include_ops=1
  const chat3 = await (
    await fromApp(e, "/feedback", "octocat", { text: "[Release Clock] ios-v1.21.0 stalled" }, "pager")
  ).json();
  await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({
      app: "pager",
      login: "octocat",
      chat: chat3.id,
      messages: [{ id: "a3", text: "Fixed workflow.", at: "2026-12-03T06:00:00Z" }],
      isWorking: false,
      activity: null,
      thread: null,
      shipped: {
        commits: [
          {
            sha: SHA_3,
            title: "fix(ci): nudge release-clock dispatch",
            at: "2026-12-03T05:55:00Z",
            url: `https://github.com/acme/pager/commit/${SHA_3}`,
            ci: "success",
            release: null,
          },
        ],
        prs: [],
      },
    }),
  });

  // Public HTML shell serves cleanly without leaking private chat titles.
  const htmlRes = await serveFeatureKit(new Request("https://kit.example/changelog"), e);
  assert.equal(htmlRes.status, 200);
  assert.equal(htmlRes.headers.get("X-Robots-Tag"), "noindex, nofollow");
  const html = await htmlRes.text();
  assert.match(html, /Release Changelog/);
  assert.doesNotMatch(html, /Stop done reminders/);

  // Unauthenticated JSON is 401.
  assert.equal((await serveFeatureKit(new Request("https://kit.example/changelog.json"), e)).status, 401);

  // Authenticated GET /changelog.json hides [Release Clock] by default and returns Unreleased first, then ios-v1.22.0.
  const feedRes = await serveFeatureKit(
    new Request("https://kit.example/changelog.json", { headers: { Authorization: "Bearer admin" } }),
    e,
  );
  assert.equal(feedRes.status, 200);
  const feed = await feedRes.json();
  assert.equal(feed.total_count, 2);
  assert.deepEqual(
    feed.entries.map((entry: { chat_id: string }) => entry.chat_id),
    [chat2.id, chat1.id],
    "Unreleased / On main sorts ahead of released entries",
  );
  assert.deepEqual(
    feed.releases.map((r: { tag: string | null }) => r.tag),
    [null, "ios-v1.22.0"],
  );
  assert.deepEqual(feed.areas.map((a: { area: string }) => a.area).sort(), ["Alerts", "Workspaces"]);

  // Curated entry has auto-joined Before screenshot + uploaded After PNG & MP4 with signed URLs.
  const visualEntry = feed.entries.find((x: { chat_id: string }) => x.chat_id === chat1.id);
  assert.equal(visualEntry.headline, "Stop done reminders from stacking paging banners");
  assert.equal(visualEntry.grade, "verified");
  assert.equal(visualEntry.before_media.length, 1);
  assert.equal(visualEntry.after_media.length, 2);
  assert.equal(visualEntry.after_media[1].kind, "video");
  assert.equal(visualEntry.after_media[1].duration_ms, 8400);

  // Media endpoints enforce auth/signature and stream HTTP 206 Partial Content with Accept-Ranges: bytes.
  const unsignedPath = visualEntry.after_media[1].url.split("?")[0];
  assert.equal((await serveFeatureKit(new Request(`https://kit.example${unsignedPath}`), e)).status, 401);

  const rangeRes = await serveFeatureKit(
    new Request(`https://kit.example${visualEntry.after_media[1].url}`, { headers: { Range: "bytes=10-29" } }),
    e,
  );
  assert.equal(rangeRes.status, 206);
  assert.equal(rangeRes.headers.get("Accept-Ranges"), "bytes");
  assert.equal(rangeRes.headers.get("Content-Range"), "bytes 10-29/120");
  assert.equal(rangeRes.headers.get("Cache-Control"), "private, no-store");
  const rangeBytes = new Uint8Array(await rangeRes.arrayBuffer());
  assert.equal(rangeBytes.byteLength, 20);
  assert.equal(rangeBytes[0], 10);
  assert.equal(rangeBytes[19], 29);

  // Invalid Range returns 416.
  const badRange = await serveFeatureKit(
    new Request(`https://kit.example${visualEntry.after_media[1].url}`, { headers: { Range: "bytes=500-600" } }),
    e,
  );
  assert.equal(badRange.status, 416);

  // Signed Before screenshot URL streams decoded PNG bytes cleanly.
  const beforeRes = await serveFeatureKit(new Request(`https://kit.example${visualEntry.before_media[0].url}`), e);
  assert.equal(beforeRes.status, 200);
  assert.equal(beforeRes.headers.get("Content-Type"), "image/png");
  assert.equal(beforeRes.headers.get("Accept-Ranges"), "bytes");
  assert.deepEqual(new Uint8Array(await beforeRes.arrayBuffer()), PNG_BYTES);

  // Filters: media=1, area=Alerts, include_ops=1, cursor pagination (limit=1).
  const mediaOnly = await (
    await serveFeatureKit(
      new Request("https://kit.example/changelog.json?media=1", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  assert.deepEqual(
    mediaOnly.entries.map((x: { chat_id: string }) => x.chat_id),
    [chat1.id],
  );

  const withOps = await (
    await serveFeatureKit(
      new Request("https://kit.example/changelog.json?include_ops=1", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  assert.equal(withOps.total_count, 3);

  const page1 = await (
    await serveFeatureKit(
      new Request("https://kit.example/changelog.json?limit=1", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  assert.equal(page1.entries.length, 1);
  assert.ok(page1.next_cursor);
  const page2 = await (
    await serveFeatureKit(
      new Request(`https://kit.example/changelog.json?limit=1&cursor=${encodeURIComponent(page1.next_cursor)}`, {
        headers: { Authorization: "Bearer admin" },
      }),
      e,
    )
  ).json();
  assert.equal(page2.entries.length, 1);
  assert.notEqual(page1.entries[0].chat_id, page2.entries[0].chat_id);
  assert.equal(page2.next_cursor, null);

  // GET /runner/changelog/unreleased returns only unreleased chats (chat2 and chat3).
  const unreleasedRes = await fromRunner(e, "/runner/changelog/unreleased", { method: "GET" });
  assert.equal(unreleasedRes.status, 200);
  const unreleased = await unreleasedRes.json();
  assert.deepEqual(unreleased.items.map((i: { chat_id: string }) => i.chat_id).sort(), [chat2.id, chat3.id].sort());

  // Two-way /board integration: /board.json surfaces area + has_changelog + media counts, and /board/chats/:id.json
  // includes signed attachment URLs.
  const board = await (
    await serveFeatureKit(
      new Request("https://kit.example/board.json", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  const card1 = board.cards.find((c: { id: string }) => c.id === chat1.id);
  assert.equal(card1.area, "Alerts");
  assert.equal(card1.has_changelog, true);
  assert.equal(card1.changelog_has_video, true);
  assert.equal(card1.changelog_media_count, 3);

  const boardDetail = await (
    await serveFeatureKit(
      new Request(`https://kit.example/board/chats/${chat1.id}.json`, { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  assert.equal(boardDetail.chat.area, "Alerts");
  const userDetailMsg = boardDetail.chat.messages.find((m: { role: string }) => m.role === "user");
  assert.equal(userDetailMsg.media.length, 1);
  assert.match(userDetailMsg.media[0].url, /^\/changelog\/media\/chat\//);

  // Confirm /board HTML includes ?chat= auto-open and Changelog link.
  const boardHtml = await (await serveFeatureKit(new Request("https://kit.example/board"), e)).text();
  assert.match(boardHtml, /href="\/changelog"/);
  assert.match(boardHtml, /requestedChatId/);
  assert.match(boardHtml, /Changelog ↗/);
  assert.equal(putVidJson.size, MP4_BYTES.byteLength);
});

test("worker normalizes free-form area tags into coarse buckets across /feedback, /board.json, and /changelog.json", async () => {
  const e = makeEnv();
  const samples = [
    { text: "Polish dark mode spacing", rawArea: "UI Polish", expected: "UI & Design" },
    { text: "Fix pull request diff scroll", rawArea: "PR Diff", expected: "Workspaces" },
    { text: "Add custom misc gadget", rawArea: "Experimental Widgetry", expected: "Other" },
    { text: "Fix push reminder cadence", rawArea: "Push Notifications", expected: "Alerts" },
  ];

  const chatIds: string[] = [];
  for (let i = 0; i < samples.length; i++) {
    const sample = samples[i];
    const created = await (await fromApp(e, "/feedback", "octocat", { text: sample.text }, "notes")).json();
    chatIds.push(created.id);
    const sha = String(i + 4).repeat(40);
    const res = await fromRunner(e, "/runner/agent", {
      body: JSON.stringify({
        app: "notes",
        login: "octocat",
        chat: created.id,
        title: sample.text,
        area: sample.rawArea,
        messages: [{ id: `a${i}`, text: "Shipped.", at: `2026-12-03T10:0${i}:00Z` }],
        isWorking: false,
        activity: null,
        thread: null,
        shipped: {
          commits: [
            {
              sha,
              title: `fix: ${sample.text.toLowerCase()}`,
              at: `2026-12-03T10:0${i}:00Z`,
              url: `https://github.com/acme/notes/commit/${sha}`,
              ci: "success",
              release: null,
            },
          ],
          prs: [],
        },
      }),
    });
    assert.equal(res.status, 200);
  }

  // Upsert a curated changelog entry with a free-form area alias and verify normalization persists to both tables.
  const upsertRes = await fromRunner(e, "/runner/changelog/entry", {
    body: JSON.stringify({
      chat_id: chatIds[0],
      area: "macOS Layout",
    }),
  });
  assert.equal(upsertRes.status, 200);
  assert.equal((await upsertRes.json()).area, "UI & Design");

  // /feedback returns coarse canonical areas.
  const list = await (await fromApp(e, "/feedback", "octocat", undefined, "notes")).json();
  const byId = new Map<string, string | undefined>(
    list.threads.map((t: { id: string; area?: string }) => [t.id, t.area]),
  );
  for (let i = 0; i < samples.length; i++) {
    assert.equal(byId.get(chatIds[i]), samples[i].expected);
  }

  // /changelog.json exposes coarse facets sorted alphabetically with Other last, and accepts aliases in ?area=.
  const feed = await (
    await serveFeatureKit(
      new Request("https://kit.example/changelog.json", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  assert.deepEqual(
    feed.areas.map((a: { area: string }) => a.area),
    ["Alerts", "UI & Design", "Workspaces", "Other"],
  );

  const aliasFilter = await (
    await serveFeatureKit(
      new Request("https://kit.example/changelog.json?area=PR+Diff", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  assert.deepEqual(
    aliasFilter.entries.map((entry: { chat_id: string }) => entry.chat_id),
    [chatIds[1]],
  );

  // /board.json mirrors the same coarse buckets.
  const board = await (
    await serveFeatureKit(
      new Request("https://kit.example/board.json", { headers: { Authorization: "Bearer admin" } }),
      e,
    )
  ).json();
  for (let i = 0; i < samples.length; i++) {
    const card = board.cards.find((c: { id: string }) => c.id === chatIds[i]);
    assert.equal(card.area, samples[i].expected);
  }
});

test("changelog.json returns a focus entry beyond the first page, with media loaded only for the page", async () => {
  const e = makeEnv();
  const sqlite = (e.DB as unknown as { sqlite: import("node:sqlite").DatabaseSync }).sqlite;
  const now = 1_796_000_000_000;
  const ids: string[] = [];
  for (let i = 0; i < 12; i++) {
    const id = `fb_${i.toString(16).padStart(16, "0")}`;
    ids.push(id);
    const sha = String(i % 10).repeat(40);
    const agent = JSON.stringify({
      messages: [{ text: "x".repeat(5000) }],
      shipped: {
        commits: [
          {
            sha,
            title: `fix: ${i}`,
            at: null,
            url: `https://github.com/acme/notes/commit/${sha}`,
            ci: null,
            release: null,
          },
        ],
        prs: [],
      },
    });
    sqlite
      .prepare("INSERT INTO chats (id, app, login, kind, title, created_at, agent) VALUES (?,?,?,?,?,?,?)")
      .run(id, "notes", "octocat", "agent", `Chat ${i}`, now - i, agent);
    sqlite
      .prepare(
        "INSERT INTO changelog_entries (chat_id, app, headline, category, shipped_at, updated_at) VALUES (?,?,?,?,?,?)",
      )
      .run(id, "notes", `Entry ${i}`, "fix", now - i * 1000, now);
    sqlite
      .prepare(
        "INSERT INTO changelog_media (id, chat_id, side, kind, r2_key, media_type, size, idx, created_at) VALUES (?,?,?,?,?,?,?,?,?)",
      )
      .run(`cm_${i.toString(16).padStart(16, "0")}`, id, "after", "image", `k/${i}`, "image/png", 10, 0, now);
  }
  // A chat whose agent JSON is not valid must not break the listing.
  sqlite.prepare("UPDATE chats SET agent = ? WHERE id = ?").run("{not json", ids[3]);

  const get = async (query: string) => {
    const res = await serveFeatureKit(
      new Request(`https://kit.example/changelog.json?${query}`, { headers: { Authorization: "Bearer runner" } }),
      e,
    );
    assert.equal(res.status, 200);
    return (await res.json()) as {
      entries: Array<{ chat_id: string; commits: unknown[]; after_media: unknown[]; has_media: boolean }>;
      focus_entry: { chat_id: string; after_media: unknown[]; commits: unknown[] } | null;
      total_count: number;
    };
  };

  const page = await get("limit=5");
  assert.equal(page.total_count, 12);
  assert.deepEqual(
    page.entries.map((x) => x.chat_id),
    ids.slice(0, 5),
  );
  assert.equal(page.focus_entry, null);
  assert.ok(page.entries.every((x) => x.has_media && x.after_media.length === 1));
  assert.equal(page.entries[0].commits.length, 1, "shipped commits still come from chats.agent");
  assert.equal(page.entries[3].commits.length, 0, "invalid agent JSON yields no commits, not an error");

  const focused = await get(`limit=5&focus=${ids[10]}`);
  assert.deepEqual(
    focused.entries.map((x) => x.chat_id),
    ids.slice(0, 5),
  );
  assert.equal(focused.focus_entry?.chat_id, ids[10]);
  assert.equal(focused.focus_entry?.after_media.length, 1);
  assert.equal(focused.focus_entry?.commits.length, 1);

  assert.equal(
    (await get(`limit=5&focus=${ids[2]}`)).focus_entry,
    null,
    "an entry already on the page is not repeated",
  );
  assert.equal((await get("limit=5&focus=fb_ffffffffffffffff")).focus_entry, null);
  assert.equal((await get("limit=5&focus=%3Cscript%3E")).focus_entry, null);
});

test("issue99 follow-up reports preserve the released entry, its area and proof", async () => {
  const migration = "0015_changelog_followups.sql";
  const DB = memoryD1(migration);
  const FEEDBACK = memoryBucket();
  const e = { ...makeEnv(), DB, FEEDBACK };
  const { id } = await (await fromApp(e, "/feedback", "octocat", { text: "Original change" })).json();
  const followup = id + "_lint";
  const shipped = {
    commits: [
      {
        sha: SHA_1,
        title: "fix(ios): restore alerts",
        at: "2026-12-03T07:30:00Z",
        url: `https://github.com/acme/notes/commit/${SHA_1}`,
        ci: "success",
        release: {
          tag: "v1.0.0",
          name: "v1.0.0",
          url: "https://github.com/acme/notes/releases/tag/v1.0.0",
          prerelease: false,
          published_at: "2026-12-03T09:00:00Z",
        },
      },
    ],
    prs: [],
  };
  const agent = { app: "notes", login: "octocat", chat: id, messages: [], isWorking: false, activity: null, shipped };
  const post = (body: unknown) => fromRunner(e, "/runner/changelog/entry", { body: JSON.stringify(body) });
  const upload = (chat: string) =>
    fromRunner(e, "/runner/changelog/media", {
      method: "PUT",
      headers: { "X-Chat-Id": chat, "Content-Type": "image/png" },
      body: PNG_BYTES,
    });
  const feed = async (query = "") =>
    (
      await serveFeatureKit(
        new Request("https://kit.example/changelog.json" + query, {
          headers: { Authorization: "Bearer admin" },
        }),
        e,
      )
    ).json();

  assert.equal((await fromRunner(e, "/runner/agent", { body: JSON.stringify(agent) })).status, 200);
  assert.equal((await post({ chat_id: id, platform: "iOS", area: "Alerts" })).status, 200);
  assert.equal((await upload(id)).status, 200);
  const legacyEntries = DB.sqlite.prepare("SELECT * FROM changelog_entries").all();
  const legacyMedia = DB.sqlite.prepare("SELECT * FROM changelog_media").all();
  DB.sqlite.exec(readFileSync(new URL("../../migrations/" + migration, import.meta.url), "utf8"));
  assert.deepEqual((await DB.prepare("SELECT * FROM changelog_entries").all()).results, [
    { ...legacyEntries[0], parent_chat_id: id },
  ]);
  assert.deepEqual((await DB.prepare("SELECT * FROM changelog_media").all()).results, [
    { ...legacyMedia[0], parent_chat_id: id },
  ]);
  const original = (await feed()).entries[0];
  assert.equal(original.platform, "iOS");
  assert.equal(original.verified_sha, SHA_1);
  assert.equal(original.release_tag, "v1.0.0");
  assert.equal(original.after_media.length, 1);

  assert.equal((await upload(followup)).status, 200);
  assert.equal((await post({ chat_id: followup, platform: "CLI" })).status, 200);
  const first = (await feed("?limit=1")).entries[0];
  assert.equal(first.chat_id, followup);
  assert.equal(first.parent_chat_id, id);
  assert.equal(first.release_tag, null);
  assert.equal(first.verified_sha, null);
  assert.equal(first.area, null);
  assert.deepEqual(first.commits, []);
  assert.equal(first.after_media.length, 1);
  assert.notEqual(first.after_media[0].id, original.after_media[0].id);

  const update = {
    chat_id: followup,
    headline: "Lint cleanup",
    area: "Workspaces",
    verified_sha: SHA_2,
    source_repo: "acme/kit",
  };
  assert.equal((await post(update)).status, 200);
  assert.equal(
    (
      await fromRunner(e, "/runner/agent", {
        body: JSON.stringify({
          ...agent,
          shipped: { commits: [], prs: [] },
          isWorking: true,
          activity: "Review",
          followup_activity: true,
        }),
      })
    ).status,
    200,
  );
  const activity = await DB.prepare("SELECT json_extract(agent, '$.activity') AS activity FROM chats WHERE id = ?")
    .bind(id)
    .first("activity");
  assert.equal(activity, "Review");
  const seq = await DB.prepare("SELECT seq FROM chats WHERE id = ?").bind(id).first<number>("seq");
  assert.equal(
    (
      await fromRunner(e, "/runner/agent", {
        body: JSON.stringify({ ...agent, shipped: undefined, followup_activity: true }),
      })
    ).status,
    200,
  );
  const finished = await DB.prepare(
    "SELECT seq, json_extract(agent, '$.isWorking') AS working, json_extract(agent, '$.activity') AS activity FROM chats WHERE id = ?",
  )
    .bind(id)
    .first();
  assert.deepEqual(finished, { seq: Number(seq) + 1, working: 0, activity: null });
  const page = await feed("?limit=1");
  assert.equal(page.total_count, 2);
  assert.equal(page.entries[0].platform, "CLI");
  assert.equal(page.entries[0].headline, "Lint cleanup");
  assert.equal(page.entries[0].verified_sha, SHA_2);
  const next = await feed("?limit=1&cursor=" + encodeURIComponent(page.next_cursor) + "&focus=" + followup);
  assert.equal(next.focus_entry.chat_id, followup);
  assert.deepEqual(next.entries[0], original);
  assert.equal(await e.DB.prepare("SELECT area FROM chats WHERE id = ?").bind(id).first("area"), "Alerts");
  const unreleased = async () => (await fromRunner(e, "/runner/changelog/unreleased", { method: "GET" })).json();
  const pending = await unreleased();
  assert.deepEqual(pending.followups, [{ chat_id: followup, repo: "acme/kit", verified_sha: SHA_2 }]);
  assert.deepEqual(pending.items, []);
  const release = {
    chat_id: followup,
    release_for_sha: SHA_2,
    release_tag: "worker-v2.0.0",
    release_name: "Worker 2",
    release_url: "https://github.com/acme/kit/releases/tag/worker-v2.0.0",
    release_published_at: "2026-12-04T12:00:00Z",
    merged_at: "2026-12-04T10:00:00Z",
  };
  assert.equal((await post({ ...release, chat_id: id, release_for_sha: SHA_1 })).status, 400);
  assert.equal((await post({ ...release, release_for_sha: SHA_1 })).status, 409);
  assert.equal((await post(release)).status, 200);
  assert.deepEqual((await unreleased()).followups, []);
  const released = await feed();
  assert.equal(released.entries[0].release_tag, release.release_tag);
  assert.equal(released.entries[0].release_url, release.release_url);
  assert.equal(released.entries[0].released_at, Date.parse(release.release_published_at));
  assert.equal(released.entries[0].merged_at, Date.parse(release.merged_at));
  assert.equal(released.entries[0].verified_sha, SHA_2);
  assert.deepEqual(released.entries[1], original);

  // A parent reply resolves the full commit even when the follow-up reported only a prefix.
  const reply = {
    ...agent,
    messages: [{ id: "reply", text: "Also shipped", at: "2026-12-04T12:01:00Z" }],
    shipped: {
      commits: [
        ...shipped.commits,
        {
          sha: SHA_2,
          title: "fix(worker): lint",
          at: release.merged_at,
          url: `https://github.com/acme/kit/commit/${SHA_2}`,
          ci: "success",
          release: {
            tag: release.release_tag,
            name: release.release_name,
            url: release.release_url,
            prerelease: false,
            published_at: release.release_published_at,
          },
        },
      ],
      prs: [],
    },
  };
  const sendReply = () => fromRunner(e, "/runner/agent", { body: JSON.stringify(reply) });
  const chatBefore = DB.sqlite.prepare("SELECT agent, seq FROM chats WHERE id = ?").get(id);
  for (const sha of [SHA_2, SHA_2.slice(0, 8)]) {
    assert.equal((await post({ chat_id: followup, verified_sha: sha })).status, 200);
    const rejected = await sendReply();
    assert.equal(rejected.status, 409);
    assert.match((await rejected.json()).error, /follow-up/);
    assert.deepEqual(DB.sqlite.prepare("SELECT agent, seq FROM chats WHERE id = ?").get(id), chatBefore);
    assert.equal(DB.sqlite.prepare("SELECT COUNT(*) AS n FROM agent_messages WHERE chat = ?").get(id)?.n, 0);
    assert.deepEqual(
      (await feed()).entries.find((row: { chat_id: string }) => row.chat_id === id),
      original,
    );
  }
  assert.equal((await post({ chat_id: followup, verified_sha: SHA_3 })).status, 200);
  assert.equal((await feed()).entries[0].release_tag, null);
  assert.equal((await post(release)).status, 409);
  assert.deepEqual((await unreleased()).followups, [{ chat_id: followup, repo: "acme/notes", verified_sha: SHA_3 }]);
  const unprefixed = {
    ...release,
    release_for_sha: SHA_3,
    release_tag: "v1.2.3",
    release_url: "https://github.com/acme/notes/releases/tag/v1.2.3",
  };
  assert.equal((await post(unprefixed)).status, 200);
  assert.equal((await feed()).entries[0].release_tag, "v1.2.3");
  // An existing parent snapshot can be repeated on a plain reply even if a run later cites its SHA.
  assert.equal((await post({ chat_id: followup, verified_sha: SHA_1 })).status, 200);
  const replay = await fromRunner(e, "/runner/agent", {
    body: JSON.stringify({ ...agent, messages: [{ id: "plain", text: "Still working", at: null }] }),
  });
  assert.equal(replay.status, 200);
  const parent = (await feed()).entries.find((row: { chat_id: string }) => row.chat_id === id);
  assert.equal(parent.release_tag, original.release_tag);
  assert.equal(parent.verified_sha, original.verified_sha);
  // Adding a different commit must not reclassify the previously accepted parent commit.
  assert.equal((await sendReply()).status, 200);
  assert.equal(
    (await feed()).entries.find((row: { chat_id: string }) => row.chat_id === id).release_tag,
    release.release_tag,
  );
  assert.equal((await post({ chat_id: id + "_../bad" })).status, 400);
  assert.equal((await post({ chat_id: "fb_ffffffffffffffff_lint" })).status, 404);
  assert.equal((await upload(id + "_")).status, 400);

  await e.DB.prepare("UPDATE chats SET deleted_at = 1 WHERE id = ?").bind(id).run();
  assert.equal((await feed()).total_count, 0);
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, Date.now()), 1);
  assert.equal(FEEDBACK.objects.size, 0);
  assert.equal(await e.DB.prepare("SELECT COUNT(*) AS n FROM changelog_entries").first("n"), 0);
  assert.equal(await e.DB.prepare("SELECT COUNT(*) AS n FROM changelog_media").first("n"), 0);
});

test("issue99 unreleased follow-up pages do not replay or skip pending commits", async () => {
  const e = makeEnv();
  const { id } = await (await fromApp(e, "/feedback", "octocat", { text: "Original change" })).json();
  const ids = Array.from({ length: 101 }, (_, index) => id + "_" + String(index).padStart(3, "0"));
  await e.DB.batch(
    ids.map((run) =>
      e.DB.prepare(
        "INSERT INTO changelog_entries (chat_id, app, headline, shipped_at, updated_at, verified_sha)" +
          " VALUES (?, 'notes', 'Follow-up', 1, 1, ?)",
      ).bind(run, SHA_1),
    ),
  );
  const path = "/runner/changelog/unreleased";
  const first = await (await fromRunner(e, path, { method: "GET" })).json();
  assert.equal(first.followup_after, ids[99]);
  const second = await (
    await fromRunner(e, path + "?followup_after=" + first.followup_after, { method: "GET" })
  ).json();
  assert.equal(second.followup_after, undefined);
  assert.deepEqual(
    [...first.followups, ...second.followups].map((row) => row.chat_id),
    ids,
  );
});
