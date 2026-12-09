import assert from "node:assert/strict";
import { test } from "node:test";
import {
  AGENT_STATE_RULES,
  computeThreadAgentState,
  isWorkingFresh,
  WORKING_STALE_MS,
  type AgentStateSnapshot,
  type ThreadAgentState,
} from "../../src/agent-state.ts";
import { chatView, threadAgentState, type AgentSide } from "../../src/feedback.ts";

const NOW = 1_800_000_000_000;

function makeSnapshot(opts: {
  ended: boolean;
  asks: boolean;
  isWorking: boolean;
  fresh: boolean;
  activity: string | null;
}): AgentStateSnapshot {
  return {
    isWorking: opts.isWorking,
    activity: opts.activity,
    updatedAt: opts.fresh ? NOW - 60_000 : NOW - WORKING_STALE_MS,
    ...(opts.ended ? { ended: true as const } : {}),
    ...(opts.asks ? { asks: true as const } : {}),
  };
}

function expectedState(opts: {
  ended: boolean;
  asks: boolean;
  isWorking: boolean;
  fresh: boolean;
  waiting: boolean;
  unseen: boolean;
  activity: string | null;
}): ThreadAgentState {
  if (opts.ended) {
    return { state: "idle", activity: null };
  }
  if (opts.asks && !opts.waiting && !opts.unseen) {
    return { state: "needs_you", activity: null, asks: true };
  }
  if (opts.isWorking && opts.fresh) {
    return { state: "working", activity: opts.activity ?? "Working" };
  }
  if (opts.waiting || opts.unseen) {
    return { state: "working", activity: null, queued: true };
  }
  return { state: "idle", activity: null };
}

test("AGENT_STATE_RULES covers the full Cartesian matrix of ended/asks/working/fresh/waiting/unseen", () => {
  assert.deepEqual(
    AGENT_STATE_RULES.map((rule) => rule.name),
    ["ended", "asks", "working", "queued", "idle"],
  );

  let cases = 0;
  for (const ended of [false, true]) {
    for (const asks of [false, true]) {
      for (const isWorking of [false, true]) {
        for (const fresh of [false, true]) {
          for (const waiting of [false, true]) {
            for (const unseen of [false, true]) {
              for (const activity of [null, "Running tests"]) {
                const agent = makeSnapshot({ ended, asks, isWorking, fresh, activity });
                const lastSentAt = unseen ? agent.updatedAt + 1_000 : agent.updatedAt - 1_000;
                const got = computeThreadAgentState({ agent, lastSentAt, waiting, now: NOW });
                const want = expectedState({ ended, asks, isWorking, fresh, waiting, unseen, activity });
                assert.deepEqual(
                  got,
                  want,
                  `mismatch for ${JSON.stringify({ ended, asks, isWorking, fresh, waiting, unseen, activity })}`,
                );
                // Non-asking rows must NEVER produce state: "needs_you", even when lastAgentAt >= lastSentAt.
                const viaLegacyWrapper = threadAgentState(
                  { ...agent, messages: [], thread: null },
                  lastSentAt,
                  lastSentAt + 5_000,
                  waiting,
                  NOW,
                );
                assert.deepEqual(viaLegacyWrapper, want);
                if (!asks || ended || waiting || unseen) {
                  assert.notEqual(got.state, "needs_you");
                }
                cases += 1;
              }
            }
          }
        }
      }
    }
  }
  assert.equal(cases, 128);
});

test("working heartbeat staleness expires at exactly WORKING_STALE_MS in both list state and chatView", () => {
  const updatedAt = NOW - WORKING_STALE_MS;
  const justBeforeStale: AgentSide = {
    messages: [{ id: "a1", text: "Checking...", at: new Date(updatedAt + 1).toISOString() }],
    isWorking: true,
    activity: "Reviewing patch",
    thread: null,
    updatedAt: updatedAt + 1,
  };
  const atBoundary: AgentSide = {
    ...justBeforeStale,
    updatedAt,
  };
  const askingAndStaleWorking: AgentSide = {
    ...atBoundary,
    asks: true,
  };

  assert.equal(isWorkingFresh(justBeforeStale, NOW), true);
  assert.equal(isWorkingFresh(atBoundary, NOW), false);
  assert.deepEqual(threadAgentState(justBeforeStale, updatedAt - 5_000, updatedAt + 1, false, NOW), {
    state: "working",
    activity: "Reviewing patch",
  });
  assert.deepEqual(threadAgentState(atBoundary, updatedAt - 5_000, updatedAt, false, NOW), {
    state: "idle",
    activity: null,
  });
  // An open question with a stale working flag stays needs_you on the list, while chatView stops spinning.
  assert.deepEqual(threadAgentState(askingAndStaleWorking, updatedAt - 5_000, updatedAt, false, NOW), {
    state: "needs_you",
    activity: null,
    asks: true,
  });
  const detailFresh = chatView("fb_0123456789abcdef", [], justBeforeStale, true, NOW);
  assert.equal(detailFresh.isWorking, true);
  assert.equal(detailFresh.activity, "Reviewing patch");

  const detailStale = chatView("fb_0123456789abcdef", [], askingAndStaleWorking, true, NOW);
  assert.equal(detailStale.isWorking, false);
  assert.equal(detailStale.activity, null);
});

test("null agent snapshot handles idle, waiting, and unseen user messages cleanly", () => {
  assert.deepEqual(computeThreadAgentState({ agent: null, lastSentAt: null, waiting: false, now: NOW }), {
    state: "idle",
    activity: null,
  });
  assert.deepEqual(computeThreadAgentState({ agent: null, lastSentAt: 1_000, waiting: true, now: NOW }), {
    state: "working",
    activity: null,
    queued: true,
  });
  assert.deepEqual(computeThreadAgentState({ agent: null, lastSentAt: 1_000, waiting: false, now: NOW }), {
    state: "working",
    activity: null,
    queued: true,
  });
});
