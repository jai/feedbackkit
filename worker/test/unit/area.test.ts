import assert from "node:assert/strict";
import { test } from "node:test";
import {
  AREA_NORMALIZATION_RULES,
  CANONICAL_AREAS,
  compareAreas,
  normalizeArea,
  OTHER_AREA,
  type AreaNormalizationRule,
} from "../../src/area.ts";

test("normalizeArea preserves canonical coarse buckets case-insensitively and rejects invalid inputs", () => {
  for (const area of CANONICAL_AREAS) {
    assert.equal(normalizeArea(area), area);
    assert.equal(normalizeArea(`  ${area.toLowerCase()}  `), area);
    assert.equal(normalizeArea(area.toUpperCase()), area);
  }
  assert.equal(normalizeArea(null), null);
  assert.equal(normalizeArea(undefined), null);
  assert.equal(normalizeArea(123), null);
  assert.equal(normalizeArea(""), null);
  assert.equal(normalizeArea("   \t\n  "), null);
  assert.equal(normalizeArea("a".repeat(41)), null);
});

test("normalizeArea folds free-form variants, punctuation, and compound names into coarse buckets", () => {
  // Release & CI beats trailing UI/ops tokens.
  assert.equal(normalizeArea("CI"), "Release & CI");
  assert.equal(normalizeArea("ci/cd"), "Release & CI");
  assert.equal(normalizeArea("CI & Releases"), "Release & CI");
  assert.equal(normalizeArea("Release Ops"), "Release & CI");
  assert.equal(normalizeArea("Release Clock"), "Release & CI");
  assert.equal(normalizeArea("Mac UI CI"), "Release & CI");
  assert.equal(normalizeArea("TestFlight Packaging"), "Release & CI");

  // Feedback
  assert.equal(normalizeArea("Feedback"), "Feedback");
  assert.equal(normalizeArea("FeedbackKit"), "Feedback");
  assert.equal(normalizeArea("Changelog"), "Feedback");
  assert.equal(normalizeArea("Kanban Board"), "Feedback");

  // Alerts
  assert.equal(normalizeArea("Alerts"), "Alerts");
  assert.equal(normalizeArea("Push Notifications"), "Alerts");
  assert.equal(normalizeArea("Monitors"), "Alerts");
  assert.equal(normalizeArea("Daily Reminders"), "Alerts");

  // Threads beats trailing UI suffix.
  assert.equal(normalizeArea("Threads"), "Threads");
  assert.equal(normalizeArea("Threads UI"), "Threads");
  assert.equal(normalizeArea("Thread Status"), "Threads");
  assert.equal(normalizeArea("Ask AI"), "Threads");
  assert.equal(normalizeArea("Questions"), "Threads");
  assert.equal(normalizeArea("Live Status"), "Threads");

  // Workspaces covers repos, folders, and pull-request review surfaces.
  assert.equal(normalizeArea("Workspaces"), "Workspaces");
  assert.equal(normalizeArea("Workspaces UI"), "Workspaces");
  assert.equal(normalizeArea("  PR   Diff "), "Workspaces");
  assert.equal(normalizeArea("PR-List"), "Workspaces");
  assert.equal(normalizeArea("PR Detail"), "Workspaces");
  assert.equal(normalizeArea("Code Reviews"), "Workspaces");

  // Settings
  assert.equal(normalizeArea("Settings"), "Settings");
  assert.equal(normalizeArea("Preferences"), "Settings");
  assert.equal(normalizeArea("Auth"), "Settings");
  assert.equal(normalizeArea("Onboarding & Auth"), "Settings");
  assert.equal(normalizeArea("Billing"), "Settings");

  // Stability
  assert.equal(normalizeArea("Stability"), "Stability");
  assert.equal(normalizeArea("Sync"), "Stability");
  assert.equal(normalizeArea("Offline Mode"), "Stability");
  assert.equal(normalizeArea("Architecture"), "Stability");
  assert.equal(normalizeArea("Crash Recovery"), "Stability");

  // UI & Design
  assert.equal(normalizeArea("UI Polish"), "UI & Design");
  assert.equal(normalizeArea("Design"), "UI & Design");
  assert.equal(normalizeArea("Navigation"), "UI & Design");
  assert.equal(normalizeArea("Search"), "UI & Design");
  assert.equal(normalizeArea("Foldable UI"), "UI & Design");
  assert.equal(normalizeArea("macOS Layout"), "UI & Design");
  assert.equal(normalizeArea("Dark Mode"), "UI & Design");
});

test("normalizeArea avoids partial-word false positives and falls back unknown tags to Other", () => {
  // "mail" must not match "ai"; "decision" must not match "ci".
  assert.equal(normalizeArea("Mail Delivery"), OTHER_AREA);
  assert.equal(normalizeArea("Decision Log"), OTHER_AREA);
  assert.equal(normalizeArea("General"), OTHER_AREA);
  assert.equal(normalizeArea("Misc"), OTHER_AREA);
  assert.equal(normalizeArea("Uncategorized"), OTHER_AREA);
  assert.equal(normalizeArea("Experimental Sandbox"), OTHER_AREA);
  assert.equal(normalizeArea("!!!"), OTHER_AREA);
});

test("normalizeArea supports custom extensible rule overrides", () => {
  const customRules: readonly AreaNormalizationRule[] = [
    { area: "Feedback", tokens: ["telemetry"] },
    ...AREA_NORMALIZATION_RULES,
  ];
  assert.equal(normalizeArea("Telemetry", customRules), "Feedback");
  assert.equal(normalizeArea("Telemetry"), OTHER_AREA);
});

test("compareAreas sorts alphabetically case-insensitively with Other always last", () => {
  const input = ["Workspaces", "Other", "alerts", "UI & Design", "Other", "Release & CI", "Feedback"];
  const sorted = [...input].sort(compareAreas);
  assert.deepEqual(sorted, ["alerts", "Feedback", "Release & CI", "UI & Design", "Workspaces", "Other", "Other"]);
});
