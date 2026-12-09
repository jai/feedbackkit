import assert from "node:assert/strict";
import { test } from "node:test";
import { BOARD_COLUMNS, classifyBoardCard, shippedSummary } from "../../src/board.ts";
import { parseFeedbackInput, WORKING_STALE_MS, type AgentSide } from "../../src/feedback.ts";
import type { Shipped } from "../../src/shipped.ts";

const SHA_1 = "a".repeat(40);
const SHA_2 = "b".repeat(40);
const REPO_URL = "https://github.com/acme/notes";

function makeShipped(opts: {
  released?: boolean;
  mixedRelease?: boolean;
  ci?: "pending" | "success" | "failure" | null;
  prState?: "open" | "merged" | "closed";
  commits?: boolean;
}): Shipped {
  const release = { tag: "v1.4.0", name: "v1.4.0", url: `${REPO_URL}/releases/tag/v1.4.0`, prerelease: false };
  const commits =
    opts.commits === false
      ? []
      : opts.mixedRelease
        ? [
            {
              sha: SHA_2,
              title: "fix: second",
              at: null,
              url: `${REPO_URL}/commit/${SHA_2}`,
              ci: opts.ci ?? "success",
              release: null,
            },
            {
              sha: SHA_1,
              title: "fix: first",
              at: null,
              url: `${REPO_URL}/commit/${SHA_1}`,
              ci: "success" as const,
              release,
            },
          ]
        : [
            {
              sha: SHA_1,
              title: "fix: ship it",
              at: null,
              url: `${REPO_URL}/commit/${SHA_1}`,
              ci: opts.ci ?? "success",
              release: opts.released ? release : null,
            },
          ];
  const prs = opts.prState
    ? [
        {
          number: 12,
          title: "Add dark theme",
          url: `${REPO_URL}/pull/12`,
          state: opts.prState,
          ci: opts.ci ?? "pending",
        },
      ]
    : [];
  return { commits, prs };
}

function makeAgent(overrides: Partial<AgentSide> = {}): AgentSide {
  return {
    messages: [],
    isWorking: false,
    activity: null,
    thread: null,
    updatedAt: 2_000,
    ...overrides,
  };
}

test("BOARD_COLUMNS defines the five Kanban columns in workflow order", () => {
  assert.deepEqual(
    BOARD_COLUMNS.map((c) => c.id),
    ["needs_you", "working", "on_main", "released", "done"],
  );
});

test("shippedSummary distinguishes released, on_main, open PR, and CI status", () => {
  assert.deepEqual(shippedSummary(null), { stage: null, releases: [], ci: null });

  const released = shippedSummary(makeShipped({ released: true }));
  assert.equal(released.stage, "released");
  assert.equal(released.releases.length, 1);
  assert.equal(released.releases[0].tag, "v1.4.0");
  assert.equal(released.ci, "success");

  const mixed = shippedSummary(makeShipped({ mixedRelease: true, ci: "failure" }));
  assert.equal(mixed.stage, "on_main", "an unreleased commit keeps the chat on_main even if an older commit shipped");
  assert.equal(mixed.releases.length, 1);
  assert.equal(mixed.ci, "failure");

  const prOnly = shippedSummary(makeShipped({ commits: false, prState: "open", ci: "pending" }));
  assert.equal(prOnly.stage, "pr_open");
  assert.equal(prOnly.ci, "pending");

  const mergedPr = shippedSummary(makeShipped({ commits: false, prState: "merged", ci: "success" }));
  assert.equal(mergedPr.stage, "on_main");
});

test("classifyBoardCard routes active work, open questions, shipped stages, and idle/ended/issue chats cleanly", () => {
  const now = 3_000;
  // Active builder work beats prior shipped commits.
  const working = classifyBoardCard({
    kind: "agent",
    agent: makeAgent({ isWorking: true, activity: "Running tests" }),
    shipped: makeShipped({ released: true }),
    lastSentAt: 1_000,
    lastAgentAt: 1_500,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(working.column, "working");
  assert.equal(working.substatus, "working");
  assert.equal(working.activity, "Running tests");

  // Stale working flag (>= WORKING_STALE_MS without heartbeat) retires to released/done instead of staying working.
  const staleWorking = classifyBoardCard({
    kind: "agent",
    agent: makeAgent({ isWorking: true, activity: "Reviewing patch" }),
    shipped: makeShipped({ released: true }),
    lastSentAt: 1_000,
    lastAgentAt: 1_500,
    waiting: false,
    latestUserFailed: false,
    now: 2_000 + WORKING_STALE_MS,
  });
  assert.equal(staleWorking.column, "released");
  assert.equal(staleWorking.substatus, "released");

  // Pending message puts the chat in working with queued substatus.
  const queued = classifyBoardCard({
    kind: "agent",
    agent: null,
    shipped: null,
    lastSentAt: 1_000,
    lastAgentAt: null,
    waiting: true,
    latestUserFailed: false,
    now,
  });
  assert.equal(queued.column, "working");
  assert.equal(queued.substatus, "queued");

  // Open question puts the chat in needs_you even when a previous commit already released.
  const asks = classifyBoardCard({
    kind: "agent",
    agent: makeAgent({ asks: true }),
    shipped: makeShipped({ released: true }),
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(asks.column, "needs_you");
  assert.equal(asks.substatus, "asks");
  assert.equal(asks.asks, true);

  // Agent replied without asking and without shipping: settled in done/idle (never sticky needs_you).
  const nonAskingReply = classifyBoardCard({
    kind: "agent",
    agent: makeAgent(),
    shipped: null,
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(nonAskingReply.column, "done");
  assert.equal(nonAskingReply.substatus, "idle");

  // Open builder PR awaits owner review in needs_you.
  const openPr = classifyBoardCard({
    kind: "agent",
    agent: makeAgent(),
    shipped: makeShipped({ commits: false, prState: "open" }),
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(openPr.column, "needs_you");
  assert.equal(openPr.substatus, "pr_open");

  // Commit on main with passing CI -> on_main.
  const onMain = classifyBoardCard({
    kind: "agent",
    agent: makeAgent(),
    shipped: makeShipped({ released: false, ci: "success" }),
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(onMain.column, "on_main");
  assert.equal(onMain.substatus, "on_main");

  // Commit on main with failing CI -> on_main with checks_failed substatus.
  const checksFailed = classifyBoardCard({
    kind: "agent",
    agent: makeAgent(),
    shipped: makeShipped({ released: false, ci: "failure" }),
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(checksFailed.column, "on_main");
  assert.equal(checksFailed.substatus, "checks_failed");

  // Ended chat that already released stays in released.
  const endedReleased = classifyBoardCard({
    kind: "agent",
    agent: makeAgent({ ended: true }),
    shipped: makeShipped({ released: true }),
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(endedReleased.column, "released");
  assert.equal(endedReleased.substatus, "released");

  // Ended chat with nothing shipped goes to done.
  const endedPlain = classifyBoardCard({
    kind: "agent",
    agent: makeAgent({ ended: true }),
    shipped: null,
    lastSentAt: 1_000,
    lastAgentAt: 1_800,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(endedPlain.column, "done");
  assert.equal(endedPlain.substatus, "ended");

  // Public GitHub issue chat goes to done with issue substatus.
  const issue = classifyBoardCard({
    kind: "issue",
    agent: null,
    shipped: null,
    lastSentAt: 1_000,
    lastAgentAt: null,
    waiting: false,
    latestUserFailed: false,
    now,
  });
  assert.equal(issue.column, "done");
  assert.equal(issue.substatus, "issue");
});

test("parseFeedbackInput accepts optional boolean coordinator flag and rejects non-boolean values", () => {
  assert.equal(parseFeedbackInput({ text: "Check release queue", coordinator: true })?.coordinator, true);
  assert.equal(parseFeedbackInput({ text: "Regular feedback", coordinator: false })?.coordinator, undefined);
  assert.equal(parseFeedbackInput({ text: "Bad flag", coordinator: "yes" }), null);
});
