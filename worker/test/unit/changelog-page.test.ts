import assert from "node:assert/strict";
import { test } from "node:test";
import vm from "node:vm";
import { changelogHtmlResponse, changelogSigninUrl } from "../../src/changelog.ts";

// Runs the /changelog page's own inline script against a minimal DOM and a stubbed fetch, so the tests check the
// shipped client code rather than a copy of it.

class StubEl {
  textContent = "";
  innerHTML = "";
  className = "";
  href = "";
  value = "";
  style: Record<string, string> = {};
  dataset: Record<string, string> = {};
  scrolled = 0;
  private classes = new Set<string>();
  private listeners = new Map<string, Array<(e: unknown) => void>>();
  classList = {
    add: (c: string) => this.classes.add(c),
    remove: (c: string) => this.classes.delete(c),
    contains: (c: string) => this.classes.has(c),
  };
  id: string;
  constructor(id: string) {
    this.id = id;
  }
  addEventListener(type: string, fn: (e: unknown) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn]);
  }
  querySelectorAll() {
    return [];
  }
  setAttribute() {}
  removeAttribute() {}
  getAttribute() {
    return null;
  }
  scrollIntoView() {
    this.scrolled += 1;
  }
}

interface PageRun {
  el: (id: string) => StubEl;
  requests: string[];
}

async function runPage(opts: {
  signinUrl?: string;
  origin?: string;
  hash?: string;
  respond: (url: string) => { status: number; body?: unknown };
}): Promise<PageRun> {
  const html = await changelogHtmlResponse(opts.signinUrl).text();
  const script = /<script>([\s\S]*)<\/script>/.exec(html)?.[1];
  assert.ok(script, "inline script");
  const staticIds = new Set([...html.split("<script>")[0].matchAll(/\bid="([^"]+)"/g)].map((m) => m[1]));
  const signin = /data-signin-url="([^"]*)"/.exec(html)?.[1] ?? "";
  const els = new Map<string, StubEl>();
  const el = (id: string) => {
    let found = els.get(id);
    if (!found) {
      found = new StubEl(id);
      els.set(id, found);
    }
    return found;
  };
  const origin = opts.origin ?? "https://worker.example.com";
  const location = {
    href: `${origin}/changelog${opts.hash ?? ""}`,
    origin,
    search: "",
    hash: opts.hash ?? "",
  };
  const requests: string[] = [];
  const document = {
    body: { dataset: { signinUrl: signin } },
    documentElement: new StubEl("html"),
    getElementById: (id: string) =>
      staticIds.has(id) || el("timelineRoot").innerHTML.includes(`id="${id}"`) ? el(id) : null,
    querySelectorAll: () => [],
    addEventListener() {},
  };
  const context = vm.createContext({
    window: {
      location,
      history: { replaceState() {} },
      matchMedia: () => ({ matches: false }),
      addEventListener() {},
    },
    document,
    localStorage: { getItem: () => null, setItem() {} },
    navigator: {},
    URL,
    URLSearchParams,
    setTimeout: () => 0,
    clearTimeout() {},
    fetch: async (url: string) => {
      requests.push(url);
      const { status, body } = opts.respond(url);
      return { status, ok: status >= 200 && status < 300, json: async () => body };
    },
  });
  vm.runInContext(script, context);
  // Let load()'s fetch and json promises settle.
  for (let i = 0; i < 5; i++) {
    await new Promise((resolve) => setImmediate(resolve));
  }
  return { el, requests };
}

function entry(chatId: string, extra: Record<string, unknown> = {}) {
  return {
    chat_id: chatId,
    app: "notes",
    headline: `Headline ${chatId}`,
    summary: null,
    category: "fix",
    area: null,
    release_tag: null,
    track: null,
    grade: null,
    platform: null,
    shipped_at: 1_796_000_000_000,
    builder_agent: null,
    builder_model: null,
    commits: [],
    prs: [],
    before_media: [],
    after_media: [],
    has_media: false,
    ...extra,
  };
}

function payload(entries: unknown[], focus: unknown = null) {
  return {
    total_count: 300,
    apps: [],
    tracks: [],
    categories: [],
    areas: [],
    releases: [],
    lead_time_summary: null,
    entries,
    next_cursor: "next",
    focus_entry: focus,
  };
}

test("401 clears the Loading pill and links to the configured sign-in origin", async () => {
  const page = await runPage({
    signinUrl: "https://signin.example.com/anything",
    hash: "#fb_0123456789abcdef",
    respond: () => ({ status: 401 }),
  });
  assert.equal(page.el("summaryBadge").textContent, "Sign in required");
  assert.notEqual(page.el("countStatus").textContent, "Loading…");
  assert.ok(page.el("authBox").classList.contains("open"));
  assert.equal(page.el("signinLink").href, "https://signin.example.com/changelog#fb_0123456789abcdef");
  assert.equal(page.el("signinLink").style.display, "");
});

test("401 without a sign-in origin (or on that origin) shows the message without a link", async () => {
  for (const opts of [{}, { signinUrl: "https://worker.example.com" }, { signinUrl: "not a url" }]) {
    const page = await runPage({ ...opts, respond: () => ({ status: 401 }) });
    assert.equal(page.el("summaryBadge").textContent, "Sign in required");
    assert.equal(page.el("signinLink").style.display, "none");
    assert.ok(page.el("authBox").classList.contains("open"));
  }
});

test("a server error replaces the Loading pill", async () => {
  const page = await runPage({ respond: () => ({ status: 500 }) });
  assert.equal(page.el("summaryBadge").textContent, "Couldn't load");
  assert.match(page.el("countStatus").textContent, /HTTP 500/);
});

test("a #chat link asks for that entry first and renders it on top, then scrolls to it", async () => {
  const target = "fb_00000000000000ff";
  const page = await runPage({
    hash: `#${target}`,
    respond: () => ({
      status: 200,
      body: payload([entry("fb_0000000000000001"), entry("fb_0000000000000002")], entry(target)),
    }),
  });
  assert.equal(page.requests.length, 1);
  assert.equal(new URL(page.requests[0], "https://x.example").searchParams.get("focus"), target);
  const html = page.el("timelineRoot").innerHTML;
  const at = html.indexOf(`id="${target}"`);
  assert.ok(at >= 0, "linked entry rendered");
  assert.ok(at < html.indexOf('id="fb_0000000000000001"'), "linked entry comes before the page");
  assert.ok(html.indexOf('id="linked-entry"') < at);
  assert.equal(page.el(target).scrolled, 1);
});

test("a #chat already on the first page is not duplicated", async () => {
  const target = "fb_0000000000000002";
  const page = await runPage({
    hash: `#${target}`,
    respond: () => ({ status: 200, body: payload([entry("fb_0000000000000001"), entry(target)], null) }),
  });
  const html = page.el("timelineRoot").innerHTML;
  assert.equal(html.split(`id="${target}"`).length, 2);
  assert.ok(!html.includes('id="linked-entry"'));
});

test("release anchors are not sent as focus, and no hash sends none", async () => {
  for (const hash of ["", "#rel-notes-v1.2.0"]) {
    const page = await runPage({ hash, respond: () => ({ status: 200, body: payload([]) }) });
    assert.equal(new URL(page.requests[0], "https://x.example").searchParams.get("focus"), null);
  }
});

test("cards show three media tiles and keep the rest inert behind +N more", async () => {
  const media = Array.from({ length: 10 }, (_, i) => ({
    id: `cm_${i}`,
    side: "after",
    kind: "image",
    url: `/m/${i}`,
    caption: null,
    width: 1179,
    height: 2556,
  }));
  const page = await runPage({
    respond: () => ({
      status: 200,
      body: payload([entry("fb_0000000000000001", { after_media: media, has_media: true })]),
    }),
  });
  const html = page.el("timelineRoot").innerHTML;
  const [shown, hidden] = html.split("<template>");
  assert.equal(shown.match(/<img /g)?.length, 3);
  assert.equal(hidden.match(/<img /g)?.length, 7);
  assert.match(html, /\+7 more/);
  assert.match(shown, /width="1179" height="2556"/);
});

test("changelogSigninUrl keeps only an http(s) origin", () => {
  assert.equal(changelogSigninUrl("https://signin.example.com/path?q=1"), "https://signin.example.com");
  assert.equal(changelogSigninUrl("javascript:alert(1)"), "");
  assert.equal(changelogSigninUrl("__SIGNIN_URL__"), "");
  assert.equal(changelogSigninUrl(undefined), "");
});

test("issue99 follow-up permalinks open the full entry and its board link opens the parent", async () => {
  const parent = "fb_0123456789abcdef";
  const target = parent + "_lint";
  const page = await runPage({
    hash: `#${target}`,
    respond: () => ({ status: 200, body: payload([entry(parent)], entry(target, { parent_chat_id: parent })) }),
  });
  assert.equal(new URL(page.requests[0], "https://x.example").searchParams.get("focus"), target);
  const html = page.el("timelineRoot").innerHTML;
  assert.ok(html.includes(`id="${target}"`));
  assert.ok(html.includes(`data-copy-anchor="${target}"`));
  assert.ok(html.includes(`href="/board?app=notes&chat=${parent}"`));
});
