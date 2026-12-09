# Agent State & Needs-You Transitions

Single source of truth for how the FeedbackKit Worker derives a chat's list state (`agent`) and detail `isWorking` flag, and how the Swift client renders status badges and unread replies.

The executable state table lives in [`worker/src/agent-state.ts`](../worker/src/agent-state.ts) (`AGENT_STATE_RULES` and `computeThreadAgentState`). Every Worker consumer (`/feedback`, `/v2/feedback`, `/board.json`, `/about/threads.json`, `/about/status.json`) evaluates the same table.

## Stored Inputs

- `agent.ended`: boolean (`true` when the runner tidied the chat away; read-only).
- `agent.asks`: boolean (`true` only when the agent explicitly asked the sender a question via `asks: true`).
  - Set by `POST /runner/agent` with `asks: true`.
  - Cleared by `POST /runner/agent` with `asks: false` or omitted.
  - Cleared immediately on user reply (`addMessage` strips `asks` from stored `chats.agent` JSON in the same D1 batch as inserting the new message, so a subsequent metadata-only `POST /runner/agent` such as release promotion cannot bump `updatedAt` past `lastSentAt` and resurrect a stale question).
- `agent.isWorking`, `agent.activity`, `agent.updatedAt`: the runner's latest live work state and heartbeat timestamp (epoch ms).
- `waiting`: `true` when any user message in the chat has `status IN ('pending', 'delivering')`.
- `unseen`: `lastSentAt !== null && (agent?.updatedAt ?? 0) < lastSentAt` (a non-failed user message arrived after the agent's last update).
- `workingFresh`: `agent?.isWorking === true && agent.ended !== true && now - agent.updatedAt < WORKING_STALE_MS`.

## Working Heartbeat Staleness (`WORKING_STALE_MS`)

- Threshold: **`12 hours` (`43,200,000 ms`)** (`WORKING_STALE_MS`).
- Active runners report progress on a short cadence while building or reviewing; an `isWorking: true` flag whose `updatedAt` has received no heartbeat for 12 hours is treated as stale (`workingFresh = false`) in both list state (`computeThreadAgentState`) and chat detail (`chatView` / ACP `state_update`).
- This retires orphaned `isWorking: true` rows automatically without mutating historical D1 rows, while leaving generous headroom for long quiet waits or overnight runs.

## State Table (Evaluated Top-to-Bottom)

First matching rule wins:

| Priority | Rule | Condition | Resulting `ThreadAgentState` |
|---|---|---|---|
| 1 | `ended` | `agent?.ended === true` | `{ state: "idle", activity: null }` |
| 2 | `asks` | `agent?.asks === true && !waiting && !unseen` | `{ state: "needs_you", activity: null, asks: true }` |
| 3 | `working` | `workingFresh` (`agent?.isWorking === true && now - agent.updatedAt < WORKING_STALE_MS`) | `{ state: "working", activity: agent.activity ?? "Working" }` |
| 4 | `queued` | `waiting \|\| unseen` | `{ state: "working", activity: null, queued: true }` |
| 5 | `idle` | otherwise | `{ state: "idle", activity: null }` |

### Why There Is No `lastAgentAt >= lastSentAt` Fallback

An earlier pre-`asks` heuristic returned `{ state: "needs_you", activity: null }` whenever the agent spoke last and stopped. Once runners started sending `asks` explicitly, that fallback caused non-asking replies (closed threads, answers, decisions, or shipped notes without commit metadata) to stick permanently in `"Needs you"`.

Current runners always send `asks: true` explicitly when waiting on the sender. Removing the fallback guarantees that `state: "needs_you"` is emitted only for an active, unanswered question (`asks: true`).

## Client Status & Unread Non-Asking Replies

- **Swift `FeedbackStatus`** (`Sources/FeedbackKit/FeedbackStatus.swift`):
  1. `agent.state == .working` → `.queued` or `.building(activity:)`
  2. `agent.state == .needsYou && agent.asks == true` → `.needsYou` (even over shipped stages)
  3. `shipped.stage != nil` → `.released`, `.checksFailed`, `.onMain`, or `.pullRequestOpen`
  4. `agent.state == .idle` or `(agent.state == .needsYou && !agent.asks)` → `.idle` (defense in depth for cached lists or older Workers)
  5. `nil` → no status (public issue chat)
- **Unread non-asking agent reply cue** (`Sources/FeedbackKit/FeedbackUnreadStore.swift`):
  - Each list row also carries optional `lastAgentAt` and `lastSentAt` ISO-8601 timestamps.
  - When a non-ended, non-working, non-`needsYou` thread has a `lastAgentAt` newer than the device's per-thread read watermark, newer than `lastSentAt` (so replies from another device clear it), and newer than the device's initial baseline watermark, FeedbackKit displays an accent-colored **unread dot** (`feedback-row-unread`, VoiceOver `"Unread reply"`) beside the row's status metadata.
  - Opening or replying to the thread clears the unread dot immediately.
