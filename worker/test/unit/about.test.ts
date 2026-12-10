import assert from "node:assert/strict";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import { aboutResponse, modelLabel } from "../../src/about.ts";
import { aboutThreadsHtmlResponse } from "../../src/tracker.ts";

test("modelLabel names a model from its id alone", () => {
  for (const [model, want] of [
    ["claude-opus-5-5", "Opus 5.5"],
    ["claude-fable-5-2", "Fable 5.2"],
    ["claude-opus-5-5[1m]", "Opus 5.5"],
    ["claude-haiku-4-5-20251001", "Haiku 4.5"],
    ["gemini-4-neon-high", "Gemini 4 Neon High"],
    ["gemini-3.1-pro", "Gemini 3.1 Pro"],
    ["opus", "Opus"],
    ["", ""],
    [undefined, ""],
  ] as const) {
    assert.equal(modelLabel(model), want, String(model));
  }
});

// The pages must get a model's name from the status the runner pushes.
test("the dashboard and the tracker have no model name of their own", async () => {
  for (const page of [aboutResponse(), aboutThreadsHtmlResponse()]) {
    const named = (await page.text()).match(/.*\b(?:Fable|Opus|Sonnet|Haiku|Gemini)\b.*/g) ?? [];
    assert.deepEqual(named, []);
  }
});

test("the Tab 1 box shows the reported model, or the role alone", async () => {
  const html = await aboutResponse().text();
  const source = ["clipSvg", "coordinatorTitle"].map((name) => {
    const found = html.match(new RegExp(`function ${name}\\([\\s\\S]*?\\n\\}`));
    assert.ok(found, `expected ${name} in the page`);
    return found[0];
  });
  const title = (rex: unknown): unknown => runInNewContext(`${source.join("\n")}\ncoordinatorTitle(rex)`, { rex });

  assert.equal(title({ coordinator_label: "Opus 5.5" }), "Opus 5.5 Coordinator");
  assert.equal(title({ coordinator_label: "Gemini 4 Neon High" }), "Gemini 4 Neon High");
  assert.equal(title({ coordinator_label: "" }), "Coordinator");
  assert.equal(title({}), "Coordinator");
  assert.equal(title(null), "Coordinator");
});
