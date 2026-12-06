/**
 * 1-screen cognitive reorientation & mental-model snapshot (`GET /about/worldview`),
 * linked from `/about`, `/board`, and `/changelog`. Implements the 3-band worldview
 * framework: Endsley's 3-level Situation Awareness (What is here → How it works →
 * What happens next), Altmann & Trafton Memory for Goals, Parnin & Rugaber Resumption
 * Cues, and zero-exit inline hover/tap term definitions.
 */

const WORLDVIEW_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>FeedbackKit — 30-Second Mental Model</title>
<style>
  :root {
    --bg: #f6f4ef;
    --surface: #fffdf9;
    --surface-2: #efece5;
    --border: #d6d1c7;
    --border-strong: #8a8378;
    --text: #1f2328;
    --text-dim: #4b5159;
    --accent: #1f4fbf;
    --accent-soft: rgba(31, 79, 191, 0.10);
    --live: #1d6b4a;
    --live-soft: rgba(29, 107, 74, 0.11);
    --idle: #9a4a00;
    --idle-soft: rgba(154, 74, 0, 0.11);
    --unbuilt: #7a7368;
    --tip-bg: #222529;
    --tip-fg: #dcdfe3;
    --mono: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace;
    --sans: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", sans-serif;
  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-theme="light"]) {
      --bg: #1a1c1f;
      --surface: #222529;
      --surface-2: #2b2f34;
      --border: #3a3f46;
      --border-strong: #7d848d;
      --text: #dcdfe3;
      --text-dim: #aab0b8;
      --accent: #8db4ff;
      --accent-soft: rgba(141, 180, 255, 0.14);
      --live: #7fd3a8;
      --live-soft: rgba(127, 211, 168, 0.14);
      --idle: #f0b35a;
      --idle-soft: rgba(240, 179, 90, 0.14);
      --unbuilt: #8e96a0;
      --tip-bg: #efece5;
      --tip-fg: #1f2328;
    }
  }
  :root[data-theme="dark"] {
    --bg: #1a1c1f;
    --surface: #222529;
    --surface-2: #2b2f34;
    --border: #3a3f46;
    --border-strong: #7d848d;
    --text: #dcdfe3;
    --text-dim: #aab0b8;
    --accent: #8db4ff;
    --accent-soft: rgba(141, 180, 255, 0.14);
    --live: #7fd3a8;
    --live-soft: rgba(127, 211, 168, 0.14);
    --idle: #f0b35a;
    --idle-soft: rgba(240, 179, 90, 0.14);
    --unbuilt: #8e96a0;
    --tip-bg: #efece5;
    --tip-fg: #1f2328;
  }
  html { -webkit-text-size-adjust: 100%; text-size-adjust: 100%; }
  :root[data-size="large"] { font-size: 118%; }
  :root[data-size="huge"] { font-size: 136%; }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    font-family: var(--sans);
    font-size: 1.0625rem;
    line-height: 1.5;
    color: var(--text);
    background-color: var(--bg);
    background-image: none;
    -webkit-font-smoothing: antialiased;
  }
  em, i { font-style: normal; font-weight: 600; }
  p, li { max-width: 68ch; }
  a:focus-visible, button:focus-visible { outline: 3px solid var(--accent); outline-offset: 2px; }
  .page {
    max-width: 76rem;
    width: 100%;
    margin: 0 auto;
    padding: 0.6rem max(1rem, env(safe-area-inset-right, 0px)) 0.6rem max(1rem, env(safe-area-inset-left, 0px));
    min-height: 100vh;
    display: flex;
    flex-direction: column;
    gap: 0.52rem;
  }
  header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem 0.65rem;
    padding-bottom: 0.45rem;
    border-bottom: 1px solid var(--border);
  }
  .title-wrap { display: flex; align-items: baseline; gap: 0.5rem; flex-wrap: wrap; min-width: 0; }
  h1 { margin: 0; font-size: 1.25rem; font-weight: 650; line-height: 1.2; }
  .tag {
    font-size: 0.78rem;
    font-weight: 600;
    padding: 0.12rem 0.46rem;
    border-radius: 6px;
    border: 1px solid var(--accent);
    color: var(--accent);
    background: var(--accent-soft);
  }
  .nav { display: flex; gap: 0.35rem; align-items: center; flex-wrap: wrap; min-width: 0; }
  .size-group {
    display: inline-flex;
    border: 1px solid var(--border-strong);
    border-radius: 8px;
    overflow: hidden;
    background: var(--surface);
  }
  .size-group button.btn {
    border: none;
    border-right: 1px solid var(--border);
    border-radius: 0;
    padding: 0.24rem 0.48rem;
  }
  .size-group button.btn:last-child { border-right: none; }
  a.btn, button.btn {
    font-family: var(--sans);
    font-size: 0.82rem;
    font-weight: 500;
    min-height: 2rem;
    padding: 0.24rem 0.6rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--surface);
    color: var(--text);
    text-decoration: none;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    white-space: nowrap;
  }
  @media (max-width: 860px) {
    a.btn, button.btn { min-height: 2.5rem; padding: 0.35rem 0.7rem; font-size: 0.88rem; }
  }
  a.btn:hover, button.btn:hover { border-color: var(--accent); color: var(--accent); }
  button.btn.primary, button.btn[aria-expanded="true"], button.btn[aria-pressed="true"] {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--accent);
    font-weight: 650;
  }

  /* Inline hover/tap glossary terms */
  .term {
    border-bottom: 2px dotted var(--accent);
    cursor: help;
    color: var(--text);
    position: relative;
  }
  .term:focus { outline: 3px solid var(--accent); border-radius: 3px; }
  #termTip {
    position: fixed;
    z-index: 999;
    max-width: 24rem;
    padding: 0.7rem 0.9rem;
    border-radius: 8px;
    background: var(--tip-bg);
    color: var(--tip-fg);
    font-size: 0.92rem;
    line-height: 1.48;
    box-shadow: 0 8px 24px rgba(0,0,0,0.28);
    pointer-events: none;
    display: none;
  }
  #termTip strong { display: block; font-family: var(--mono); font-size: 0.88rem; margin-bottom: 0.2rem; }

  /* Collapsible Terms drawer */
  .terms-drawer {
    display: none;
    background: var(--surface);
    border: 1px solid var(--accent);
    border-radius: 10px;
    padding: 0.85rem 1rem;
  }
  .terms-drawer.open { display: block; }
  .terms-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(17rem, 1fr));
    gap: 0.7rem 1.1rem;
    font-size: 0.92rem;
    margin: 0;
  }
  .terms-grid dt { font-family: var(--mono); font-size: 0.88rem; font-weight: 700; color: var(--accent); }
  .terms-grid dd { margin: 0.18rem 0 0; color: var(--text-dim); }

  .band {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 0.62rem 0.88rem;
    min-width: 0;
    max-width: 100%;
  }
  .band-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.35rem;
    margin-bottom: 0.44rem;
  }
  .band-label {
    font-size: 0.92rem;
    font-weight: 650;
    color: var(--text);
    display: flex;
    align-items: center;
    gap: 0.45rem;
  }
  .step-num {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.38rem;
    height: 1.38rem;
    border-radius: 6px;
    background: var(--accent-soft);
    color: var(--accent);
    font-weight: 700;
    font-size: 0.84rem;
  }
  .band-note { font-size: 0.84rem; color: var(--text-dim); }

  .spine-wrap { overflow-x: auto; -webkit-overflow-scrolling: touch; max-width: 100%; }
  svg.spine { display: block; width: 100%; min-width: 700px; height: auto; }
  .sp-box { fill: var(--surface-2); stroke: var(--border-strong); stroke-width: 1.8; rx: 8; }
  .sp-box.live { stroke: var(--live); fill: var(--live-soft); }
  .sp-box.idle { stroke: var(--idle); fill: var(--idle-soft); }
  .sp-box.unbuilt { stroke: var(--unbuilt); stroke-dasharray: 4 3; fill: var(--surface); }
  .sp-title { font-family: var(--sans); font-size: 13.5px; font-weight: 700; fill: var(--text); }
  .sp-sub { font-family: var(--sans); font-size: 11.2px; fill: var(--text-dim); }
  .sp-arrow { stroke: var(--border-strong); stroke-width: 2; fill: none; }
  .sp-arrow.hot { stroke: var(--accent); }
  .sp-arrow.dim { stroke: var(--unbuilt); stroke-dasharray: 4 3; }

  .laws { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0.55rem; }
  @media (max-width: 860px) { .laws { grid-template-columns: 1fr; } }
  .law {
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 0.62rem 0.78rem;
    background: var(--surface);
    display: flex;
    flex-direction: column;
    gap: 0.36rem;
    min-width: 0;
  }
  .law-top { display: flex; align-items: baseline; gap: 0.45rem; }
  .law-idx {
    font-size: 0.75rem;
    font-weight: 700;
    letter-spacing: 0.02em;
    color: var(--accent);
    background: var(--accent-soft);
    padding: 0.1rem 0.42rem;
    border-radius: 5px;
    flex-shrink: 0;
  }
  .law h2 { margin: 0; font-size: 0.98rem; font-weight: 650; line-height: 1.25; }
  .mech {
    font-family: var(--mono);
    font-size: 0.8rem;
    line-height: 1.4;
    background: var(--surface-2);
    border-radius: 6px;
    padding: 0.35rem 0.56rem;
    color: var(--text);
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.14rem 0.32rem;
    max-width: 100%;
    overflow-wrap: break-word;
  }
  .mech .step { white-space: nowrap; max-width: 100%; overflow-wrap: anywhere; }
  .mech .sep { color: var(--text-dim); user-select: none; }
  .mech .hi { color: var(--accent); font-weight: 650; }
  .mech .ok { color: var(--live); font-weight: 650; }
  .law p { margin: 0; font-size: 0.88rem; line-height: 1.42; color: var(--text-dim); }
  .law code { font-family: var(--mono); font-size: 0.88em; background: var(--surface-2); padding: 0.05rem 0.28rem; border-radius: 4px; color: var(--text); }

  .stack { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 0.55rem; }
  @media (max-width: 920px) { .stack { grid-template-columns: 1fr; } }
  .col { border: 1px solid var(--border); border-radius: 8px; padding: 0.58rem 0.76rem; min-width: 0; }
  .col.active { border-color: var(--accent); background: var(--accent-soft); }
  .col-title {
    font-size: 0.84rem;
    font-weight: 650;
    color: var(--text-dim);
    margin: 0 0 0.34rem;
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .col.active .col-title { color: var(--accent); }
  .chips { display: flex; flex-wrap: wrap; gap: 0.3rem; }
  .chip {
    font-size: 0.78rem;
    font-weight: 600;
    padding: 0.13rem 0.44rem;
    border-radius: 6px;
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text);
  }
  .chip.done { border-color: var(--live); color: var(--live); background: var(--live-soft); }
  .col p { margin: 0; font-size: 0.86rem; line-height: 1.4; }
  .col code { font-family: var(--mono); font-size: 0.88em; background: var(--surface); padding: 0.05rem 0.28rem; border-radius: 4px; }

  footer {
    margin-top: auto;
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    gap: 0.4rem;
    font-size: 0.78rem;
    color: var(--text-dim);
    padding-top: 0.1rem;
  }
</style>
</head>
<body>
<div id="termTip" role="tooltip"></div>
<main class="page">
  <header>
    <div class="title-wrap">
      <h1>FeedbackKit — 30-Second Mental Model</h1>
      <span class="tag">Reorientation Snapshot</span>
    </div>
    <nav class="nav" aria-label="Dashboard navigation">
      <a class="btn" href="/board">Board</a>
      <a class="btn" href="/changelog">Changelog</a>
      <a class="btn" href="/metrics">Metrics</a>
      <a class="btn" href="/models">Models</a>
      <a class="btn" href="/about/threads">Live Threads</a>
      <a class="btn" href="/about">System Tree</a>
      <button class="btn" id="termsBtn" type="button" aria-expanded="false">Terms</button>
      <button class="btn primary" id="copyBtn" type="button">Copy Resume Prompt</button>
      <div class="size-group" role="group" aria-label="Text size">
        <button class="btn size-btn" data-size="normal" aria-pressed="true" type="button">A</button>
        <button class="btn size-btn" data-size="large" aria-pressed="false" type="button">A+</button>
        <button class="btn size-btn" data-size="huge" aria-pressed="false" type="button">A++</button>
      </div>
      <button class="btn" id="themeBtn" type="button">Theme</button>
    </nav>
  </header>

  <section class="terms-drawer" id="termsDrawer" aria-label="Glossary of system terms">
    <dl class="terms-grid" id="termsGrid"></dl>
  </section>

  <!-- LEVEL 1: WHAT IS HERE -->
  <section class="band" aria-label="Level 1: What is here">
    <div class="band-head">
      <div class="band-label"><span class="step-num">1</span>What Is Here · Spatial Anchor</div>
      <span class="band-note" id="liveSummary">Syncing live status…</span>
    </div>
    <div class="spine-wrap">
      <svg class="spine" viewBox="0 0 1120 62" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="Five-node spatial spine of FeedbackKit">
        <defs>
          <marker id="a-hot" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" fill="var(--accent)"/>
          </marker>
          <marker id="a-dim" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" fill="var(--unbuilt)"/>
          </marker>
        </defs>

        <g>
          <title>Host apps embed FeedbackKit and stream live chats over AgentChatKit (/v2/acp).</title>
          <rect class="sp-box live" id="spAppsBox" x="4" y="4" width="196" height="54"/>
          <text class="sp-title" x="18" y="26">Host Apps (SDK)</text>
          <text class="sp-sub" id="spApps" x="18" y="45">AgentChatKit · /v2/acp</text>
        </g>

        <path class="sp-arrow hot" d="M 200 31 L 230 31" marker-end="url(#a-hot)"/>

        <g>
          <title>Cloudflare Worker holding the single D1 chat store, R2 media/proofs, /board, and /changelog.</title>
          <rect class="sp-box live" id="spWorkerBox" x="234" y="4" width="206" height="54"/>
          <text class="sp-title" x="248" y="26">FeedbackKit Worker</text>
          <text class="sp-sub" id="spWorker" x="248" y="45">D1 · R2 · /board · /changelog</text>
        </g>

        <path class="sp-arrow dim" id="spRexEdge" d="M 440 31 L 470 31" marker-end="url(#a-dim)"/>

        <g>
          <title>Local Go daemon (feedbackkit-runner) that claims queued feedback, drives agents, and runs 10m release sync.</title>
          <rect class="sp-box idle" id="spRexBox" x="474" y="4" width="196" height="54"/>
          <text class="sp-title" x="488" y="26">feedbackkit-runner</text>
          <text class="sp-sub" id="spRex" x="488" y="45">Daemon · 10m release sync</text>
        </g>

        <path class="sp-arrow dim" id="spCoordEdge" d="M 670 31 L 700 31" marker-end="url(#a-dim)"/>

        <g>
          <title>Persistent triage coordinator and optional orchestrator that manage isolated builders and reply cleanly.</title>
          <rect class="sp-box idle" id="spCoordBox" x="704" y="4" width="190" height="54"/>
          <text class="sp-title" x="718" y="26">Coordinator / Orch</text>
          <text class="sp-sub" id="spCoord" x="718" y="45">Triages · verifies · replies</text>
        </g>

        <path class="sp-arrow dim" id="spBuildEdge" d="M 894 31 L 924 31" marker-end="url(#a-dim)"/>

        <g>
          <title>Isolated per-task coding agent sessions that ship commits and visual proofs; also listed in Agent Pager.</title>
          <rect class="sp-box idle" id="spBuildBox" x="928" y="4" width="188" height="54"/>
          <text class="sp-title" x="942" y="26">Builder Sessions</text>
          <text class="sp-sub" id="spBuild" x="942" y="45">Isolated repos · Agent Pager</text>
        </g>
      </svg>
    </div>
  </section>

  <!-- LEVEL 2: HOW THIS WORLD WORKS -->
  <section class="band" aria-label="Level 2: How this world works">
    <div class="band-head">
      <div class="band-label"><span class="step-num">2</span>How This World Works · 4 Laws</div>
      <span class="band-note">Hover or tap any dotted term for its definition</span>
    </div>
    <div class="laws">
      <article class="law">
        <div class="law-top"><span class="law-idx">LAW 1</span><h2>One store powers the app, board, and changelog</h2></div>
        <div class="mech">
          <span class="step">App (<span class="term" tabindex="0" data-term="AgentChatKit">AgentChatKit</span>)</span>
          <span class="sep">→</span>
          <span class="step hi"><span class="term" tabindex="0" data-term="worker">Worker</span> <span class="term" tabindex="0" data-term="D1">D1</span> + <span class="term" tabindex="0" data-term="R2">R2</span></span>
          <span class="sep">→</span>
          <span class="step ok">/board · /changelog</span>
        </div>
        <p>Every feedback thread, attachment, status, and proof lives once in the <span class="term" tabindex="0" data-term="worker">Worker</span>. Your app streams it live via <span class="term" tabindex="0" data-term="AgentChatKit">AgentChatKit</span>, while <code>/board</code> and <code>/changelog</code> project the same <span class="term" tabindex="0" data-term="D1">D1</span> store so nothing drifts.</p>
      </article>

      <article class="law">
        <div class="law-top"><span class="law-idx">LAW 2</span><h2>Coordinator triages; orchestrator and builders execute</h2></div>
        <div class="mech">
          <span class="step">Feedback chat</span>
          <span class="sep">→</span>
          <span class="step hi"><span class="term" tabindex="0" data-term="coordinator">Coordinator</span></span>
          <span class="sep">→</span>
          <span class="step hi"><span class="term" tabindex="0" data-term="orchestrator">Orchestrator</span></span>
          <span class="sep">→</span>
          <span class="step ok">Isolated <span class="term" tabindex="0" data-term="builder">builders</span></span>
        </div>
        <p>You talk to one feedback thread in the app. Behind it, <span class="term" tabindex="0" data-term="runner">feedbackkit-runner</span> routes user replies to Tab 1 (<span class="term" tabindex="0" data-term="coordinator">coordinator</span>) while an opt-in Tab 2 (<span class="term" tabindex="0" data-term="orchestrator">orchestrator</span>) absorbs noisy builder runs and escalates only verified results.</p>
      </article>

      <article class="law">
        <div class="law-top"><span class="law-idx">LAW 3</span><h2>Feedback chats live in D1; builders appear in Agent Pager</h2></div>
        <div class="mech">
          <span class="step">Feedback chat (<span class="term" tabindex="0" data-term="D1">D1</span>)</span>
          <span class="sep">⇄</span>
          <span class="step hi"><span class="term" tabindex="0" data-term="builder">Builder</span> session</span>
          <span class="sep">→</span>
          <span class="step ok">Visible in <span class="term" tabindex="0" data-term="Agent Pager">Agent Pager</span></span>
        </div>
        <p>FeedbackKit owns the user-facing thread in <span class="term" tabindex="0" data-term="D1">D1</span>, while each spawned <span class="term" tabindex="0" data-term="builder">builder</span> runs as a normal coding thread that <span class="term" tabindex="0" data-term="Agent Pager">Agent Pager</span> also discovers and lists—giving you direct access to inspect or steer it.</p>
      </article>

      <article class="law">
        <div class="law-top"><span class="law-idx">LAW 4</span><h2>Shipped means verified proof, then promoted on release</h2></div>
        <div class="mech">
          <span class="step">Commit + proof</span>
          <span class="sep">→</span>
          <span class="step">on_main</span>
          <span class="sep">→</span>
          <span class="step hi"><span class="term" tabindex="0" data-term="sync-releases">sync-releases</span> (10m)</span>
          <span class="sep">→</span>
          <span class="step ok">Released</span>
        </div>
        <p>Landing a commit is not releasing it. <span class="term" tabindex="0" data-term="builder">Builders</span> attach verified visual proofs to <code>/changelog</code>, and a 10-minute <span class="term" tabindex="0" data-term="sync-releases">sync-releases</span> loop matches <code>on_main</code> commits to GitHub Releases before marking work released.</p>
      </article>
    </div>
  </section>

  <!-- LEVEL 3: GOAL STACK -->
  <section class="band" aria-label="Level 3: Where we stopped and next step">
    <div class="band-head">
      <div class="band-label"><span class="step-num">3</span>Where We Stopped · Goal Stack</div>
      <span class="band-note">One active focus, not a history log</span>
    </div>
    <div class="stack">
      <div class="col">
        <p class="col-title"><span>Already Built (Locked In)</span><span>✓</span></p>
        <div class="chips">
          <span class="chip done">AgentChatKit /v2/acp</span>
          <span class="chip done">Coordinator + Builders</span>
          <span class="chip done">/board Kanban</span>
          <span class="chip done">/changelog + Proofs</span>
          <span class="chip done">10m sync-releases</span>
          <span class="chip done">Live /about + Inspect</span>
        </div>
      </div>

      <div class="col active">
        <p class="col-title"><span>Live Right Now</span><span>ACTIVE</span></p>
        <p>Enrolled apps route through <span class="term" tabindex="0" data-term="runner">feedbackkit-runner</span> to the <span class="term" tabindex="0" data-term="coordinator">coordinator</span>, opt-in <span class="term" tabindex="0" data-term="orchestrator">orchestrator</span>, and isolated <span class="term" tabindex="0" data-term="builder">builders</span>, with one <span class="term" tabindex="0" data-term="D1">D1</span> store powering in-app chat, <code>/board</code>, and <code>/changelog</code>.</p>
      </div>

      <div class="col">
        <p class="col-title"><span>Next Up</span><span>UNLOCKS</span></p>
        <p>Tag spawned FeedbackKit <span class="term" tabindex="0" data-term="builder">builder</span> threads with a distinct feedback icon in <span class="term" tabindex="0" data-term="Agent Pager">Agent Pager</span> so they stand out at a glance while staying directly steerable.</p>
      </div>
    </div>
  </section>

  <footer>
    <span>Grounded in Endsley (1995), Altmann &amp; Trafton (2002), Parnin &amp; Rugaber (2011), Hutchins (1995), Kirsh (2010), Nielsen &amp; Cowan (2001).</span>
    <span>Live operational counts via <code>/about/status.json</code></span>
  </footer>
</main>

<script>
const TERMS = {
  AgentChatKit: "Shared live-chat UI and /v2/acp streaming protocol rendering feedback threads, attachments, and working status inside host apps.",
  worker: "The FeedbackKit Cloudflare Worker storing every app's chats, messages, and release metadata in D1, media in R2, and serving /board, /changelog, and /about.",
  D1: "Cloudflare's SQLite database inside the Worker—the single source of truth backing in-app feedback chats, /board Kanban columns, and /changelog entries.",
  R2: "Cloudflare object storage inside the Worker holding feedback screenshots, videos, and verified Before/After changelog proof media.",
  runner: "The local Go daemon (feedbackkit-runner) bridging the Worker and the build host: claims queued feedback, drives the coordinator, optional orchestrator, and isolated builders, uploads visual proofs, and syncs releases.",
  coordinator: "Persistent Tab 1 triage and user-facing session managed by feedbackkit-runner. Receives user chats and clean orchestrator handbacks, delegates work, and replies to the feedback thread.",
  orchestrator: "Optional Tab 2 execution manager in 3-layer mode. Absorbs delegated briefs and all builder lifecycle chatter, checks CI, bounces failures back, and reports to Tab 1 only when verified done or blocked on user input.",
  builder: "An isolated per-task coding agent session in its own repo checkout with a run.json manifest. Because it is a real coding thread, Agent Pager lists it too for direct access.",
  "Agent Pager": "Companion coding-thread app that discovers active coding sessions—including builders spawned by FeedbackKit—so you can watch or steer a builder directly.",
  "sync-releases": "Background job in feedbackkit-runner (every 10 minutes) matching unreleased on_main commits against published GitHub Releases to promote items to Released across /board, /changelog, and apps.",
  inbox: "File-locked FIFO queues (inbox.jsonl for Tab 1 and orchestrator.inbox.jsonl for Tab 2) buffering events until each tab is idle so concurrent updates never collide.",
  reaper: "Cleanup loop (feedbackkit-runner reap) verifying clean git status and zero unpushed commits before closing finished builder tabs."
};

const termsGrid = document.getElementById("termsGrid");
for (const [k, def] of Object.entries(TERMS)) {
  const wrap = document.createElement("div");
  const dt = document.createElement("dt");
  dt.textContent = k;
  const dd = document.createElement("dd");
  dd.textContent = def;
  wrap.append(dt, dd);
  termsGrid.appendChild(wrap);
}

const termsBtn = document.getElementById("termsBtn");
const termsDrawer = document.getElementById("termsDrawer");
termsBtn.addEventListener("click", () => {
  const open = termsDrawer.classList.toggle("open");
  termsBtn.setAttribute("aria-expanded", String(open));
});

const tip = document.getElementById("termTip");
function showTip(el) {
  const key = el.dataset.term;
  const def = TERMS[key];
  if (!def) return;
  tip.textContent = "";
  const title = document.createElement("strong");
  title.textContent = key;
  tip.append(title, document.createTextNode(def));
  tip.style.display = "block";
  const r = el.getBoundingClientRect();
  const top = r.bottom + 8 + tip.offsetHeight > window.innerHeight ? Math.max(8, r.top - tip.offsetHeight - 8) : r.bottom + 8;
  const left = Math.min(window.innerWidth - tip.offsetWidth - 10, Math.max(10, r.left));
  tip.style.top = top + "px";
  tip.style.left = left + "px";
}
function hideTip() { tip.style.display = "none"; }

document.querySelectorAll(".term").forEach((el) => {
  el.addEventListener("mouseenter", () => showTip(el));
  el.addEventListener("mouseleave", hideTip);
  el.addEventListener("focus", () => showTip(el));
  el.addEventListener("blur", hideTip);
  el.addEventListener("click", (e) => { e.stopPropagation(); showTip(el); });
});
document.addEventListener("click", hideTip);

function buildResumePrompt() {
  const url = window.location.origin + "/about/worldview";
  return (
    "Reorient on FeedbackKit (see " + url + "). " +
    "The D1-backed loop (AgentChatKit chat, /board Kanban, /changelog visual proofs, and 10-minute sync-releases) is live across enrolled apps via feedbackkit-runner (supporting 2-layer or 3-layer Coordinator → Orchestrator → Builders routing); next is tagging spawned feedback builder threads in Agent Pager so they stand out while remaining directly steerable."
  );
}

document.getElementById("copyBtn").addEventListener("click", async () => {
  const btn = document.getElementById("copyBtn");
  const prompt = buildResumePrompt();
  try {
    await navigator.clipboard.writeText(prompt);
    btn.textContent = "Copied ✓";
    setTimeout(() => { btn.textContent = "Copy Resume Prompt"; }, 1800);
  } catch {
    window.prompt("Copy this resume prompt:", prompt);
  }
});

const SIZE_KEY = "fk_text_size";
function applySize(size) {
  const valid = size === "large" || size === "huge" ? size : "normal";
  if (valid === "normal") document.documentElement.removeAttribute("data-size");
  else document.documentElement.setAttribute("data-size", valid);
  document.querySelectorAll(".size-btn").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.size === valid)));
  try { localStorage.setItem(SIZE_KEY, valid); } catch {}
}
document.querySelectorAll(".size-btn").forEach((btn) => {
  btn.addEventListener("click", () => applySize(btn.dataset.size));
});
try { applySize(localStorage.getItem(SIZE_KEY) || "normal"); } catch {}

document.getElementById("themeBtn").addEventListener("click", () => {
  const root = document.documentElement;
  const current = root.getAttribute("data-theme");
  const prefersDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
  root.setAttribute("data-theme", current ? (current === "dark" ? "light" : "dark") : (prefersDark ? "light" : "dark"));
});

function setEdge(id, hot) {
  const el = document.getElementById(id);
  if (!el) return;
  el.setAttribute("class", "sp-arrow " + (hot ? "hot" : "dim"));
  el.setAttribute("marker-end", hot ? "url(#a-hot)" : "url(#a-dim)");
}

async function hydrate() {
  try {
    const res = await fetch("/about/status.json", { cache: "no-store" });
    if (!res.ok) return;
    const d = await res.json();
    const appCount = Array.isArray(d.worker?.apps) ? d.worker.apps.length : 0;
    const totalChats = Number(d.worker?.total_chats ?? 0);
    const pending = Number(d.worker?.pending_messages ?? 0);
    const delivering = Number(d.worker?.delivering_messages ?? 0);
    const rexLive = Boolean(d.rex?.connected);
    const claimCount = Array.isArray(d.rex?.claim_apps) ? d.rex.claim_apps.length : 0;
    const ageSuffix = typeof d.rex?.age_seconds === "number" ? (" · " + d.rex.age_seconds + "s ago") : "";
    const coordLive = rexLive && Boolean(d.rex?.coordinator_active);
    const coordState = d.rex?.coordinator_state || "idle";
    const inboxPending = Number(d.rex?.inbox_pending ?? 0);
    const activeRuns = (d.rex?.runs || []).filter((r) => r.status === "active" || r.status === "blocked").length;

    document.getElementById("spApps").textContent = totalChats + " chats · " + appCount + " apps";
    document.getElementById("spWorker").textContent = pending + " pending · " + delivering + " active";
    document.getElementById("spRex").textContent = rexLive
      ? ("Live · " + claimCount + " apps" + ageSuffix)
      : "Idle · disconnected";
    document.getElementById("spRexBox").setAttribute("class", "sp-box " + (rexLive ? "live" : "idle"));
    setEdge("spRexEdge", rexLive);

    document.getElementById("spCoord").textContent = coordLive
      ? (coordState + " · inbox " + inboxPending)
      : "Offline";
    document.getElementById("spCoordBox").setAttribute("class", "sp-box " + (coordLive ? "live" : "idle"));
    setEdge("spCoordEdge", coordLive);

    document.getElementById("spBuild").textContent = activeRuns > 0
      ? (activeRuns + " active · Agent Pager")
      : "Idle (0 active) · ready";
    document.getElementById("spBuildBox").setAttribute("class", "sp-box " + (activeRuns > 0 ? "live" : "idle"));
    setEdge("spBuildEdge", activeRuns > 0);

    document.getElementById("liveSummary").textContent =
      "Live · " + totalChats + " chats · " + appCount + " apps · runner " + (rexLive ? "live" : "idle") + " · " + activeRuns + " active builder" + (activeRuns === 1 ? "" : "s");
  } catch {
    document.getElementById("liveSummary").textContent = "Offline snapshot";
  }
}
hydrate();
</script>
</body>
</html>
`;

export function worldviewResponse(): Response {
  return new Response(WORLDVIEW_HTML, {
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Cache-Control": "public, max-age=60",
    },
  });
}
