export const MODELS_DASHBOARD_CSS = `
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
    --live-soft: rgba(29, 107, 74, 0.12);
    --warn: #9a4a00;
    --warn-soft: rgba(154, 74, 0, 0.12);
    --err: #a8261c;
    --err-soft: rgba(168, 38, 28, 0.11);
    --purple: #6436a6;
    --purple-soft: rgba(100, 54, 166, 0.11);
    --mono: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace;
    --sans: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", sans-serif;
    --shadow: 0 4px 14px rgba(31, 35, 40, 0.06);
  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-theme="light"]) {
      --bg: #17191c;
      --surface: #22252a;
      --surface-2: #2b2f36;
      --border: #373c44;
      --border-strong: #7d848d;
      --text: #e1e4e8;
      --text-dim: #a6adb6;
      --accent: #8db4ff;
      --accent-soft: rgba(141, 180, 255, 0.14);
      --live: #7fd3a8;
      --live-soft: rgba(127, 211, 168, 0.14);
      --warn: #f0b35a;
      --warn-soft: rgba(240, 179, 90, 0.15);
      --err: #ff9b8f;
      --err-soft: rgba(255, 155, 143, 0.15);
      --purple: #c8a6ff;
      --purple-soft: rgba(200, 166, 255, 0.15);
      --shadow: 0 4px 16px rgba(0, 0, 0, 0.28);
    }
  }
  :root[data-theme="dark"] {
    --bg: #17191c;
    --surface: #22252a;
    --surface-2: #2b2f36;
    --border: #373c44;
    --border-strong: #7d848d;
    --text: #e1e4e8;
    --text-dim: #a6adb6;
    --accent: #8db4ff;
    --accent-soft: rgba(141, 180, 255, 0.14);
    --live: #7fd3a8;
    --live-soft: rgba(127, 211, 168, 0.14);
    --warn: #f0b35a;
    --warn-soft: rgba(240, 179, 90, 0.15);
    --err: #ff9b8f;
    --err-soft: rgba(255, 155, 143, 0.15);
    --purple: #c8a6ff;
    --purple-soft: rgba(200, 166, 255, 0.15);
    --shadow: 0 4px 16px rgba(0, 0, 0, 0.28);
  }
  html { -webkit-text-size-adjust: 100%; text-size-adjust: 100%; }
  :root[data-size="large"] { font-size: 114%; }
  :root[data-size="huge"] { font-size: 128%; }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    font-family: var(--sans);
    font-size: 1rem;
    line-height: 1.5;
    color: var(--text);
    background: var(--bg);
    -webkit-font-smoothing: antialiased;
  }
  a:focus-visible, button:focus-visible, input:focus-visible {
    outline: 3px solid var(--accent);
    outline-offset: 2px;
  }
  .shell {
    max-width: 96rem;
    margin: 0 auto;
    padding: 1.1rem max(1rem, env(safe-area-inset-right, 0px)) 3rem max(1rem, env(safe-area-inset-left, 0px));
    display: flex;
    flex-direction: column;
    gap: 1.1rem;
    min-height: 100vh;
  }
  header {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    justify-content: space-between;
    gap: 0.85rem;
    padding-bottom: 0.9rem;
    border-bottom: 1px solid var(--border);
  }
  .eyebrow {
    font-size: 0.88rem;
    font-weight: 600;
    color: var(--text-dim);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
  }
  h1 { margin: 0.25rem 0 0.15rem; font-size: 1.55rem; font-weight: 650; line-height: 1.25; }
  h2 { margin: 0; font-size: 1.12rem; font-weight: 680; line-height: 1.3; }
  .subtitle { margin: 0; font-size: 0.92rem; color: var(--text-dim); }
  .nav { display: flex; flex-wrap: wrap; gap: 0.45rem; align-items: center; }
  .size-group {
    display: inline-flex;
    border: 1px solid var(--border-strong);
    border-radius: 8px;
    overflow: hidden;
    background: var(--surface);
  }
  .size-group button.btn { border: none; border-right: 1px solid var(--border); border-radius: 0; padding: 0.4rem 0.65rem; }
  .size-group button.btn:last-child { border-right: none; }
  button.btn, a.btn {
    font-family: var(--sans);
    font-size: 0.88rem;
    font-weight: 500;
    min-height: 2.35rem;
    padding: 0.36rem 0.75rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--surface);
    color: var(--text);
    text-decoration: none;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  button.btn:hover, a.btn:hover { border-color: var(--accent); color: var(--accent); }
  button.btn[aria-pressed="true"], a.btn.active {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--accent);
    font-weight: 650;
  }
  .card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 14px;
    padding: 1rem 1.15rem;
    box-shadow: var(--shadow);
    display: flex;
    flex-direction: column;
    gap: 0.8rem;
  }
  .section-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .kpi-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
    gap: 0.85rem;
  }
  .kpi-title { font-size: 0.8rem; font-weight: 650; text-transform: uppercase; letter-spacing: 0.04em; color: var(--text-dim); }
  .kpi-big { font-size: 1.7rem; font-weight: 700; font-variant-numeric: tabular-nums; line-height: 1.15; }
  .kpi-foot { font-size: 0.84rem; color: var(--text-dim); font-variant-numeric: tabular-nums; }
  .pill {
    font-size: 0.76rem;
    font-weight: 650;
    padding: 0.14rem 0.52rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    display: inline-flex;
    align-items: center;
    gap: 0.28rem;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .pill.live { border-color: var(--live); color: var(--live); background: var(--live-soft); }
  .pill.warn { border-color: var(--warn); color: var(--warn); background: var(--warn-soft); }
  .pill.accent { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
  .pill.err { border-color: var(--err); color: var(--err); background: var(--err-soft); }
  .pill.purple { border-color: var(--purple); color: var(--purple); background: var(--purple-soft); }
  .pill.muted { border-color: var(--border); color: var(--text-dim); background: var(--surface-2); }
  .filter-bar { display: flex; flex-direction: column; gap: 0.55rem; }
  .filter-row { display: flex; flex-wrap: wrap; align-items: center; gap: 0.4rem; }
  .filter-label { font-size: 0.8rem; font-weight: 650; color: var(--text-dim); min-width: 4.8rem; }
  .chip {
    font-size: 0.82rem;
    font-weight: 500;
    padding: 0.24rem 0.62rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text);
    text-decoration: none;
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
  }
  .chip:hover { border-color: var(--accent); color: var(--accent); }
  .chip.active { border-color: var(--accent); background: var(--accent-soft); color: var(--accent); font-weight: 650; }
  .table-wrap { width: 100%; overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; font-size: 0.9rem; font-variant-numeric: tabular-nums; }
  th {
    text-align: left;
    font-size: 0.78rem;
    font-weight: 680;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: var(--text-dim);
    padding: 0.55rem 0.65rem;
    border-bottom: 1px solid var(--border-strong);
    white-space: nowrap;
  }
  td {
    padding: 0.65rem 0.65rem;
    border-bottom: 1px solid var(--border);
    vertical-align: middle;
  }
  tr:last-child td { border-bottom: none; }
  .num { text-align: right; white-space: nowrap; }
  .nowrap { white-space: nowrap; }
  .pill-wrap { display: flex; flex-wrap: wrap; gap: 0.32rem; align-items: center; }
  .mono { font-family: var(--mono); font-size: 0.84rem; }
  .model-name { font-weight: 680; color: var(--text); }
  .agent-tag { font-family: var(--mono); font-size: 0.76rem; color: var(--text-dim); }
  .bar-track { width: 100%; min-width: 5rem; height: 7px; border-radius: 999px; background: var(--surface-2); overflow: hidden; }
  .bar-track.compact { min-width: 3.5rem; }
  .bar-fill { height: 100%; border-radius: 999px; background: var(--accent); }
  .bar-fill.live { background: var(--live); }
  .bar-fill.warn { background: var(--warn); }
  .bar-fill.err { background: var(--err); }
  .split-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(22rem, 1fr)); gap: 1rem; }
  .run-item {
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--surface-2);
    padding: 0.7rem 0.9rem;
  }
  .run-item summary {
    list-style: none;
    cursor: pointer;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.55rem;
  }
  .run-item summary::-webkit-details-marker { display: none; }
  .run-left, .run-right { display: flex; flex-wrap: wrap; align-items: center; gap: 0.42rem; }
  .run-body {
    margin-top: 0.7rem;
    padding-top: 0.65rem;
    border-top: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    font-size: 0.88rem;
  }
  .detail-list { margin: 0.2rem 0 0 1.1rem; padding: 0; display: flex; flex-direction: column; gap: 0.25rem; }
  .auth-box {
    background: var(--surface);
    border: 1px solid var(--warn);
    border-radius: 10px;
    padding: 1rem 1.15rem;
  }
  .auth-box.hidden { display: none; }
  .auth-row { display: flex; flex-wrap: wrap; gap: 0.5rem; margin-top: 0.6rem; }
  .auth-row input {
    flex: 1 1 14rem;
    min-height: 2.5rem;
    font-family: var(--mono);
    font-size: 0.92rem;
    padding: 0.4rem 0.75rem;
    border-radius: 8px;
    border: 1px solid var(--border-strong);
    background: var(--surface-2);
    color: var(--text);
  }
  .empty { padding: 1.5rem 0.5rem; color: var(--text-dim); text-align: center; font-size: 0.92rem; }
  @media (max-width: 720px) {
    .split-grid { grid-template-columns: 1fr; }
  }
`;

export const MODELS_DASHBOARD_SCRIPT = `
<script>
(function () {
  var root = document.documentElement;
  var savedTheme = localStorage.getItem("feedbackkit_theme");
  if (savedTheme === "dark" || savedTheme === "light") root.setAttribute("data-theme", savedTheme);
  var savedSize = localStorage.getItem("feedbackkit_text_size") || "normal";
  root.setAttribute("data-size", savedSize);
  document.querySelectorAll(".size-btn").forEach(function (btn) {
    btn.setAttribute("aria-pressed", btn.dataset.size === savedSize ? "true" : "false");
    btn.addEventListener("click", function () {
      var sz = btn.dataset.size || "normal";
      root.setAttribute("data-size", sz);
      localStorage.setItem("feedbackkit_text_size", sz);
      document.querySelectorAll(".size-btn").forEach(function (other) {
        other.setAttribute("aria-pressed", other === btn ? "true" : "false");
      });
    });
  });
  var themeBtn = document.getElementById("themeBtn");
  if (themeBtn) {
    themeBtn.addEventListener("click", function () {
      var darkNow = root.getAttribute("data-theme") === "dark" ||
        (!root.getAttribute("data-theme") && window.matchMedia("(prefers-color-scheme: dark)").matches);
      var next = darkNow ? "light" : "dark";
      root.setAttribute("data-theme", next);
      localStorage.setItem("feedbackkit_theme", next);
    });
  }
  var authBox = document.getElementById("authBox");
  var tokenInput = document.getElementById("tokenInput");
  var unlockBtn = document.getElementById("unlockBtn");
  var authError = document.getElementById("authError");
  if (!authBox || authBox.classList.contains("hidden")) return;

  function fetchWithToken(token) {
    fetch("/models" + window.location.search, {
      headers: { Authorization: "Bearer " + token }
    }).then(function (res) {
      if (!res.ok) throw new Error("Unauthorized (" + res.status + ")");
      return res.text();
    }).then(function (html) {
      if (html.indexOf('id="modelsContent"') === -1) throw new Error("Invalid token");
      localStorage.setItem("feedbackkit_inspect_token", token);
      var parser = new DOMParser();
      var doc = parser.parseFromString(html, "text/html");
      var next = doc.getElementById("modelsContent");
      var cur = document.getElementById("modelsContent");
      var nextPill = doc.getElementById("modelsStatusPill");
      var curPill = document.getElementById("modelsStatusPill");
      if (next && cur) {
        cur.innerHTML = next.innerHTML;
        authBox.classList.add("hidden");
        if (nextPill && curPill) {
          curPill.className = nextPill.className;
          curPill.textContent = nextPill.textContent;
        }
      }
    }).catch(function (err) {
      if (authError) authError.textContent = err && err.message ? err.message : "Could not unlock dashboard.";
    });
  }

  var stored = localStorage.getItem("feedbackkit_inspect_token");
  if (stored) {
    fetchWithToken(stored);
  }
  if (unlockBtn && tokenInput) {
    unlockBtn.addEventListener("click", function () {
      var val = tokenInput.value.trim();
      if (val) fetchWithToken(val);
    });
  }
})();
</script>
`;
