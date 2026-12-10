import assert from "node:assert/strict";
import { test } from "node:test";
import { worldviewResponse } from "../../src/worldview.ts";

test("worldviewResponse renders all three bands, four laws, and inline glossary definitions", async () => {
  const res = worldviewResponse();
  assert.equal(res.status, 200);
  assert.match(res.headers.get("Content-Type") ?? "", /^text\/html/);

  const html = await res.text();
  assert.match(html, /30-Second Mental Model/);
  assert.match(html, /What Is Here · Spatial Anchor/);
  assert.match(html, /How This World Works · 4 Laws/);
  assert.match(html, /Where We Stopped · Goal Stack/);
  assert.match(html, /Copy Resume Prompt/);

  // Consistent uppercase LAW 1..4 badges.
  for (const n of [1, 2, 3, 4]) {
    assert.match(html, new RegExp(`<span class="law-idx">LAW ${n}</span>`));
  }

  // Current system concepts present (D1 store, /board, /changelog, sync-releases, Agent Pager relationship).
  assert.match(html, /\/board/);
  assert.match(html, /\/changelog/);
  assert.match(html, /sync-releases/);
  assert.match(html, /Agent Pager/);
  assert.match(html, /AgentChatKit/);
  assert.match(html, /feedbackkit-runner/);
  assert.match(html, /data-term="runner"/);
  assert.match(html, /data-term="orchestrator"/);

  // Mechanism strips must wrap cleanly instead of clipping horizontally with white-space: nowrap.
  const mechBlock = html.match(/\.mech\s*\{[^}]*\}/);
  assert.ok(mechBlock, "expected .mech CSS rule");
  assert.match(mechBlock[0], /flex-wrap:\s*wrap/);
  assert.doesNotMatch(mechBlock[0], /white-space:\s*nowrap/);

  // Every inline data-term attribute must resolve to a key in TERMS.
  const termsMatch = html.match(/const TERMS = \{([\s\S]*?)\n\};/);
  assert.ok(termsMatch, "expected TERMS dictionary");
  const definedKeys = new Set<string>();
  for (const m of termsMatch[1].matchAll(/^\s*(?:"([^"]+)"|([A-Za-z0-9_]+))\s*:/gm)) {
    definedKeys.add(m[1] ?? m[2]);
  }
  const usedKeys = [...html.matchAll(/data-term="([^"]+)"/g)].map((m) => m[1]);
  assert.ok(usedKeys.length > 0, "expected inline .term spans");
  for (const key of usedKeys) {
    assert.ok(definedKeys.has(key), `missing TERMS definition for data-term="${key}"`);
  }
});

test("worldviewResponse stays public-safe and free of stale migration details", async () => {
  const html = await worldviewResponse().text();
  const forbidden = [
    /FeedbackKit chats are not Agent Pager threads/i,
    /\brex-runner\b/,
    /\bOrca\b/,
    /rex-apps\.json/,
    /Fable 5\.2/,
    /Library\/Application Support/,
    // A numbered machine name, such as my-mac-03.
    /\b[a-z]+(?:-[a-z]+)+-\d{2}\b/i,
    /\/Users\//,
    /@[a-z0-9.-]+\.[a-z]{2,}/i,
  ];
  for (const pattern of forbidden) {
    assert.doesNotMatch(html, pattern, `unexpected stale or private string matching ${pattern}`);
  }
  // No site is named but the SVG namespace's, so no private domain needs to be listed here.
  const sites = html.match(/\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:com|net|org|dev|io|app|ai)\b/gi) ?? [];
  assert.deepEqual([...new Set(sites)], ["www.w3.org"]);
});
