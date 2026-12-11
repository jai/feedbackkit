import assert from "node:assert/strict";

import { test } from "node:test";

import {
  addFeedback,
  builderStatusOf,
  changePending,
  feedbackChat,
  feedbackList,
  type FeedbackStore,
  parseAgentSide,
  parseFeedbackInput,
  renameChat,
  runnerAgent,
  runnerClaim,
  runnerPoll,
  runnerResult,
  senderStore,
} from "../../src/feedback.ts";

import { memoryBucket, memoryD1 } from "./d1.ts";

/** One sender's store on an in-memory D1 and R2. */
function memoryStore(): FeedbackStore {
  return senderStore(memoryD1(), memoryBucket(), "prhub", "octocat");
}

const PNG = "iVBORw0KGgoAAAANSUhEUg==";

test("new feedback waits for the runner: the chat works and the builder is offline until a poll", async () => {
  const store = memoryStore();
  const input = parseFeedbackInput({
    text: "Bigger clock",
    build: "180",
    images: [{ media_type: "image/png", data: PNG }],
  })!;
  const chat = (await addFeedback(store, null, input, 1_000))!;
  assert.equal((await feedbackList(store, 2_000)).threads[0].title, "Bigger clock");
  assert.deepEqual(
    (await feedbackList(store, 2_000)).threads[0].agent,
    { state: "working", activity: null, queued: true },
    "a message waiting for the runner shows on the list as queued",
  );
  const waiting = (await feedbackChat(store, chat, 2_000))!;
  assert.deepEqual(
    waiting.messages.map(({ role, text, images }) => ({ role, text, images })),
    [{ role: "you", text: "Bigger clock", images: 1 }],
  );
  assert.equal(waiting.isWorking, true);
  assert.equal(waiting.builderOnline, false);
  assert.equal(waiting.costCents, null);
  const work = await runnerPoll(store, true, 3_000);
  assert.deepEqual(
    work.map(({ chat: id, first }) => ({ id, first })),
    [{ id: chat, first: true }],
  );
  assert.equal((await feedbackChat(store, chat, 4_000))!.activity, "Starting");
  assert.equal((await feedbackList(store, 3_000 + 91_000)).builderOnline, false, "a runner quiet for 90 s is offline");
  assert.equal(await addFeedback(store, "fb_0000000000000000", input, 5_000), null, "a reply to no chat");
});

test("a later message in a chat goes to its agent, not a new one, and says so while it waits", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "Bigger clock" })!, 1_000))!;
  const [first] = await runnerPoll(store, true, 2_000);
  await runnerClaim(store, chat, first.message, 2_001);
  assert.equal(await runnerResult(store, chat, first.message, true, null), 200);
  assert.equal(await addFeedback(store, chat, parseFeedbackInput({ text: "And bolder" })!, 3_000), chat);
  const work = await runnerPoll(store, true, 3_500);
  assert.deepEqual(
    work.map(({ chat: id, first: isFirst }) => ({ id, isFirst })),
    [{ id: chat, isFirst: false }],
  );
  assert.equal((await feedbackChat(store, chat, 4_000))!.activity, "Passing your message to the agent");
  assert.equal((await feedbackList(store, 4_000)).threads.length, 1, "still one chat");
});

test("a message is claimed once, with its screenshots, then reported on", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(
    store,
    null,
    parseFeedbackInput({ text: "Bigger clock", images: [{ media_type: "image/png", data: PNG }] })!,
    1_000,
  ))!;
  const [work] = await runnerPoll(store, true, 2_000);
  const claimed = await runnerClaim(store, chat, work.message, 3_000);
  assert.ok(claimed.ok);
  assert.deepEqual(claimed.images, [{ media_type: "image/png", data: PNG }]);
  assert.equal(claimed.title, "Bigger clock");
  assert.deepEqual(await runnerClaim(store, chat, work.message, 3_001), { ok: false, status: 409 });
  assert.deepEqual(await runnerPoll(store, true, 3_002), [], "a claimed message leaves the queue");
  assert.equal(await runnerResult(store, chat, work.message, false, "the clone failed"), 200);
  assert.equal(await runnerResult(store, chat, work.message, true, null), 409);
  const failed = (await feedbackChat(store, chat, 4_000))!;
  assert.equal(failed.problem, "the clone failed");
  assert.equal(failed.isWorking, false);
});

test("a claim that loses the race to another is refused", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "x" })!, 1_000))!;
  const [work] = await runnerPoll(store, true, 2_000);
  const both = await Promise.all([
    runnerClaim(store, chat, work.message, 3_000),
    runnerClaim(store, chat, work.message, 3_000),
  ]);
  assert.deepEqual(both.map((one) => one.ok).sort(), [false, true]);
  assert.deepEqual(
    both.find((one) => !one.ok),
    { ok: false, status: 409 },
  );
});

test("the chat is Jai's messages and the agent's in time order, working until the agent's turn ends", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(
    store,
    null,
    parseFeedbackInput({ text: "Bigger clock" })!,
    Date.parse("2026-11-09T10:00:00Z"),
  ))!;
  const [work] = await runnerPoll(store, true, Date.parse("2026-11-09T10:00:05Z"));
  await runnerClaim(store, chat, work.message, Date.parse("2026-11-09T10:00:06Z"));
  await runnerResult(store, chat, work.message, true, null);
  const delivered = (await feedbackChat(store, chat, Date.parse("2026-11-09T10:00:07Z")))!;
  assert.equal(delivered.isWorking, true, "delivered, and the runner has not looked since");
  const side = parseAgentSide(
    {
      messages: [{ id: "a1", text: "On it.", at: "2026-11-09T10:00:20Z" }],
      isWorking: true,
      activity: "Running tests",
      thread: { host: "build-mac", id: "orca-claude:abc" },
    },
    Date.parse("2026-11-09T10:00:30Z"),
  )!;
  assert.equal(await runnerAgent(store, chat, side), 200);
  const working = (await feedbackChat(store, chat, Date.parse("2026-11-09T10:00:31Z")))!;
  assert.deepEqual(
    working.messages.map(({ role, text }) => `${role}: ${text}`),
    ["you: Bigger clock", "agent: On it."],
  );
  assert.equal(working.activity, "Running tests");
  assert.deepEqual(working.thread, { host: "build-mac", id: "orca-claude:abc" });
  await runnerAgent(store, chat, {
    ...side,
    isWorking: false,
    activity: null,
    updatedAt: Date.parse("2026-11-09T10:01:00Z"),
  });
  const done = (await feedbackChat(store, chat, Date.parse("2026-11-09T10:01:01Z")))!;
  assert.equal(done.isWorking, false);
  assert.equal(done.activity, null);
  const reply = await addFeedback(
    store,
    chat,
    parseFeedbackInput({ text: "And the badge" })!,
    Date.parse("2026-11-09T10:02:00Z"),
  );
  assert.equal(reply, chat);
  const [next] = await runnerPoll(store, true, Date.parse("2026-11-09T10:02:01Z"));
  assert.equal(next.first, false);
  assert.equal(
    (await feedbackChat(store, chat, Date.parse("2026-11-09T10:02:02Z")))!.messages.at(-1)!.text,
    "And the badge",
  );
});

test("a message the runner took and never reported on fails after 15 minutes, and is not sent again", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "x" })!, 1_000))!;
  const [work] = await runnerPoll(store, true, 2_000);
  await runnerClaim(store, chat, work.message, 3_000);
  const stuck = (await feedbackChat(store, chat, 3_000 + 15 * 60_000 + 1))!;
  assert.match(stuck.problem ?? "", /stopped while passing this on/);
  assert.equal(stuck.isWorking, false);
});

test("a claim the runner never confirmed is offered again once its 5-minute lease runs out; a confirmed one is not", async () => {
  const store = memoryStore();
  const lease = 5 * 60_000;
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "Bigger clock" })!, 1_000))!;
  const [work] = await runnerPoll(store, true, 2_000);
  assert.equal((await runnerClaim(store, chat, work.message, 3_000)).ok, true);
  assert.deepEqual(await runnerPoll(store, true, 3_000 + lease), [], "not offered while the lease holds");
  assert.equal((await runnerClaim(store, chat, work.message, 3_000 + lease)).ok, false, "nor claimed again");
  const again = await runnerPoll(store, true, 3_000 + lease + 1);
  assert.deepEqual(
    again.map((one) => one.message),
    [work.message],
    "offered again once the claim's answer was lost",
  );
  assert.equal((await runnerClaim(store, chat, work.message, 3_000 + lease + 1)).ok, true, "and claimed again");
  assert.equal(await runnerResult(store, chat, work.message, true, null), 200);
  assert.deepEqual(await runnerPoll(store, true, 3_000 + 3 * lease), [], "a confirmed message is not offered");
  assert.deepEqual(
    await runnerClaim(store, chat, work.message, 3_000 + 3 * lease),
    { ok: false, status: 409 },
    "nor claimed again",
  );

  await addFeedback(store, chat, parseFeedbackInput({ text: "And bolder" })!, 10_000_000);
  const [late] = await runnerPoll(store, true, 10_000_001);
  await runnerClaim(store, chat, late.message, 10_000_002);
  assert.deepEqual(
    await runnerPoll(store, true, 10_000_002 + 15 * 60_000 + 1),
    [],
    "once the chat says it failed, it is not offered again",
  );
});

test("each sender message keeps its persisted delivery state until the runner reports its outcome", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "Bigger clock" })!, 1_000))!;
  assert.equal((await feedbackChat(store, chat, 1_001))!.messages[0].status, "pending");
  const [work] = await runnerPoll(store, true, 2_000);
  await runnerClaim(store, chat, work.message, 3_000);
  const stuck = (await feedbackChat(store, chat, 3_000 + 15 * 60_000 + 1))!;
  assert.match(stuck.problem ?? "", /stopped while passing this on/);
  assert.equal(stuck.messages[0].status, "delivering", "the view's timeout is not a delivery receipt");
  await runnerResult(store, chat, work.message, true, null);
  assert.equal((await feedbackChat(store, chat, 4_000))!.messages[0].status, "delivered");

  await addFeedback(store, chat, parseFeedbackInput({ text: "And bolder" })!, 5_000);
  const [next] = await runnerPoll(store, true, 6_000);
  await runnerClaim(store, chat, next.message, 7_000);
  await runnerResult(store, chat, next.message, false, "the thread closed");
  assert.equal((await feedbackChat(store, chat, 8_000))!.messages.at(-1)!.status, "failed");
});

test("the list says why the builder is offline: the runner's Mac, or a runner gone quiet", async () => {
  const store = memoryStore();
  assert.deepEqual((await feedbackList(store, 1_000)).builderStatus, {
    online: false,
    lastPollAt: null,
    detail: "The runner has never polled.",
  });
  await runnerPoll(store, false, 1_000, "orca worktree ps: Could not connect to the remote Orca runtime");
  assert.deepEqual((await feedbackList(store, 2_000)).builderStatus, {
    online: false,
    lastPollAt: new Date(1_000).toISOString(),
    detail: "orca worktree ps: Could not connect to the remote Orca runtime",
  });
  await runnerPoll(store, true, 3_000, "ignored when Orca answers");
  assert.deepEqual((await feedbackList(store, 4_000)).builderStatus, {
    online: true,
    lastPollAt: new Date(3_000).toISOString(),
    detail: null,
  });
  assert.equal(
    builderStatusOf({ at: 3_000, orca: true }, 3_000 + 120_000).detail,
    "The runner has not polled for 120 s.",
  );
  await runnerPoll(store, false, 5_000, "x".repeat(500));
  assert.equal((await feedbackList(store, 5_000)).builderStatus.detail?.length, 200);
});

test("a tidied chat is read-only, and its failed reply never leaves the row queued", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "Bigger clock" })!, 1_000))!;
  const [work] = await runnerPoll(store, true, 2_000);
  await runnerClaim(store, chat, work.message, 3_000);
  await runnerResult(store, chat, work.message, true, null);
  const done = { messages: [{ id: "a1", text: "Done.", at: new Date(4_000).toISOString() }], isWorking: false };
  await runnerAgent(store, chat, parseAgentSide({ ...done, activity: null }, 5_000)!);

  await addFeedback(store, chat, parseFeedbackInput({ text: "One more thing" })!, 90_000_000);
  const [reply] = await runnerPoll(store, true, 90_000_001);
  await runnerClaim(store, chat, reply.message, 90_000_002);
  await runnerResult(
    store,
    chat,
    reply.message,
    false,
    "This chat was tidied away after a day with nothing left to do.",
  );
  const failed = (await feedbackList(store, 90_000_003)).threads[0];
  assert.equal(failed.agent?.state, "idle", "a failed reply is not queued and does not revive needs_you");
  assert.equal(failed.ended, undefined, "not ended until the runner says so");

  await runnerAgent(store, chat, parseAgentSide({ ...done, activity: null, ended: true }, 90_000_004)!);
  assert.equal((await feedbackList(store, 90_000_005)).threads[0].ended, true);
  assert.equal((await feedbackChat(store, chat, 90_000_005))!.ended, true);
  assert.equal(parseAgentSide({ ...done, activity: null, ended: "yes" }, 0), null, "ended is a boolean");
});

test("a question the agent asks shows as needs you until the sender answers or the agent takes it back", async () => {
  const store = memoryStore();
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: "Bigger clock" })!, 1_000))!;
  const [work] = await runnerPoll(store, true, 2_000);
  await runnerClaim(store, chat, work.message, 3_000);
  await runnerResult(store, chat, work.message, true, null);
  const row = async (now: number) => (await feedbackList(store, now)).threads[0].agent;
  const chatSeq = async () =>
    (await store.db.prepare("SELECT seq FROM chats WHERE id = ?").bind(chat).first<{ seq: number }>())!.seq;
  const question = { id: "a1", text: "Which screen?", at: new Date(4_000).toISOString() };
  const working = { messages: [question], isWorking: true, activity: "Building" };

  // Asked while the builder works on: the row needs the sender, the open chat still says working.
  await runnerAgent(store, chat, parseAgentSide({ ...working, asks: true }, 5_000)!);
  assert.deepEqual(await row(6_000), { state: "needs_you", activity: null, asks: true });
  assert.equal((await feedbackChat(store, chat, 6_000))!.isWorking, true);

  // The sender answers: the question is closed, though the runner has not posted since.
  const seq = await chatSeq();
  await addFeedback(store, chat, parseFeedbackInput({ text: "The lock screen" })!, 7_000);
  assert.deepEqual(await row(8_000), { state: "working", activity: "Building" });
  const [answer] = await runnerPoll(store, true, 9_000);
  await runnerClaim(store, chat, answer.message, 10_000);
  await runnerResult(store, chat, answer.message, true, null);

  // A new question, then a post without one: the latest post decides, and each change moves the chat on.
  await runnerAgent(store, chat, parseAgentSide({ ...working, isWorking: false, activity: null, asks: true }, 11_000)!);
  assert.deepEqual(await row(12_000), { state: "needs_you", activity: null, asks: true });
  const asked = await chatSeq();
  assert.ok(asked > seq);
  await runnerAgent(store, chat, parseAgentSide(working, 13_000)!);
  assert.deepEqual(await row(14_000), { state: "working", activity: "Building" });
  assert.ok((await chatSeq()) > asked, "taking a question back is a change");

  // Closing / non-asking reply with title update clears needs_you to idle and reports lastAgentAt + lastSentAt.
  const closing = {
    messages: [question, { id: "a2", text: "Closed — keeping existing rule.", at: new Date(15_000).toISOString() }],
    isWorking: false,
    activity: null,
  };
  await runnerAgent(store, chat, parseAgentSide(closing, 16_000)!, "Closed: keeping existing rule");
  const closedThread = (await feedbackList(store, 17_000)).threads[0];
  assert.equal(closedThread.title, "Closed: keeping existing rule");
  assert.deepEqual(closedThread.agent, { state: "idle", activity: null });
  assert.equal(closedThread.lastAgentAt, new Date(15_000).toISOString());
  assert.equal(closedThread.lastSentAt, new Date(7_000).toISOString());

  // Answering an open question also clears stored `asks` in chats.agent so a metadata-only update cannot revive it.
  await runnerAgent(store, chat, parseAgentSide({ ...closing, asks: true }, 18_000)!);
  assert.deepEqual(await row(19_000), { state: "needs_you", activity: null, asks: true });
  await addFeedback(store, chat, parseFeedbackInput({ text: "We are good" })!, 20_000);
  const storedAfterReply = await store.db
    .prepare("SELECT agent FROM chats WHERE id = ?")
    .bind(chat)
    .first<{ agent: string }>();
  assert.equal(JSON.parse(storedAfterReply!.agent).asks, undefined, "user reply strips stored asks immediately");
  assert.deepEqual(await row(21_000), { state: "working", activity: null, queued: true });
});

test("the list returns each chat's title and full initial message, and runner updates keep the initial message", async () => {
  const store = memoryStore();
  const initialText =
    "Make the sync button bigger on the toolbar.\n\n" +
    "Right now I keep missing it one-handed and tapping the filter icon next to it by mistake.";
  const chat = (await addFeedback(store, null, parseFeedbackInput({ text: initialText })!, 1_000))!;
  const screenshotOnly = (await addFeedback(
    store,
    null,
    parseFeedbackInput({ text: "", images: [{ media_type: "image/png", data: PNG }] })!,
    2_000,
  ))!;

  // Follow-up message must never overwrite initialMessage.
  await addFeedback(store, chat, parseFeedbackInput({ text: "Also add extra spacing." })!, 3_000);

  const listed = (await feedbackList(store, 4_000)).threads;
  const textRow = listed.find((t) => t.id === chat)!;
  const imageRow = listed.find((t) => t.id === screenshotOnly)!;
  assert.equal(textRow.title, "Make the sync button bigger on the toolbar.");
  assert.equal(textRow.initialMessage, initialText);
  assert.equal(imageRow.title, "Screenshot");
  assert.equal("initialMessage" in imageRow, false, "screenshot-only feedback omits initialMessage");

  // Runner sets a concise description/title when the worker starts; initialMessage stays verbatim.
  const side = parseAgentSide({ messages: [], isWorking: true, activity: "Planning" }, 5_000)!;
  assert.equal(await runnerAgent(store, chat, side, "Increase toolbar sync button size"), 200);
  const updated = (await feedbackList(store, 6_000)).threads.find((t) => t.id === chat)!;
  assert.equal(updated.title, "Increase toolbar sync button size");
  assert.equal(updated.initialMessage, initialText);

  // A second title without a rename is a no-op: the name stays, and nothing moves.
  const seqOf = async () =>
    (await store.db.prepare("SELECT seq FROM chats WHERE id = ?").bind(chat).first<{ seq: number }>())!.seq;
  const seqBefore = await seqOf();
  assert.equal(await runnerAgent(store, chat, side, "Increase sync button tap target"), 200);
  assert.equal(await seqOf(), seqBefore, "a refused title is not a change");
  const kept = (await feedbackList(store, 6_500)).threads.find((t) => t.id === chat)!;
  assert.equal(kept.title, "Increase toolbar sync button size");
  assert.equal(kept.initialMessage, initialText);

  // An agent's deliberate rename takes, and moves the chat on.
  const renamedBy = async (title: string, write: "agent_rename" | "agent_rename_by_user_request") =>
    runnerAgent(store, chat, side, title, undefined, undefined, undefined, write);
  assert.equal(await renamedBy("Increase sync button tap target", "agent_rename"), 200);
  assert.equal(await seqOf(), seqBefore + 1);
  assert.equal(
    (await feedbackList(store, 6_600)).threads.find((t) => t.id === chat)!.title,
    "Increase sync button tap target",
  );

  // The sender's rename wins: an agent's rename after it changes nothing; one the sender asked for does.
  assert.equal(await renameChat(store, chat, { title: "  Sync  button " }), 200);
  assert.equal(await renamedBy("Agent's idea", "agent_rename"), 200);
  assert.equal(await runnerAgent(store, chat, side, "Agent's other idea"), 200);
  assert.equal((await feedbackList(store, 6_700)).threads.find((t) => t.id === chat)!.title, "Sync button");
  assert.equal(await renamedBy("Sync button (toolbar)", "agent_rename_by_user_request"), 200);
  assert.equal((await feedbackList(store, 6_800)).threads.find((t) => t.id === chat)!.title, "Sync button (toolbar)");
  assert.equal(await renamedBy("Agent's idea", "agent_rename"), 200);
  assert.equal(
    (await feedbackList(store, 6_900)).threads.find((t) => t.id === chat)!.title,
    "Sync button (toolbar)",
    "a name the sender asked for is the sender's",
  );
  assert.equal(await renameChat(store, chat, { title: "" }), 400);
  assert.equal(await renameChat(store, chat, { title: 7 }), 400);
  assert.equal(await renameChat(store, "fb_0000000000000000", { title: "Nope" }), 404);

  // Editing a pending first message updates initialMessage in the list.
  const [first] = await runnerPoll(store, true, 7_000);
  assert.equal(first.chat, chat);
  assert.equal(
    await changePending(store, chat, first.message, { text: "Updated initial request\nWith details." }),
    true,
  );
  const edited = (await feedbackList(store, 8_000)).threads.find((t) => t.id === chat)!;
  assert.equal(edited.initialMessage, "Updated initial request\nWith details.");
});
