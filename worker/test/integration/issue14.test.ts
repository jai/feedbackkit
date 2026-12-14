import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { memoryBucket, memoryD1 } from "./d1.ts";
import worker, { serveFeatureKit } from "../../src/featurekit.ts";
import { issueToken } from "../../src/token.ts";
import { purgeDeletedChats } from "../../src/deletion.ts";
import { addIssueFeedback, ISSUE_IMAGE_METADATA } from "../../src/feedback-issues.ts";
import { senderStore } from "../../src/feedback.ts";
import { migrate } from "../../src/migrate.ts";
import { liveAdapter } from "../../src/live.ts";

test("issue14 migration keeps existing chats active and records deletion time and actor", () => {
  const migration = "0013_chat_deletion.sql";
  const { sqlite } = memoryD1(migration);
  sqlite.exec(
    "INSERT INTO chats (id, app, login, kind, title, created_at) VALUES ('old','demo','sender','agent','Original',1)",
  );
  sqlite.exec(readFileSync(new URL("../../migrations/" + migration, import.meta.url), "utf8"));
  const row = () => ({
    ...sqlite.prepare("SELECT title, deleted_at, deleted_by, purge_started_at FROM chats WHERE id = 'old'").get(),
  });
  assert.deepEqual(row(), { title: "Original", purge_started_at: null, deleted_at: null, deleted_by: null });
  sqlite.exec("UPDATE chats SET deleted_at = 123, deleted_by = 'sender'");
  assert.deepEqual(row(), { title: "Original", purge_started_at: null, deleted_at: 123, deleted_by: "sender" });
});

const day = 86_400_000;
const key = "demo-key-0123456789abcdef";
const picture = { media_type: "image/png", data: "iVBORw0KGgoAAAANSUhEUg==" } as const;

function setup() {
  const DB = memoryD1();
  const FEEDBACK = memoryBucket();
  const env = {
    DB,
    FEEDBACK,
    CALLER_TOKEN: "caller",
    RUNNER_TOKEN: "runner",
    APP_KEYS: JSON.stringify({ demo: key }),
    APPS: JSON.stringify({
      demo: { repo: "example/demo", owners: ["Owner"], builders: ["sender", "other"], issues: true },
      second: { repo: "example/second", owners: ["owner"], builders: ["sender"] },
    }),
  };
  function call(path: string, token: string, method = "GET", body?: unknown, headers: Record<string, string> = {}) {
    return serveFeatureKit(
      new Request("https://kit.example" + path, {
        method,
        headers: { Authorization: "Bearer " + token, ...headers },
        body: body === undefined ? undefined : JSON.stringify(body),
      }),
      env,
    );
  }
  function app(login: string, path = "", method = "GET", body?: unknown, slug = "demo") {
    return call("/feedback" + path, "caller", method, body, {
      "X-FeedbackKit-App": slug,
      "X-FeedbackKit-Login": login,
    });
  }
  async function create(login = "sender", slug = "demo") {
    const response = await app(login, "", "POST", { text: "Keep this", images: [picture] }, slug);
    assert.equal(response.status, 200);
    return (await response.json()) as { id: string; messages: { id: string }[] };
  }
  async function list(login: string, deleted = true) {
    const response = await app(login, deleted ? "?deleted=true" : "");
    assert.equal(response.status, 200);
    const { threads } = await response.json();
    return threads.map((t: { id: string }) => t.id).sort();
  }
  return { env, DB, FEEDBACK, app, call, create, list };
}

test("issue14 sender deletes own chat, another sender and owners of another app get 403", async () => {
  const { DB, app, create, call } = setup();
  const { id } = await create();
  const path = "/" + id;
  for (const method of ["DELETE", "POST"]) {
    const route = method === "POST" ? path + "/restore" : path;
    assert.equal((await app("other", route, method)).status, 403);
    assert.equal((await app("owner", route, method, undefined, "second")).status, 403);
  }
  const bearer = await issueToken(key, "demo", "Sender", null, Date.now());
  assert.equal((await call("/v2/feedback" + path, bearer, "DELETE")).status, 200);
  const row = () => DB.sqlite.prepare("SELECT deleted_at, deleted_by FROM chats WHERE id=?").get(id)!;
  const first = row();
  assert.equal(first.deleted_by, "sender");
  assert.ok(first.deleted_at);
  assert.equal((await app("owner", path, "DELETE")).status, 200);
  assert.deepEqual(row(), first);
  assert.equal((await app("other", path + "/restore", "POST")).status, 403);
  assert.equal((await app("sender", path)).status, 404);
  assert.equal((await call("/v2/feedback" + path + "/restore", bearer, "POST")).status, 200);
  assert.deepEqual({ ...row() }, { deleted_at: null, deleted_by: null });
  assert.equal((await app("sender", path)).status, 200);
});

test("issue14 owner deletes any chat in the app, lists hide deleted chats and Undo respects app and sender", async () => {
  const { DB, app, create, list, call } = setup();
  const a = await create();
  const b = await create("other");
  const c = await create("sender", "second");
  const keep = await create();
  for (const [chat, slug] of [
    [a, "demo"],
    [b, "demo"],
    [c, "second"],
  ] as const) {
    assert.equal((await app("OWNER", "/" + chat.id, "DELETE", undefined, slug)).status, 200);
  }
  assert.equal(DB.sqlite.prepare("SELECT deleted_by FROM chats WHERE id=?").get(a.id)?.deleted_by, "owner");
  assert.deepEqual(await list("sender", false), [keep.id]);
  assert.deepEqual(await list("other", false), []);
  assert.deepEqual(await list("owner"), [a.id, b.id].sort());
  assert.deepEqual(await list("sender"), [a.id]);
  assert.deepEqual(await list("other"), [b.id]);
  const bearer = await issueToken(key, "demo", "sender", null, Date.now());
  const { threads } = await (await call("/v2/feedback?deleted=true", bearer)).json();
  assert.equal(threads[0].id, a.id);
  assert.ok(Date.parse(threads[0].deletedAt));
  assert.equal((await app("sender", "/" + a.id + "/restore", "POST")).status, 200);
  assert.deepEqual(await list("sender"), []);
});

test("issue14 owner restores within 30 days, after that restore returns 410 even after another DELETE", async () => {
  const { DB, app, create, list } = setup();
  const { id } = await create();
  const path = "/" + id;
  for (const age of [29, 31]) {
    assert.equal((await app("sender", path, "DELETE")).status, 200);
    DB.sqlite.prepare("UPDATE chats SET deleted_at=? WHERE id=?").run(Date.now() - age * day, id);
    assert.equal((await app("sender", path, "DELETE")).status, 200);
    assert.equal((await app("owner", path + "/restore", "POST")).status, age === 29 ? 200 : 410);
    assert.equal((await app("sender", path)).status, age === 29 ? 200 : 404);
    assert.deepEqual(await list("owner"), []);
  }
});

test("issue14 deleted chats disappear from live sessions, runner, dashboards, media and retries", async () => {
  const { DB, FEEDBACK, app, call } = setup();
  const body = { text: "Message", images: [picture], client_ref: "retry" };
  const { id, messages } = await (await app("sender", "", "POST", body)).json();
  const message = messages[0].id;
  const bearer = await issueToken(key, "demo", "sender", null, Date.now());
  const live = liveAdapter({ db: DB, bucket: FEEDBACK, verify: async () => null, sent: async () => {} });
  const who = { login: "sender", app: "demo", name: null };
  await call("/runner/rex-status", "runner", "POST", { runs: [{ chat_id: id }] });
  await call("/runner/rex-inspect", "runner", "POST", { panes: [{ id }], recent_inbox: [{ chat_id: id }] });
  const paths = ["/board.json", "/about/threads.json", "/about/status.json", "/about/inspect"];
  for (const path of paths) assert.ok((await (await call(path, "runner")).text()).includes(id), path);
  const media = "/v2/feedback/" + id + "/images/" + message + "/0";
  assert.equal((await call(media, bearer)).status, 200);
  assert.equal((await app("sender", "/" + id, "DELETE")).status, 200);
  for (const path of [...paths, "/changelog.json", "/metrics.json", "/runner/changelog/unreleased"]) {
    const response = await call(path, "runner");
    assert.equal(response.status, 200, path);
    assert.ok(!(await response.text()).includes(id), path);
  }
  assert.equal((await call(media, bearer)).status, 404);
  assert.equal((await call("/board/chats/" + id + ".json", "runner")).status, 404);
  assert.equal((await call("/changelog/media/chat/" + id + "/" + message + "/0", "runner")).status, 404);
  assert.deepEqual(await live.read(who, id, null), { expired: true });
  assert.deepEqual((await (await call("/runner/poll", "runner", "POST", { orca: true })).json()).work, []);
  assert.equal(
    (await call("/runner/claim", "runner", "POST", { app: "demo", login: "sender", chat: id, message })).status,
    404,
  );
  assert.equal((await app("sender", "", "POST", body)).status, 404);
  assert.equal((await app("sender", "/" + id, "POST", { text: "again" })).status, 404);
  assert.equal([...FEEDBACK.objects.keys()].filter((key) => key.includes(id)).length, 1);
});

test("issue14 scheduled purge counts only chats older than 30 days and removes their rows and R2 objects", async (t) => {
  const { env, DB, FEEDBACK, create, app } = setup();
  const old = await create();
  const young = await create();
  const active = await create();
  const now = Date.now();
  const setAge = DB.sqlite.prepare("UPDATE chats SET deleted_at=? WHERE id=?");
  for (const chat of [old, young]) {
    await app("sender", "/" + chat.id, "DELETE");
    setAge.run(now - 30 * day - (chat === old ? 1 : 0), chat.id);
  }
  DB.sqlite.prepare("INSERT INTO agent_messages(chat,id,seq,text) VALUES (?,'reply',1,'reply')").run(old.id);
  DB.sqlite
    .prepare(
      "INSERT INTO changelog_media(id,chat_id,side,kind,r2_key,media_type,size,created_at) VALUES ('cm_0000000000000000',?,'after','image','proof','image/png',1,1)",
    )
    .run(old.id);
  await FEEDBACK.put("proof", "x");
  const logs = t.mock.method(console, "log", () => {});
  const tasks: Promise<unknown>[] = [];
  worker.scheduled({ scheduledTime: now } as ScheduledController, env, {
    waitUntil: (task: Promise<unknown>) => tasks.push(task),
  } as ExecutionContext);
  await Promise.all(tasks);
  assert.ok(logs.mock.calls.some((c) => c.arguments[0] === JSON.stringify({ event: "chats_purged", purged: 1 })));
  assert.deepEqual(
    DB.sqlite
      .prepare("SELECT id FROM chats")
      .all()
      .map((row) => row.id)
      .sort(),
    [young.id, active.id].sort(),
  );
  for (const table of ["messages", "images"]) assert.equal(DB.sqlite.prepare("SELECT * FROM " + table).all().length, 2);
  for (const table of ["agent_messages", "changelog_media"])
    assert.equal(DB.sqlite.prepare("SELECT * FROM " + table).all().length, 0);
  assert.equal(FEEDBACK.objects.size, 2);
  assert.ok([...FEEDBACK.objects.keys()].every((k) => k.includes(young.id) || k.includes(active.id)));
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, now), 0);
  assert.equal((await app("sender", "/" + old.id + "/restore", "POST")).status, 410);
});

test("issue14 public issue screenshots follow delete, restore and retry after failed R2 purge", async () => {
  const { DB, FEEDBACK, app, call, list } = setup();
  let keyName = "";
  const id = await addIssueFeedback(
    {
      store: senderStore(DB, FEEDBACK, "demo", "guest"),
      login: "guest",
      repo: "example/demo",
      now: Date.now,
      origin: "https://kit.example",
      imagePath: "/images/",
      images: {
        async put(name) {
          keyName = "images/" + name;
          await FEEDBACK.put(keyName, "bytes");
        },
      },
      issues: {
        async open() {
          return { number: 1, url: "https://example.org/1" };
        },
        async comment() {},
        async comments() {
          return [];
        },
      },
    },
    null,
    { text: "Issue", build: null, images: [picture] },
  );
  const image = () => call("/" + keyName, "");
  assert.equal((await image()).status, 200);
  await app("guest", "/" + id, "DELETE");
  assert.deepEqual(await list("owner"), [id]);
  assert.equal((await image()).status, 404);
  await app("owner", "/" + id + "/restore", "POST");
  assert.equal((await image()).status, 200);
  await app("owner", "/" + id, "DELETE");
  const now = Date.now() + 31 * day;
  await assert.rejects(
    purgeDeletedChats(
      DB,
      {
        ...FEEDBACK,
        async delete() {
          throw new Error("offline");
        },
      },
      now,
    ),
    /offline/,
  );
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, now), 1);
  assert.equal(FEEDBACK.objects.size, 0);
});

test("issue14 a runner result while hidden settles the existing claim so undo cannot redeliver it", async () => {
  const { app, call, create, DB } = setup();
  const { id, messages } = await create();
  const claim = { app: "demo", login: "sender", chat: id, message: messages[0].id };
  assert.equal((await call("/runner/claim", "runner", "POST", claim)).status, 200);
  assert.equal((await app("sender", "/" + id, "DELETE")).status, 200);
  const result = { ...claim, status: "delivered" };
  assert.equal((await call("/runner/result", "runner", "POST", { ...result, login: "other" })).status, 404);
  assert.equal((await call("/runner/result", "runner", "POST", result)).status, 200);
  assert.equal((await app("sender", "/" + id)).status, 404);
  assert.equal((await app("sender", "/" + id + "/restore", "POST")).status, 200);
  DB.sqlite.exec("UPDATE messages SET claimed_at=1");
  assert.deepEqual((await (await call("/runner/poll", "runner", "POST", { orca: true })).json()).work, []);
  assert.equal((await (await app("sender", "/" + id)).json()).messages[0].status, "delivered");
});

test("issue14 an undo started before expiry cannot restore a chat once R2 purge starts", async () => {
  const { DB, app, create, FEEDBACK } = setup();
  const { id } = await create();
  await app("sender", "/" + id, "DELETE");
  const status: number[] = [];
  const bucket = {
    ...FEEDBACK,
    async delete(keys: string | string[]) {
      // Simulate the clock of a restore request that started before the cron trigger.
      status.push((await app("owner", "/" + id + "/restore", "POST")).status);
      await FEEDBACK.delete(keys);
    },
  };
  const purged = await purgeDeletedChats(DB, bucket, Date.now() + 31 * day);
  assert.deepEqual(status, [410]);
  assert.equal(purged, 1);
});

test("issue14 purged legacy messages cannot reappear on a later import", async () => {
  const { DB, FEEDBACK, app } = setup();
  const id = "fb_0000000000000001";
  const prefix = "apps/demo/users/sender/feedback/chats/" + id + "/";
  const message = "m_0000000000000001";
  await FEEDBACK.put(
    prefix + "m/1000-" + message + ".json",
    JSON.stringify({
      id: message,
      at: 1000,
      text: "Old chat",
      images: 0,
      first: true,
      status: "delivered",
    }),
  );
  await migrate(FEEDBACK, DB);
  assert.equal((await app("sender", "/" + id, "DELETE")).status, 200);
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, Date.now() + 31 * day), 1);
  await migrate(FEEDBACK, DB);
  assert.equal((await app("sender", "/" + id)).status, 404);
});

test("issue14 purge preserves a video still referenced by another chat", async () => {
  const { DB, FEEDBACK, create, app } = setup();
  const a = await create();
  const b = await create();
  await FEEDBACK.put("shared", "video");
  for (const chat of [a, b]) {
    DB.sqlite
      .prepare("INSERT INTO images (message,idx,r2_key,media_type) VALUES (?,1,'shared','video/mp4')")
      .run(chat.messages[0].id);
  }
  for (const chat of [a, b]) {
    await app("sender", "/" + chat.id, "DELETE");
    assert.equal(await purgeDeletedChats(DB, FEEDBACK, Date.now() + 31 * day), 1);
    assert.equal(FEEDBACK.objects.has("shared"), chat === a);
  }
});

test("issue14 cleanup migration starts empty and leaves existing chats alone", () => {
  const migration = "0014_runner_cleanup.sql";
  const { sqlite } = memoryD1(migration);
  sqlite.exec(
    "INSERT INTO chats (id,app,login,kind,title,created_at) VALUES ('existing','demo','sender','agent','A',1)",
  );
  sqlite.exec(readFileSync(new URL("../../migrations/" + migration, import.meta.url), "utf8"));
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS n FROM runner_cleanup").get()?.n, 0);
  assert.equal(sqlite.prepare("SELECT id FROM active_chats").get()?.id, "existing");
});

test("issue14 runner holds through undo and requests cleanup only after purge, with an exact retryable ack", async () => {
  const { DB, FEEDBACK, app, call, create } = setup();
  const { id } = await create();
  const payload = { app: "demo", chat: id };
  const request = (body: unknown) => call("/runner/cleanup", "runner", "POST", body);
  const state = async () => (await request(payload)).json();
  const pending = async () => (await request({ pending: true })).json();
  assert.equal((await call("/runner/cleanup", "caller", "POST", payload)).status, 401);
  assert.deepEqual(await state(), { state: "active" });
  await app("sender", "/" + id, "DELETE");
  assert.deepEqual(await state(), { state: "hold" });
  await app("sender", "/" + id + "/restore", "POST");
  assert.deepEqual(await state(), { state: "active" });
  await app("sender", "/" + id, "DELETE");
  const deleted = Number(DB.sqlite.prepare("SELECT deleted_at FROM chats WHERE id=?").get(id)?.deleted_at);
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, deleted + 30 * day), 0);
  assert.deepEqual(await pending(), { requests: [] });
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, deleted + 30 * day + 1), 1);
  const work = { ...payload, deleted };
  assert.deepEqual(await pending(), { requests: [work] });
  assert.deepEqual(await state(), { state: "purged", deleted });
  assert.equal((await request({ ...payload, ack: deleted - 1 })).status, 409);
  assert.equal((await request({ ...payload, app: "second", ack: deleted })).status, 409);
  for (let i = 0; i < 2; i++) {
    assert.deepEqual(await (await request({ ...payload, ack: deleted })).json(), { state: "acknowledged" });
  }
  assert.deepEqual(await pending(), { requests: [] });
  assert.deepEqual(await state(), { state: "acknowledged" });
});

test("issue14 purge and runner request commit together, and a reused id blocks stale cleanup", async () => {
  const { DB, FEEDBACK, app, call, create } = setup();
  const { id } = await create();
  await app("sender", "/" + id, "DELETE");
  const now = Date.now() + 31 * day;
  DB.sqlite.exec("CREATE TRIGGER refuse BEFORE DELETE ON chats BEGIN SELECT RAISE(ABORT,'retry'); END");
  await assert.rejects(purgeDeletedChats(DB, FEEDBACK, now), /retry/);
  assert.equal(DB.sqlite.prepare("SELECT COUNT(*) AS n FROM runner_cleanup").get()?.n, 0);
  DB.sqlite.exec("DROP TRIGGER refuse");
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, now), 1);
  const ack = DB.sqlite.prepare("SELECT deleted_at FROM runner_cleanup").get()?.deleted_at;
  DB.sqlite
    .prepare("INSERT INTO chats (id,app,login,kind,title,created_at) VALUES (?,'demo','sender','agent','New',?)")
    .run(id, now);
  const request = (body: unknown) => call("/runner/cleanup", "runner", "POST", body);
  assert.deepEqual(await (await request({ pending: true })).json(), { requests: [] });
  assert.equal((await request({ app: "demo", chat: id, ack })).status, 409);
});

test("issue14 only a shipped evaluation for the same run and active chat permits earlier cleanup", async () => {
  const { DB, app, call, create } = setup();
  const { id } = await create();
  const run = id + "_build";
  const lookup = async (target: string) =>
    (await call("/runner/cleanup", "runner", "POST", { app: "demo", chat: id, run: target })).json();
  DB.sqlite
    .prepare(
      "INSERT INTO builder_run_evals (run_id,chat_id,app,repo,actual_agent,actual_model,outcome,code_quality,spec_fit,proof_quality,created_at,updated_at) VALUES (?,?,'demo','example/demo','test','test','blocked',4,4,4,1,2)",
    )
    .run(run, id);
  assert.deepEqual(await lookup(run), { state: "hold" });
  const legacy = id + "-older";
  DB.sqlite.prepare("UPDATE builder_run_evals SET run_id=?, chat_id=?").run(legacy, legacy);
  assert.deepEqual(await lookup(legacy), { state: "hold" });
  DB.sqlite.prepare("UPDATE builder_run_evals SET run_id=?, chat_id=?,outcome='abandoned'").run(run, id);
  assert.deepEqual(await lookup(run), { state: "hold" });
  DB.sqlite.exec("UPDATE builder_run_evals SET outcome='shipped'");
  assert.deepEqual(await lookup(run), { state: "active", shipped: 2 });
  assert.deepEqual(await lookup(id), { state: "active" });
  await app("sender", "/" + id, "DELETE");
  assert.deepEqual(await lookup(run), { state: "hold" });
});

test("issue72 only an app owner can purge the confirmed deletion", async () => {
  const { DB, FEEDBACK, app, call, create, list } = setup();
  const { id } = await create();
  const neighbor = await create();
  const path = "/" + id;
  const purge = path + "/purge";
  assert.equal((await app("owner", purge, "POST", { deletedAt: Date.now() })).status, 404);
  assert.equal((await app("sender", path, "DELETE")).status, 200);

  const deleted = async (who: string) => (await (await app(who, "?deleted=true")).json()).threads[0];
  const ownerRow = await deleted("owner");
  assert.equal(ownerRow.id, id);
  assert.equal(ownerRow.canPurge, true);
  assert.equal((await deleted("sender")).canPurge, false);
  const body = { deletedAt: Date.parse(ownerRow.deletedAt) };
  const token = await issueToken(key, "demo", "Sender", null, Date.now());
  const direct = "/v2/feedback" + purge;
  assert.equal((await call(direct, "wrong-token", "POST", body)).status, 401);
  assert.equal((await call(direct, token, "POST", body)).status, 403);
  assert.equal((await app("other", purge, "POST", body)).status, 403);
  assert.equal((await app("owner", purge, "POST", body, "second")).status, 404);
  assert.equal((await app("owner", purge, "POST", {})).status, 400);
  assert.equal((await app("owner", purge)).status, 404);
  assert.equal((await app("owner", purge, "DELETE")).status, 404);
  assert.equal((await app("owner", purge, "POST", { deletedAt: body.deletedAt - 1 })).status, 404);
  assert.deepEqual(await list("sender"), [id]);
  assert.equal(FEEDBACK.objects.size, 2);

  const prefix = "apps/demo/users/sender/feedback/chats/" + id + "/";
  await FEEDBACK.put(prefix + "m/old.json", "legacy message");
  await FEEDBACK.put(prefix + "agent.json", "legacy agent");
  const ownerToken = await issueToken(key, "demo", "Owner", null, Date.now());
  assert.deepEqual(await (await call(direct, ownerToken, "POST", body)).json(), { ok: true });
  assert.deepEqual(await list("owner"), []);
  assert.equal((await app("sender", path + "/restore", "POST")).status, 410);
  assert.equal((await app("owner", purge, "POST", body)).status, 404);
  assert.equal(DB.sqlite.prepare("SELECT * FROM chats WHERE id=?").get(id), undefined);
  assert.equal(DB.sqlite.prepare("SELECT * FROM messages WHERE chat=?").all(id).length, 0);
  assert.equal(DB.sqlite.prepare("SELECT * FROM images").all().length, 1);
  assert.equal(FEEDBACK.objects.size, 1);
  assert.ok([...FEEDBACK.objects.keys()][0].includes(neighbor.id));
  const cleanup = await call("/runner/cleanup", "runner", "POST", { pending: true });
  assert.deepEqual(await cleanup.json(), { requests: [{ app: "demo", chat: id, deleted: body.deletedAt }] });
});

test("issue72 an interrupted early purge locks out restore and the next sweep finishes it", async (t) => {
  const { DB, FEEDBACK, app, call, create } = setup();
  const { id } = await create();
  const path = "/" + id;
  assert.equal((await app("sender", path, "DELETE")).status, 200);
  const deletedAt = Number(DB.sqlite.prepare("SELECT deleted_at FROM chats WHERE id=?").get(id)?.deleted_at);
  const errors = t.mock.method(console, "error", () => {});
  const offline = t.mock.method(FEEDBACK, "delete", async () => {
    assert.equal((await app("sender", path + "/restore", "POST")).status, 410);
    throw new Error("storage offline");
  });

  assert.equal((await app("owner", path + "/purge", "POST", { deletedAt })).status, 502);
  assert.equal(errors.mock.callCount(), 1);
  assert.equal(FEEDBACK.objects.size, 1);
  const pending = async () => (await call("/runner/cleanup", "runner", "POST", { pending: true })).json();
  assert.deepEqual(await pending(), { requests: [] });
  offline.mock.restore();
  assert.equal(await purgeDeletedChats(DB, FEEDBACK, deletedAt + day), 1);
  assert.equal(FEEDBACK.objects.size, 0);
  assert.deepEqual(await pending(), { requests: [{ app: "demo", chat: id, deleted: deletedAt }] });
});

test("issue72 in-flight agent and changelog uploads discard their bytes when purge wins", async (t) => {
  for (const kind of ["agent", "changelog"]) {
    await t.test(kind, async (t) => {
      const { DB, FEEDBACK, env, app, create } = setup();
      const { id } = await create();
      const path = "/" + id;
      const stored = Promise.withResolvers<void>();
      const resume = Promise.withResolvers<void>();
      const put = FEEDBACK.put.bind(FEEDBACK);
      t.mock.method(FEEDBACK, "put", async (...args: Parameters<R2Bucket["put"]>) => {
        const result = await put(...args);
        stored.resolve();
        await resume.promise;
        return result;
      });
      t.mock.method(console, "error", () => {});
      const send =
        kind === "agent"
          ? app("sender", path, "POST", { text: "A late attachment", images: [picture] })
          : serveFeatureKit(
              new Request("https://kit.example/runner/changelog/media", {
                method: "PUT",
                headers: { Authorization: "Bearer runner", "X-Chat-Id": id, "Content-Type": "image/png" },
                body: "picture",
              }),
              env,
            );

      try {
        await stored.promise;
        assert.equal((await app("sender", path, "DELETE")).status, 200);
        const deletedAt = Number(DB.sqlite.prepare("SELECT deleted_at FROM chats WHERE id=?").get(id)?.deleted_at);
        assert.equal((await app("owner", path + "/purge", "POST", { deletedAt })).status, 200);
      } finally {
        resume.resolve();
      }
      assert.equal((await send).status, kind === "agent" ? 502 : 404);
      assert.equal(FEEDBACK.objects.size, 0);
    });
  }
});

test("issue72 an in-flight public issue screenshot stays inaccessible and is removed if purge wins", async () => {
  const { DB, FEEDBACK, app, call } = setup();
  const stored = Promise.withResolvers<string>();
  const resume = Promise.withResolvers<void>();
  let imageName = "";
  const context = {
    store: senderStore(DB, FEEDBACK, "demo", "guest"),
    login: "guest",
    repo: "example/demo",
    now: Date.now,
    origin: "https://kit.example",
    imagePath: "/images/",
    images: {
      async put(name: string) {
        imageName = name;
        await FEEDBACK.put("images/" + name, "bytes", { customMetadata: ISSUE_IMAGE_METADATA });
      },
    },
    issues: {
      async open() {
        return { number: 1, url: "https://example.org/1" };
      },
      async comment() {
        stored.resolve(imageName);
        await resume.promise;
      },
      async comments() {
        return [];
      },
    },
  };
  const id = await addIssueFeedback(context, null, { text: "Issue", images: [], build: null });
  const path = "/" + id;
  const send = assert.rejects(
    addIssueFeedback(context, id, { text: "A late attachment", images: [picture], build: null }),
    /NOT NULL/,
  );
  try {
    const name = await stored.promise;
    assert.equal((await call("/images/" + name, "")).status, 404);
    assert.equal((await app("guest", path, "DELETE")).status, 200);
    const deletedAt = Number(DB.sqlite.prepare("SELECT deleted_at FROM chats WHERE id=?").get(id)?.deleted_at);
    assert.equal((await app("owner", path + "/purge", "POST", { deletedAt })).status, 200);
    const hidden = await call("/images/" + name, "");
    assert.equal(hidden.status, 404);
    assert.equal(hidden.headers.get("Cache-Control"), "no-store");
  } finally {
    resume.resolve();
  }
  await send;
  assert.equal(FEEDBACK.objects.size, 0);
});

test("issue72 concurrent purges remove a video shared only by the two purging chats", async (t) => {
  const { DB, FEEDBACK, create, app } = setup();
  const chats = [await create(), await create()];
  await FEEDBACK.put("shared", "video");
  for (const chat of chats) {
    DB.sqlite
      .prepare("INSERT INTO images (message,idx,r2_key,media_type) VALUES (?,1,'shared','video/mp4')")
      .run(chat.messages[0].id);
    assert.equal((await app("sender", "/" + chat.id, "DELETE")).status, 200);
  }
  const bothReady = Promise.withResolvers<void>();
  let deletions = 0;
  const remove = FEEDBACK.delete.bind(FEEDBACK);
  t.mock.method(FEEDBACK, "delete", async (keys: string | string[]) => {
    if (++deletions === 2) bothReady.resolve();
    await bothReady.promise;
    await remove(keys);
  });

  const results = await Promise.all(
    chats.map(({ id }) => {
      const deletedAt = Number(DB.sqlite.prepare("SELECT deleted_at FROM chats WHERE id=?").get(id)?.deleted_at);
      return app("owner", "/" + id + "/purge", "POST", { deletedAt });
    }),
  );
  assert.deepEqual(
    results.map((result) => result.status),
    [200, 200],
  );
  assert.equal(FEEDBACK.objects.size, 0);
});
