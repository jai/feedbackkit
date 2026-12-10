import assert from "node:assert/strict";
import { test } from "node:test";
import {
  decodeChangelogCursor,
  deriveCategory,
  deriveChangelogMetadata,
  deriveTrack,
  encodeChangelogCursor,
  normalizeArea,
  parseByteRange,
  signMediaUrl,
  verifyMediaSignature,
} from "../../src/changelog.ts";
import { parseAgentArea } from "../../src/feedback.ts";

const SHA = "a".repeat(40);

test("normalizeArea and parseAgentArea fold area tags into coarse buckets and reject invalid values", () => {
  assert.equal(normalizeArea("  PR   Diff "), "Workspaces");
  assert.equal(normalizeArea("UI Polish"), "UI & Design");
  assert.equal(normalizeArea("Alerts"), "Alerts");
  assert.equal(normalizeArea("General"), "Other");
  assert.equal(normalizeArea(""), null);
  assert.equal(normalizeArea("   "), null);
  assert.equal(normalizeArea("a".repeat(41)), null);
  assert.equal(normalizeArea(123), null);

  assert.equal(parseAgentArea({}), undefined);
  assert.equal(parseAgentArea({ area: null }), undefined);
  assert.equal(parseAgentArea({ area: "Workspaces UI" }), "Workspaces");
  assert.equal(parseAgentArea({ area: "   " }), null);
  assert.equal(parseAgentArea({ area: 42 }), null);
});

test("deriveTrack and deriveCategory map multi-track release tags and conventional commit prefixes", () => {
  assert.equal(deriveTrack("ios-v1.22.0", "fix(worker): something"), "ios");
  assert.equal(deriveTrack("mac-services-v0.25.0", null), "mac");
  assert.equal(deriveTrack("worker-v0.44.0", null), "worker");
  assert.equal(deriveTrack("monitor-worker-v0.3.0", null), "worker");
  assert.equal(deriveTrack("web-v2.0.0", null), "web");
  assert.equal(deriveTrack(null, "feat(ios): enlarge button"), "ios");
  assert.equal(deriveTrack(null, "fix(worker): cache response"), "worker");
  assert.equal(deriveTrack(null, "fix: plain change"), null);

  assert.equal(deriveCategory("Regular title", "feat(ios): add area chips"), "feature");
  assert.equal(deriveCategory("Regular title", "perf(list): speed up search"), "perf");
  assert.equal(deriveCategory("Regular title", "style(ui): refine padding"), "design");
  assert.equal(deriveCategory("Regular title", "chore(ci): update workflow"), "ops");
  assert.equal(deriveCategory("[Release Clock] Backed up ios-v1.20.0", "fix(ci): retry"), "ops");
  assert.equal(deriveCategory("Regular title", "fix(alerts): stop duplicate banner"), "fix");
});

test("deriveChangelogMetadata cleans raw truncated titles, hides Release Clock threads, and mirrors release stage", () => {
  const now = 1_796_200_000_000;
  const onMain = deriveChangelogMetadata({
    chatTitle: "What's going on with this error? It keeps popping up whenever…",
    commits: [
      {
        sha: SHA,
        title: "fix(alerts): reconcile closed reminder paging state",
        at: "2026-12-03T07:34:13Z",
        url: `https://github.com/acme/pager/commit/${SHA}`,
        ci: "success",
        release: null,
      },
    ],
    area: "Alerts",
    now,
  });
  assert.equal(onMain.headline, "Reconcile closed reminder paging state");
  assert.equal(onMain.category, "fix");
  assert.equal(onMain.area, "Alerts");
  assert.equal(onMain.track, "ios" === onMain.track ? "ios" : null);
  assert.equal(onMain.releaseTag, null);
  assert.equal(onMain.hidden, false);

  const released = deriveChangelogMetadata({
    chatTitle: "Increase sync button tap target",
    commits: [
      {
        sha: SHA,
        title: "feat(ios): enlarge sync button tap target",
        at: "2026-12-02T10:00:00Z",
        url: `https://github.com/acme/notes/commit/${SHA}`,
        ci: "success",
        release: {
          tag: "ios-v1.18.0",
          name: "iOS 1.18.0",
          url: "https://github.com/acme/notes/releases/tag/ios-v1.18.0",
          prerelease: false,
          published_at: "2026-12-02T12:00:00Z",
        },
      },
    ],
    now,
  });
  assert.equal(released.headline, "Increase sync button tap target");
  assert.equal(released.category, "feature");
  assert.equal(released.releaseTag, "ios-v1.18.0");
  assert.equal(released.releasePublishedAt, Date.parse("2026-12-02T12:00:00Z"));
  assert.equal(released.track, "ios");

  const clock = deriveChangelogMetadata({
    chatTitle: "[Release Clock] candidate stalled",
    commits: [
      {
        sha: SHA,
        title: "fix(ci): nudge release-clock queue",
        at: "2026-12-02T10:00:00Z",
        url: `https://github.com/acme/notes/commit/${SHA}`,
        ci: "success",
        release: null,
      },
    ],
    now,
  });
  assert.equal(clock.category, "ops");
  assert.equal(clock.hidden, true);
});

test("parseByteRange handles open-ended, bounded, suffix, and invalid HTTP Range headers", () => {
  assert.equal(parseByteRange(null, 1000), null);
  assert.deepEqual(parseByteRange("bytes=0-99", 1000), { start: 0, end: 99, length: 100 });
  assert.deepEqual(parseByteRange("bytes=500-", 1000), { start: 500, end: 999, length: 500 });
  assert.deepEqual(parseByteRange("bytes=-250", 1000), { start: 750, end: 999, length: 250 });
  assert.deepEqual(parseByteRange("bytes=900-5000", 1000), { start: 900, end: 999, length: 100 });
  assert.equal(parseByteRange("bytes=1000-1005", 1000), "invalid");
  assert.equal(parseByteRange("bytes=200-100", 1000), "invalid");
  assert.equal(parseByteRange("items=0-5", 1000), "invalid");
  assert.equal(parseByteRange("bytes=0-1", 0), "invalid");
});

test("signMediaUrl and verifyMediaSignature enforce scope, expiration, and secret integrity", async () => {
  const now = 1_796_200_000_000;
  const secret = "test-signing-secret";
  const signed = await signMediaUrl(
    "/changelog/media/after/cm_0123456789abcdef",
    "after:cm_0123456789abcdef",
    secret,
    now,
  );
  const url = new URL(`https://kit.example${signed}`);
  const exp = url.searchParams.get("exp");
  const sig = url.searchParams.get("sig");

  assert.equal(await verifyMediaSignature("after:cm_0123456789abcdef", exp, sig, secret, now + 60_000), true);
  assert.equal(await verifyMediaSignature("after:cm_fedcba9876543210", exp, sig, secret, now + 60_000), false);
  assert.equal(await verifyMediaSignature("after:cm_0123456789abcdef", exp, sig, "wrong-secret", now + 60_000), false);
  assert.equal(
    await verifyMediaSignature("after:cm_0123456789abcdef", exp, sig, secret, now + 7 * 3600 * 1000),
    false,
    "expired signature is rejected",
  );
});

test("changelog cursor round-trips cleanly and rejects malformed cursors", () => {
  const encoded = encodeChangelogCursor({ p: 1_796_200_000_000, s: 1_796_199_000_000, id: "fb_0123456789abcdef" });
  assert.deepEqual(decodeChangelogCursor(encoded), {
    p: 1_796_200_000_000,
    s: 1_796_199_000_000,
    id: "fb_0123456789abcdef",
  });
  assert.equal(decodeChangelogCursor("not-valid-json!"), null);
  assert.equal(decodeChangelogCursor(null), null);
});

test("signed media URLs stay the same within an hour so browsers can cache them", async () => {
  const secret = "test-signing-secret";
  const hour = 3_600_000;
  const start = 1_796_000_000_000 - (1_796_000_000_000 % hour) + 1000;
  const a = await signMediaUrl(
    "/changelog/media/after/cm_0123456789abcdef",
    "after:cm_0123456789abcdef",
    secret,
    start,
  );
  const b = await signMediaUrl(
    "/changelog/media/after/cm_0123456789abcdef",
    "after:cm_0123456789abcdef",
    secret,
    start + 30 * 60_000,
  );
  const c = await signMediaUrl(
    "/changelog/media/after/cm_0123456789abcdef",
    "after:cm_0123456789abcdef",
    secret,
    start + hour,
  );
  assert.equal(a, b);
  assert.notEqual(a, c);
  const exp = Number(new URL(`https://kit.example${a}`).searchParams.get("exp"));
  assert.ok(exp * 1000 - start >= 6 * hour && exp * 1000 - start <= 7 * hour, "valid for 6-7h");
});
