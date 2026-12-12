import type { FeedbackStore } from "./feedback.ts";
import { allKeys } from "./migrate.ts";

const UNDO_MS = 30 * 86_400_000;

interface DeletedChat {
  id: string;
  login: string;
  title: string;
  created_at: number;
  deleted_at: number;
}

/** Undo shows only restorable chats, including issue chats. Ownership is scoped to this app. */
export async function deletedThreads(store: FeedbackStore, owner: boolean, now: number) {
  const { results } = await store.db
    .prepare(
      "SELECT id, login, title, created_at, deleted_at FROM chats" +
        " WHERE app = ? AND (login = ? OR ?) AND purge_started_at IS NULL AND deleted_at >= ? ORDER BY deleted_at DESC, id",
    )
    .bind(store.app, store.login, Number(owner), now - UNDO_MS)
    .all<DeletedChat>();
  return results.map((row) => ({
    id: row.id,
    title: row.title,
    sender: row.login,
    createdAt: new Date(row.created_at).toISOString(),
    deletedAt: new Date(row.deleted_at).toISOString(),
  }));
}

/** Classify and mutate in one transaction. Repeating DELETE never renews the undo window. */
export async function changeDeletion(
  store: FeedbackStore,
  chat: string,
  owner: boolean,
  restore: boolean,
  now: number,
): Promise<200 | 403 | 404 | 410> {
  const scope = " WHERE id = ? AND app = ? AND (login = ? OR ?)";
  const args = [chat, store.app, store.login, Number(owner)];
  const [before, write] = await store.db.batch<{ app: string; login: string; deleted_at: number | null }>([
    store.db.prepare("SELECT app, login, deleted_at FROM chats WHERE id = ?").bind(chat),
    restore
      ? store.db
          .prepare(
            "UPDATE chats SET deleted_at = NULL, deleted_by = NULL" +
              scope +
              " AND purge_started_at IS NULL AND deleted_at >= ?",
          )
          .bind(...args, now - UNDO_MS)
      : store.db
          .prepare("UPDATE chats SET deleted_at = ?, deleted_by = ?" + scope + " AND deleted_at IS NULL")
          .bind(now, store.login, ...args),
  ]);
  const row = before.results[0];
  if (!row) {
    // Once purged there is no sender record left. Treat any missing undo target as gone.
    return restore ? 410 : 404;
  }
  if (row.app !== store.app || (!owner && row.login !== store.login)) {
    return 403;
  }
  if (restore && !write.meta.changes) {
    return row.deleted_at === null ? 404 : 410;
  }
  return 200;
}

/** A video may be attached to another chat too. Only the last reference owns its removal. */
async function mediaKeys(db: D1Database, chat: string, deletedAt: number | null) {
  const { results } = await db
    .prepare(
      "WITH target AS (SELECT id FROM chats WHERE id = ? AND deleted_at IS ?)" +
        " SELECT i.r2_key FROM images i JOIN messages m ON m.id = i.message JOIN target ON target.id = m.chat" +
        " WHERE NOT EXISTS (SELECT 1 FROM images other JOIN messages msg ON msg.id = other.message" +
        " WHERE other.r2_key = i.r2_key AND msg.chat != m.chat)" +
        " UNION ALL SELECT r2_key FROM changelog_media JOIN target ON target.id = chat_id",
    )
    .bind(chat, deletedAt)
    .all<{ r2_key: string }>();
  return results.map((row) => row.r2_key);
}

/** Each statement targets the same deletion, even if a second cron already removed it and a send reused the id. */
async function removeRows(db: D1Database, chat: string, deletedAt: number | null) {
  const target = "(SELECT id FROM chats WHERE id = ? AND deleted_at IS ?)";
  const remove = (sql: string) => db.prepare(sql).bind(chat, deletedAt);
  const results = await db.batch([
    // Echo deletes have no undo window and never enqueue a checkout removal.
    remove(
      "INSERT OR REPLACE INTO runner_cleanup (chat, app, deleted_at)" +
        " SELECT id, app, deleted_at FROM chats WHERE id = ? AND deleted_at IS ?" +
        " AND kind = 'agent' AND deleted_at IS NOT NULL AND purge_started_at IS NOT NULL",
    ),
    remove("DELETE FROM builder_run_evals WHERE chat_id = " + target),
    remove("DELETE FROM uploads WHERE message IN (SELECT id FROM messages WHERE chat = " + target + ")"),
    remove("DELETE FROM images WHERE message IN (SELECT id FROM messages WHERE chat = " + target + ")"),
    remove("DELETE FROM messages WHERE chat = " + target),
    remove("DELETE FROM agent_messages WHERE chat = " + target),
    remove("DELETE FROM refs WHERE chat = " + target),
    // Both changelog tables cascade on deletion.
    remove("DELETE FROM chats WHERE id = ? AND deleted_at IS ?"),
  ]);
  // D1 counts cascading changes too. A single primary key can remove at most one chat.
  return results[results.length - 1].meta.changes > 0;
}

/** Only echo apps can forget a sender's chat immediately. */
export async function deleteTestChat(store: FeedbackStore, chat: string): Promise<string[] | null> {
  const found = await store.db
    .prepare("SELECT id FROM active_chats WHERE id = ? AND app = ? AND login = ? AND kind = 'agent'")
    .bind(chat, store.app, store.login)
    .first();
  if (!found) {
    return null;
  }
  const keys = await mediaKeys(store.db, chat, null);
  return (await removeRows(store.db, chat, null)) ? keys : null;
}

/** Bound each hourly sweep. Delete R2 first so a failed sweep retains all keys for retry. */
export async function purgeDeletedChats(db: D1Database, bucket: R2Bucket, now: number): Promise<number> {
  const { results } = await db
    .prepare(
      "UPDATE chats SET purge_started_at = COALESCE(purge_started_at, ?)" +
        " WHERE id IN (SELECT id FROM chats WHERE deleted_at < ? ORDER BY deleted_at LIMIT 50)" +
        " RETURNING id, app, login, kind, deleted_at",
    )
    .bind(now, now - UNDO_MS)
    .all<{ id: string; app: string; login: string; kind: string; deleted_at: number }>();
  let purged = 0;
  const failures: unknown[] = [];
  for (const row of results) {
    try {
      // The legacy importer can recreate a chat from its pre-D1 messages. Only remove this chat's
      // message and agent JSON here. Attachment ownership is checked separately in D1.
      const folder = row.kind === "issue" ? "issues" : "chats";
      const prefix = `apps/${row.app}/users/${row.login}/feedback/${folder}/${row.id}/`;
      const legacy = await allKeys(bucket, prefix + "m/");
      const keys = await mediaKeys(db, row.id, row.deleted_at);
      keys.push(...legacy, prefix + (row.kind === "issue" ? "chat.json" : "agent.json"));
      for (let i = 0; i < keys.length; i += 1000) {
        await bucket.delete(keys.slice(i, i + 1000));
      }
      if (await removeRows(db, row.id, row.deleted_at)) {
        purged++;
      }
    } catch (error) {
      failures.push(error);
    }
  }
  if (failures.length) {
    console.error(JSON.stringify({ event: "chats_purged", purged, failed: failures.length }));
    throw failures[0];
  }
  return purged;
}
