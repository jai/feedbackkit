/**
 * Who set a chat's title, and which writes may change it (docs/worker.md#titles). A chat's title is what the chat is
 * about: set once, then changed only by the sender or at the sender's explicit request. The latest activity belongs on
 * the agent side's `activity` line, which changes freely.
 */

/** `unset`: the title is only the first message's summary. `agent`: an agent named the chat. `user`: the sender did. */
export const TITLE_OWNERS = ["unset", "agent", "user"] as const;
export type TitleOwner = (typeof TITLE_OWNERS)[number];

/**
 * One attempt to change a title.
 * - `agent_set`: an agent's ordinary title (`reply --title`). Names the chat only while nobody has.
 * - `agent_rename`: an agent renames on purpose (`reply --rename`). Never over the sender's own name.
 * - `agent_rename_by_user_request`: an agent renames because the sender asked it to (`--rename-by-user-request`). It
 *   carries the sender's authority, so the name it sets is the sender's.
 * - `user_rename`: the sender renames the chat in the app. Always wins.
 */
export const TITLE_WRITES = ["agent_set", "agent_rename", "agent_rename_by_user_request", "user_rename"] as const;
export type TitleWrite = (typeof TITLE_WRITES)[number];

/**
 * The whole transition table: the owner after each write from each owner, or `null` when the write is refused and
 * the title stays as it is. Every (owner, write) pair is listed, so a new owner or write fails to compile until its
 * row is decided.
 */
export const TITLE_TRANSITIONS: { readonly [O in TitleOwner]: { readonly [W in TitleWrite]: TitleOwner | null } } = {
  unset: { agent_set: "agent", agent_rename: "agent", agent_rename_by_user_request: "user", user_rename: "user" },
  agent: { agent_set: null, agent_rename: "agent", agent_rename_by_user_request: "user", user_rename: "user" },
  user: { agent_set: null, agent_rename: null, agent_rename_by_user_request: "user", user_rename: "user" },
};

export interface TitleState {
  title: string;
  owner: TitleOwner;
}

/** A write's outcome: the title and owner after it, and whether it was taken. A refused write leaves both as they were. */
export interface TitleOutcome extends TitleState {
  accepted: boolean;
}

/** Applies one write through the table. An empty title is never a name, so it is refused from any owner. */
export function applyTitleWrite(current: TitleState, write: TitleWrite, title: string): TitleOutcome {
  const next = TITLE_TRANSITIONS[current.owner][write];
  if (next === null || title.trim() === "") {
    return { ...current, accepted: false };
  }
  return { title, owner: next, accepted: true };
}

/** A stored owner, read leniently: anything unknown counts as set by an agent, so it is never renamed by accident. */
export function titleOwnerOf(value: unknown): TitleOwner {
  return (TITLE_OWNERS as readonly unknown[]).includes(value) ? (value as TitleOwner) : "agent";
}

/** The runner's `title_intent`, to the agent's write it stands for: absent is `agent_set`; `null` when not one of them. */
export function parseTitleIntent(body: unknown): Exclude<TitleWrite, "user_rename"> | null {
  const { title_intent: intent } = (body ?? {}) as Record<string, unknown>;
  switch (intent) {
    case undefined:
    case null:
    case "set":
      return "agent_set";
    case "rename":
      return "agent_rename";
    case "rename_by_user_request":
      return "agent_rename_by_user_request";
    default:
      return null;
  }
}
