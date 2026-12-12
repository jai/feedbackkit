import { isFeedbackId } from "./feedback.ts";

// Never offer a previous deletion while a chat with the same deterministic id exists.
const absent = "NOT EXISTS (SELECT 1 FROM chats WHERE id = runner_cleanup.chat)";

/** Runner bearer only. No paths, message contents or sender identities cross this boundary. */
export async function runnerCleanup(db: D1Database, body: Record<string, unknown> | null, now: number) {
  if (body?.pending === true) {
    const after = typeof body.after === "string" ? body.after : "";
    const { results } = await db
      .prepare(
        "SELECT app, chat, deleted_at AS deleted FROM runner_cleanup" +
          " WHERE acknowledged_at IS NULL AND chat > ? AND " +
          absent +
          " ORDER BY chat LIMIT 50",
      )
      .bind(after)
      .all();
    return Response.json({ requests: results });
  }
  const { app, chat, ack, run } = body ?? {};
  if (typeof app !== "string" || !app || typeof chat !== "string" || !isFeedbackId(chat)) {
    return Response.json({ error: "missing app or chat" }, { status: 400 });
  }
  if (ack !== undefined) {
    if (!Number.isSafeInteger(ack)) {
      return Response.json({ error: "invalid deletion" }, { status: 400 });
    }
    const row = await db
      .prepare(
        "UPDATE runner_cleanup SET acknowledged_at = COALESCE(acknowledged_at, ?)" +
          " WHERE app = ? AND chat = ? AND deleted_at = ? AND " +
          absent +
          " RETURNING chat",
      )
      .bind(now, app, chat, ack)
      .first();
    return row ? Response.json({ state: "acknowledged" }) : Response.json({ error: "stale request" }, { status: 409 });
  }
  // Older hyphenated runs recorded the full run ID in chat_id.
  const target =
    typeof run === "string" && (run === chat || run.startsWith(chat + "_") || run.startsWith(chat + "-")) ? run : "";
  const row = await db
    .prepare(
      "SELECT CASE WHEN c.deleted_at IS NOT NULL OR e.outcome IN ('blocked','abandoned')" +
        " THEN 'hold' ELSE 'active' END AS state, NULL AS deleted," +
        " CASE WHEN e.outcome = 'shipped' THEN e.updated_at END AS shipped FROM chats c" +
        " LEFT JOIN builder_run_evals e ON e.run_id = ? AND e.app = c.app AND e.chat_id IN (c.id, e.run_id)" +
        " WHERE c.id = ? AND c.app = ?" +
        " UNION ALL SELECT CASE WHEN acknowledged_at IS NULL THEN 'purged' ELSE 'acknowledged' END," +
        " deleted_at, NULL FROM runner_cleanup WHERE chat = ? AND app = ? AND " +
        absent,
    )
    .bind(target, chat, app, chat, app)
    .first<{ state: string; deleted: number | null; shipped: number | null }>();
  if (!row) {
    return Response.json({ state: "unknown" });
  }
  if (row.state === "purged") {
    return Response.json({ state: row.state, deleted: row.deleted });
  }
  return Response.json({
    state: row.state,
    ...(row.state === "active" && row.shipped ? { shipped: row.shipped } : {}),
  });
}
