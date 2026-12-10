import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import { test } from "node:test";

import { type FeatureKitEnv, serveFeatureKit } from "../../src/featurekit.ts";

import { memoryBucket, memoryD1 } from "./d1.ts";

const APPS = JSON.stringify({ prhub: { repo: "acme/app", owners: ["octocat"], issues: true } });

function env(): FeatureKitEnv {
  return { FEEDBACK: memoryBucket(), DB: memoryD1(), APPS, CALLER_TOKEN: "caller", RUNNER_TOKEN: "runner" };
}

function fromApp(e: FeatureKitEnv, method: string, path: string, login: string, body?: unknown) {
  return serveFeatureKit(
    new Request(`https://kit.example${path}`, {
      method,
      headers: { Authorization: "Bearer caller", "X-FeedbackKit-App": "prhub", "X-FeedbackKit-Login": login },
      body: body === undefined ? undefined : JSON.stringify(body),
    }),
    e,
  );
}

function agentSide(e: FeatureKitEnv, chat: string, extra: Record<string, unknown>) {
  return serveFeatureKit(
    new Request("https://kit.example/runner/agent", {
      method: "POST",
      headers: { Authorization: "Bearer runner" },
      body: JSON.stringify({
        app: "prhub",
        login: "octocat",
        chat,
        messages: [],
        isWorking: true,
        activity: "Building",
        ...extra,
      }),
    }),
    e,
  );
}

async function titleOf(e: FeatureKitEnv, chat: string): Promise<{ title: string; title_set_by: string }> {
  return (await e.DB.prepare("SELECT title, title_set_by FROM chats WHERE id = ?").bind(chat).first())!;
}

test("a chat's name is set once: the runner's later titles are ignored, the sender's rename wins", async () => {
  const e = env();
  const sent = await fromApp(e, "POST", "/feedback", "octocat", { text: "the toolbar sync button is too small" });
  const chat = ((await sent.json()) as { id: string }).id;
  assert.deepEqual(await titleOf(e, chat), { title: "the toolbar sync button is too small", title_set_by: "unset" });

  // The first title names the chat; the answer says the name as it stands.
  let answer = await agentSide(e, chat, { title: "Bigger sync button" });
  assert.deepEqual(await answer.json(), { ok: true, title: "Bigger sync button", title_set_by: "agent" });

  // A later title is ignored; the activity line still moves.
  answer = await agentSide(e, chat, { title: "Now fixing the tests", activity: "Running tests" });
  assert.deepEqual(await answer.json(), { ok: true, title: "Bigger sync button", title_set_by: "agent" });
  const listed = (await (await fromApp(e, "GET", "/feedback", "octocat")).json()) as {
    threads: { id: string; title: string; agent: { activity: string | null } }[];
  };
  assert.equal(listed.threads[0].title, "Bigger sync button");
  assert.equal(listed.threads[0].agent.activity, "Running tests");

  // The sender renames; an agent's rename does not override it, a rename the sender asked for does.
  const renamed = await fromApp(e, "PATCH", `/feedback/${chat}`, "octocat", { title: "Sync button" });
  assert.equal(renamed.status, 200);
  assert.deepEqual(await titleOf(e, chat), { title: "Sync button", title_set_by: "user" });
  answer = await agentSide(e, chat, { title: "Agent rename", title_intent: "rename" });
  assert.equal(((await answer.json()) as { title: string }).title, "Sync button");
  answer = await agentSide(e, chat, { title: "Sync button, toolbar", title_intent: "rename_by_user_request" });
  assert.deepEqual(await answer.json(), { ok: true, title: "Sync button, toolbar", title_set_by: "user" });

  // Refusals: an unknown intent, an empty rename, another sender's chat.
  assert.equal((await agentSide(e, chat, { title: "X", title_intent: "force" })).status, 400);
  assert.equal((await fromApp(e, "PATCH", `/feedback/${chat}`, "octocat", { title: " " })).status, 400);
  assert.equal((await fromApp(e, "PATCH", `/feedback/${chat}`, "hubot", { title: "Mine" })).status, 403);
  assert.equal((await fromApp(e, "PATCH", "/feedback", "octocat", { title: "No chat" })).status, 404);
  assert.deepEqual(await titleOf(e, chat), { title: "Sync button, toolbar", title_set_by: "user" });
});

test("the coordinator's chat is named from the start", async () => {
  const e = env();
  const sent = await fromApp(e, "POST", "/feedback", "octocat", { text: "triage", coordinator: true });
  const chat = ((await sent.json()) as { id: string }).id;
  assert.deepEqual(await titleOf(e, chat), { title: "Coordinator", title_set_by: "agent" });
  await agentSide(e, chat, { title: "Triage of today's feedback" });
  assert.equal((await titleOf(e, chat)).title, "Coordinator");
});

test("migration 0011: every chat already here counts as named", async () => {
  const db = memoryD1("0011");
  db.sqlite.exec(
    "INSERT INTO chats (id, app, login, kind, title, created_at) VALUES" +
      " ('fb_1111111111111111', 'prhub', 'octocat', 'agent', 'Old name', 1)," +
      " ('fb_2222222222222222', 'prhub', 'octocat', 'issue', 'An issue', 2)",
  );
  db.sqlite.exec(readMigration("0011_title_owner.sql"));
  const rows = db.sqlite.prepare("SELECT id, title, title_set_by FROM chats ORDER BY id").all();
  assert.deepEqual(
    rows.map((row) => ({ ...row })),
    [
      { id: "fb_1111111111111111", title: "Old name", title_set_by: "agent" },
      { id: "fb_2222222222222222", title: "An issue", title_set_by: "agent" },
    ],
  );
  // A chat made after it starts unnamed.
  db.sqlite.exec(
    "INSERT INTO chats (id, app, login, kind, title, created_at) VALUES ('fb_3333333333333333', 'prhub', 'octocat', 'agent', 'New', 3)",
  );
  assert.equal(
    (
      db.sqlite.prepare("SELECT title_set_by FROM chats WHERE id = 'fb_3333333333333333'").get() as {
        title_set_by: string;
      }
    ).title_set_by,
    "unset",
  );
  assert.throws(() => db.sqlite.exec("UPDATE chats SET title_set_by = 'someone' WHERE id = 'fb_3333333333333333'"));
});

function readMigration(name: string): string {
  return readFileSync(new URL(`../../migrations/${name}`, import.meta.url), "utf8");
}
