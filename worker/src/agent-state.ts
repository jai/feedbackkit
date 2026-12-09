/**
 * Explicit state table for deriving a feedback thread's list `agent` state and live `isWorking` freshness.
 * Mirrors `docs/agent-state.md` 1:1 — edit both together.
 */

/** A working flag with no `POST /runner/agent` heartbeat for 12 hours is treated as stale. */
export const WORKING_STALE_MS = 12 * 60 * 60 * 1000;

/**
 * An agent chat's state on the list: working (with what at), waiting on the sender (`needs_you` with `asks: true`),
 * or idle. `queued`, while working: a message waits for the runner or the agent's next turn.
 */
export interface ThreadAgentState {
  state: "working" | "needs_you" | "idle";
  activity: string | null;
  queued?: true;
  asks?: true;
}

/** Minimal agent snapshot required to evaluate list and detail working state. */
export interface AgentStateSnapshot {
  isWorking: boolean;
  activity: string | null;
  updatedAt: number;
  ended?: true;
  asks?: true;
}

/** Inputs to `computeThreadAgentState`. */
export interface AgentStateInput {
  agent: AgentStateSnapshot | null;
  lastSentAt: number | null;
  waiting: boolean;
  now: number;
}

export interface AgentStateFacts {
  ended: boolean;
  asks: boolean;
  workingFresh: boolean;
  waiting: boolean;
  unseen: boolean;
  activity: string | null;
}

export type AgentStateRuleName = "ended" | "asks" | "working" | "queued" | "idle";

export interface AgentStateRule {
  readonly name: AgentStateRuleName;
  matches(facts: AgentStateFacts): boolean;
  result(facts: AgentStateFacts): ThreadAgentState;
}

/**
 * True when the agent reports `isWorking: true`, is not ended, and has reported within `WORKING_STALE_MS`.
 * Used by both list state (`computeThreadAgentState`) and chat detail (`chatView` / ACP).
 */
export function isWorkingFresh(agent: AgentStateSnapshot | null, now: number): boolean {
  return agent?.isWorking === true && agent.ended !== true && now - agent.updatedAt < WORKING_STALE_MS;
}

export function extractAgentStateFacts(input: AgentStateInput): AgentStateFacts {
  const { agent, lastSentAt, waiting, now } = input;
  const ended = agent?.ended === true;
  const unseen = lastSentAt !== null && (agent?.updatedAt ?? 0) < lastSentAt;
  return {
    ended,
    asks: agent?.asks === true,
    workingFresh: isWorkingFresh(agent, now),
    waiting,
    unseen,
    activity: agent?.activity ?? null,
  };
}

/**
 * Ordered state table (first matching rule wins):
 * 1. `ended`   — tidied/read-only chats are always `idle`.
 * 2. `asks`    — explicit unanswered question (`asks: true && !waiting && !unseen`) -> `needs_you` + `asks: true`.
 * 3. `working` — fresh `isWorking: true` heartbeat (`now - updatedAt < WORKING_STALE_MS`) -> `working`.
 * 4. `queued`  — pending/delivering message or user message newer than `agent.updatedAt` -> `working` + `queued: true`.
 * 5. `idle`    — default (including non-asking agent replies and stale `isWorking` flags) -> `idle`.
 */
export const AGENT_STATE_RULES: readonly AgentStateRule[] = [
  {
    name: "ended",
    matches: (f) => f.ended,
    result: () => ({ state: "idle", activity: null }),
  },
  {
    name: "asks",
    matches: (f) => f.asks && !f.waiting && !f.unseen,
    result: () => ({ state: "needs_you", activity: null, asks: true }),
  },
  {
    name: "working",
    matches: (f) => f.workingFresh,
    result: (f) => ({ state: "working", activity: f.activity ?? "Working" }),
  },
  {
    name: "queued",
    matches: (f) => f.waiting || f.unseen,
    result: () => ({ state: "working", activity: null, queued: true }),
  },
  {
    name: "idle",
    matches: () => true,
    result: () => ({ state: "idle", activity: null }),
  },
] as const;

export function computeThreadAgentState(input: AgentStateInput): ThreadAgentState {
  const facts = extractAgentStateFacts(input);
  for (const rule of AGENT_STATE_RULES) {
    if (rule.matches(facts)) {
      return rule.result(facts);
    }
  }
  return { state: "idle", activity: null };
}
