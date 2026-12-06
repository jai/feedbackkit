import {
  type BuilderRunEval,
  type CiFailureBreakdownRow,
  type EvalFilter,
  MODEL_FUCKUP_KINDS,
  ModelFuckupSeverity,
  type ModelFuckupBreakdownRow,
  type ModelPairSummary,
} from "./eval-domain.ts";
import { parseEvalFilter } from "./eval-parser.ts";
import { type EvalQueryResponse, queryBuilderRunEvals } from "./eval-store.ts";
import type { FeatureKitEnv } from "./featurekit.ts";
import {
  categoryTone,
  escapeHtml,
  formatDurationSeconds,
  formatScore,
  fuckupKindLabel,
  outcomeTone,
  severityTone,
} from "./models-dashboard-format.ts";
import { MODELS_DASHBOARD_CSS, MODELS_DASHBOARD_SCRIPT } from "./models-dashboard-page.ts";

function filterHref(
  current: EvalFilter,
  patch: Partial<Record<"app" | "agent" | "model" | "outcome", string | null>>,
): string {
  const next = {
    app: patch.app !== undefined ? patch.app : current.app,
    agent: patch.agent !== undefined ? patch.agent : current.agent,
    model: patch.model !== undefined ? patch.model : current.model,
    outcome: patch.outcome !== undefined ? patch.outcome : current.outcome,
  };
  const params = new URLSearchParams();
  if (next.app) {
    params.set("app", next.app);
  }
  if (next.agent) {
    params.set("agent", next.agent);
  }
  if (next.model) {
    params.set("model", next.model);
  }
  if (next.outcome) {
    params.set("outcome", next.outcome);
  }
  const qs = params.toString();
  return qs ? `/models?${qs}` : "/models";
}

function renderFilterRow(
  label: string,
  key: "app" | "agent" | "model" | "outcome",
  active: string | null,
  options: ReadonlyArray<{ value: string; count: number }>,
  filters: EvalFilter,
): string {
  if (options.length === 0) {
    return "";
  }
  const allChip = `<a class="chip${active === null ? " active" : ""}" href="${escapeHtml(filterHref(filters, { [key]: null }))}">All</a>`;
  const chips = options
    .map((opt) => {
      const isActive = active === opt.value;
      const href = filterHref(filters, { [key]: isActive ? null : opt.value });
      return `<a class="chip${isActive ? " active" : ""}" href="${escapeHtml(href)}">${escapeHtml(opt.value)} <span class="agent-tag">${opt.count}</span></a>`;
    })
    .join("");
  return `<div class="filter-row"><span class="filter-label">${escapeHtml(label)}</span>${allChip}${chips}</div>`;
}

function renderHeadToHeadTable(rows: readonly ModelPairSummary[]): string {
  if (rows.length === 0) {
    return `<div class="empty">No builder evaluation runs match the active filters yet.</div>`;
  }
  const body = rows
    .map((row) => {
      const ciTone = row.first_pass_ci_pct >= 80 ? "live" : row.first_pass_ci_pct >= 50 ? "warn" : "err";
      return `<tr>
        <td>
          <div class="model-name">${escapeHtml(row.actual_model)}</div>
          <div class="agent-tag">${escapeHtml(row.actual_agent)}</div>
        </td>
        <td class="num">
          <strong>${row.runs}</strong>
          <div class="agent-tag">${row.shipped_count} shipped · ${row.blocked_count} blocked · ${row.abandoned_count} abandoned</div>
        </td>
        <td class="num">
          <span class="pill ${ciTone}">${row.first_pass_ci_pct.toFixed(1)}%</span>
          <div class="bar-track" style="margin-top:0.3rem"><div class="bar-fill ${ciTone}" style="width:${Math.min(100, row.first_pass_ci_pct)}%"></div></div>
        </td>
        <td class="num">${row.avg_bounces.toFixed(2)}</td>
        <td class="num">
          <span class="pill accent">${row.avg_code_quality.toFixed(2)}</span> /
          <span class="pill accent">${row.avg_spec_fit.toFixed(2)}</span> /
          <span class="pill accent">${row.avg_proof_quality.toFixed(2)}</span>
        </td>
        <td class="num">${escapeHtml(formatDurationSeconds(row.lead_time_p50_seconds))}</td>
        <td class="num">
          <span class="pill ${row.override_rate_pct > 25 ? "warn" : "muted"}">${row.override_rate_pct.toFixed(1)}%</span>
          <div class="agent-tag">${row.override_count}/${row.runs}</div>
        </td>
      </tr>`;
    })
    .join("");
  return `<div class="table-wrap"><table>
    <thead><tr>
      <th>Agent / Model</th>
      <th class="num">Runs</th>
      <th class="num">First-Pass CI</th>
      <th class="num">Avg Bounces</th>
      <th class="num">Code / Spec / Proof (1–5)</th>
      <th class="num">Lead Time p50</th>
      <th class="num">Override Rate</th>
    </tr></thead>
    <tbody>${body}</tbody>
  </table></div>`;
}

function renderCiBreakdown(rows: readonly CiFailureBreakdownRow[]): string {
  if (rows.length === 0) {
    return `<div class="empty">Zero CI failures recorded in this slice.</div>`;
  }
  const maxCount = Math.max(...rows.map((r) => r.count), 1);
  const body = rows
    .map((row) => {
      const pct = Math.round((row.count / maxCount) * 100);
      const modelChips = row.models
        .map((m) => {
          const shortLabel = m.label.includes(" / ") ? m.label.split(" / ").slice(1).join(" / ") : m.label;
          return `<span class="pill muted" title="${escapeHtml(m.label)}">${escapeHtml(shortLabel)} ×${m.count}</span>`;
        })
        .join("");
      return `<tr>
        <td class="mono nowrap">${escapeHtml(row.workflow)}</td>
        <td><span class="pill ${categoryTone(row.category)}">${escapeHtml(row.category)}</span></td>
        <td class="num">
          <strong>${row.count}</strong>
          <div class="bar-track compact" style="margin-top:0.25rem"><div class="bar-fill warn" style="width:${pct}%"></div></div>
        </td>
        <td class="num">${row.avg_recovery_bounces.toFixed(2)}</td>
        <td><div class="pill-wrap">${modelChips}</div></td>
      </tr>`;
    })
    .join("");
  return `<div class="table-wrap"><table>
    <thead><tr>
      <th>Workflow</th>
      <th>Category</th>
      <th class="num">Failures</th>
      <th class="num" title="Average recovery bounces">Recovery</th>
      <th>Models</th>
    </tr></thead>
    <tbody>${body}</tbody>
  </table></div>`;
}

function renderFuckupBreakdown(rows: readonly ModelFuckupBreakdownRow[]): string {
  const nonZero = rows.filter((row) => row.total > 0);
  if (nonZero.length === 0) {
    return `<div class="empty">Zero model fuckups recorded in this slice.</div>`;
  }
  const body = nonZero
    .map((row) => {
      const kindBadges = MODEL_FUCKUP_KINDS.filter((kind) => row.by_kind[kind] > 0)
        .map((kind) => `<span class="pill purple">${escapeHtml(fuckupKindLabel(kind))} ×${row.by_kind[kind]}</span>`)
        .join("");
      const sevBadges = [
        ModelFuckupSeverity.Critical,
        ModelFuckupSeverity.High,
        ModelFuckupSeverity.Medium,
        ModelFuckupSeverity.Low,
      ]
        .filter((sev) => row.by_severity[sev] > 0)
        .map((sev) => `<span class="pill ${severityTone(sev)}">${escapeHtml(sev)} ${row.by_severity[sev]}</span>`)
        .join("");
      return `<tr>
        <td>
          <div class="model-name">${escapeHtml(row.actual_model)}</div>
          <div class="agent-tag">${escapeHtml(row.actual_agent)}</div>
        </td>
        <td class="num"><strong>${row.total}</strong></td>
        <td><div class="pill-wrap">${kindBadges}</div></td>
        <td><div class="pill-wrap">${sevBadges}</div></td>
      </tr>`;
    })
    .join("");
  return `<div class="table-wrap"><table>
    <thead><tr>
      <th>Agent / Model</th>
      <th class="num">Total</th>
      <th>Taxonomy Kinds</th>
      <th>Severity Mix</th>
    </tr></thead>
    <tbody>${body}</tbody>
  </table></div>`;
}

function renderRecentRuns(evals: readonly BuilderRunEval[]): string {
  if (evals.length === 0) {
    return `<div class="empty">No recorded builder runs yet.</div>`;
  }
  return evals
    .map((run) => {
      const when = new Date(run.created_at).toISOString().replace("T", " ").slice(0, 16) + " UTC";
      const overridePill = run.overridden_by_agent
        ? `<span class="pill warn" title="${escapeHtml(run.override_reason ?? "")}">Overridden</span>`
        : "";
      const ciPill = run.first_pass_ci
        ? `<span class="pill live">1st-pass CI</span>`
        : `<span class="pill warn">${run.bounce_count} bounce${run.bounce_count === 1 ? "" : "s"}</span>`;
      const requestedLine =
        run.requested_agent || run.requested_model
          ? `${run.requested_agent ?? "auto"} / ${run.requested_model ?? "auto"}`
          : "Auto";
      const failuresHtml =
        run.ci_failures.length > 0
          ? `<div><strong>CI Failures (${run.ci_failures.length})</strong><ul class="detail-list">${run.ci_failures
              .map(
                (f) =>
                  `<li><span class="mono">${escapeHtml(f.workflow)} / ${escapeHtml(f.job)}</span> <span class="pill ${categoryTone(f.category)}">${escapeHtml(f.category)}</span> · recovered in ${f.recovered_in_bounces} bounce(s)${f.note ? ` — ${escapeHtml(f.note)}` : ""}</li>`,
              )
              .join("")}</ul></div>`
          : "";
      const fuckupsHtml =
        run.model_fuckups.length > 0
          ? `<div><strong>Model Fuckups (${run.model_fuckups.length})</strong><ul class="detail-list">${run.model_fuckups
              .map(
                (f) =>
                  `<li><span class="pill ${severityTone(f.severity)}">${escapeHtml(f.severity)}</span> <span class="pill purple">${escapeHtml(fuckupKindLabel(f.kind))}</span>${f.note ? ` — ${escapeHtml(f.note)}` : ""}</li>`,
              )
              .join("")}</ul></div>`
          : "";
      const refsHtml =
        run.shipped_refs.length > 0
          ? `<div><strong>Shipped Refs:</strong> ${run.shipped_refs
              .map((ref) => `<span class="pill muted mono">${escapeHtml(ref)}</span>`)
              .join(" ")}</div>`
          : "";
      const notesHtml = run.reviewer_notes
        ? `<div><strong>Reviewer Notes:</strong> ${escapeHtml(run.reviewer_notes)}</div>`
        : "";
      const overrideDetail = run.overridden_by_agent
        ? `<div><strong>Override:</strong> requested <span class="mono">${escapeHtml(requestedLine)}</span> → ran <span class="mono">${escapeHtml(run.actual_agent)} / ${escapeHtml(run.actual_model)}</span> (${escapeHtml(run.override_reason ?? "")})</div>`
        : `<div><strong>Routing:</strong> requested <span class="mono">${escapeHtml(requestedLine)}</span> → ran <span class="mono">${escapeHtml(run.actual_agent)} / ${escapeHtml(run.actual_model)}</span></div>`;

      return `<details class="run-item">
        <summary>
          <div class="run-left">
            <span class="pill ${outcomeTone(run.outcome)}">${escapeHtml(run.outcome)}</span>
            <strong class="mono">${escapeHtml(run.run_id)}</strong>
            <span class="pill muted">${escapeHtml(run.app)}</span>
            <span class="pill accent">${escapeHtml(run.actual_agent)} / ${escapeHtml(run.actual_model)}</span>
            ${overridePill}
          </div>
          <div class="run-right">
            ${ciPill}
            <span class="pill muted">C:${run.code_quality} S:${run.spec_fit} P:${run.proof_quality}</span>
            <span class="agent-tag">${escapeHtml(formatDurationSeconds(run.lead_time_seconds))}</span>
            <span class="agent-tag">${escapeHtml(when)}</span>
          </div>
        </summary>
        <div class="run-body">
          <div><strong>Chat:</strong> <span class="mono">${escapeHtml(run.chat_id)}</span> · <strong>Repo:</strong> <span class="mono">${escapeHtml(run.repo)}</span></div>
          ${overrideDetail}
          ${failuresHtml}
          ${fuckupsHtml}
          ${refsHtml}
          ${notesHtml}
        </div>
      </details>`;
    })
    .join("");
}

/** Renders the complete server-rendered `/models` dashboard HTML (or a public-safe auth shell when unauthenticated). */
export function renderModelsDashboardHtml(data: EvalQueryResponse | null): string {
  const authenticated = data !== null;
  const totals = data?.summary.totals;
  const filters = data?.filters ?? { agent: null, model: null, app: null, outcome: null, limit: 100 };

  const contentHtml = authenticated
    ? `
      <section class="card filter-bar" aria-label="Evaluation filters">
        ${renderFilterRow("App", "app", filters.app, data.summary.facets.apps, filters)}
        ${renderFilterRow("Agent", "agent", filters.agent, data.summary.facets.agents, filters)}
        ${renderFilterRow("Model", "model", filters.model, data.summary.facets.models, filters)}
        ${renderFilterRow("Outcome", "outcome", filters.outcome, data.summary.facets.outcomes, filters)}
      </section>

      <section class="kpi-grid" aria-label="Overall model quality summary">
        <div class="card">
          <div class="kpi-title">Evaluated Runs</div>
          <div class="kpi-big">${totals!.runs}</div>
          <div class="kpi-foot">${totals!.shipped_count} shipped (${totals!.shipped_rate_pct.toFixed(1)}%) · ${totals!.blocked_count} blocked</div>
        </div>
        <div class="card">
          <div class="kpi-title">First-Pass CI Rate</div>
          <div class="kpi-big">${totals!.first_pass_ci_pct.toFixed(1)}%</div>
          <div class="kpi-foot">Avg ${totals!.avg_bounces.toFixed(2)} bounce(s) · ${totals!.ci_failure_count} CI failure(s)</div>
        </div>
        <div class="card">
          <div class="kpi-title">Avg Rubric (1–5)</div>
          <div class="kpi-big">${formatScore(totals!.avg_code_quality)} / ${formatScore(totals!.avg_spec_fit)} / ${formatScore(totals!.avg_proof_quality)}</div>
          <div class="kpi-foot">Code quality · Spec fit · Proof quality</div>
        </div>
        <div class="card">
          <div class="kpi-title">Lead Time p50 &amp; Overrides</div>
          <div class="kpi-big">${escapeHtml(formatDurationSeconds(totals!.lead_time_p50_seconds))}</div>
          <div class="kpi-foot">Override rate ${totals!.override_rate_pct.toFixed(1)}% · ${totals!.fuckup_count} fuckup(s)</div>
        </div>
      </section>

      <section class="card" aria-label="Head-to-head model quality comparison">
        <div class="section-head">
          <div>
            <h2>Head-to-Head Model Quality</h2>
            <p class="subtitle">Grouped by actual <code>(agent, model)</code> execution pair across evaluated builder runs.</p>
          </div>
          <span class="pill muted">${data.summary.by_model.length} model pair(s)</span>
        </div>
        ${renderHeadToHeadTable(data.summary.by_model)}
      </section>

      <div class="split-grid">
        <section class="card" aria-label="CI failure breakdown by workflow and category">
          <div class="section-head">
            <div>
              <h2>CI Failure Breakdown</h2>
              <p class="subtitle">Grouped by workflow and closed failure category with mean recovery bounces.</p>
            </div>
            <span class="pill warn">${totals!.ci_failure_count} total</span>
          </div>
          ${renderCiBreakdown(data.summary.ci_failures)}
        </section>

        <section class="card" aria-label="Model fuckup taxonomy breakdown">
          <div class="section-head">
            <div>
              <h2>Model Fuckup Taxonomy</h2>
              <p class="subtitle">Explicit failure modes and severity distribution by model.</p>
            </div>
            <span class="pill err">${totals!.fuckup_count} total</span>
          </div>
          ${renderFuckupBreakdown(data.summary.model_fuckups.by_model)}
        </section>
      </div>

      <section class="card" aria-label="Recent delivery runs drill-down">
        <div class="section-head">
          <div>
            <h2>Recent Delivery Runs</h2>
            <p class="subtitle">Expand any run to inspect routing overrides, CI failures, fuckups, shipped refs, and reviewer notes.</p>
          </div>
          <span class="pill muted">${data.evals.length} shown</span>
        </div>
        ${renderRecentRuns(data.evals)}
      </section>`
    : `<div class="empty">Authenticate via Cloudflare Access or unlock with your runner/admin token above to load live model evaluation metrics.</div>`;

  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="robots" content="noindex, nofollow">
<title>FeedbackKit — Model Quality &amp; Builder Evals</title>
<style>${MODELS_DASHBOARD_CSS}</style>
</head>
<body>
<div class="shell">
  <header>
    <div>
      <div class="eyebrow">
        <span>FeedbackKit · Builder Quality &amp; Model Evals</span>
        <span class="pill ${authenticated ? "live" : "warn"}" id="modelsStatusPill">${authenticated ? `${totals!.runs} evaluated run(s)` : "Auth required"}</span>
      </div>
      <h1>Model Quality Dashboard</h1>
      <p class="subtitle">Head-to-head builder performance across first-pass CI, bounce rate, rubric scores, CI failures, and fuckup taxonomy.</p>
    </div>
    <nav class="nav" aria-label="Dashboard navigation">
      <a class="btn" href="/board">Kanban Board</a>
      <a class="btn" href="/changelog">Changelog</a>
      <a class="btn" href="/metrics">Metrics</a>
      <a class="btn active" href="/models">Models</a>
      <a class="btn" href="/about">System Tree</a>
      <a class="btn" href="/about/threads">Live Threads</a>
      <a class="btn" href="/about/worldview">Mental Model</a>
      <div class="size-group" role="group" aria-label="Text size">
        <button class="btn size-btn" data-size="normal" aria-pressed="true" type="button">A</button>
        <button class="btn size-btn" data-size="large" aria-pressed="false" type="button">A+</button>
        <button class="btn size-btn" data-size="huge" aria-pressed="false" type="button">A++</button>
      </div>
      <button class="btn" id="themeBtn" type="button">Theme</button>
    </nav>
  </header>

  <section class="auth-box${authenticated ? " hidden" : ""}" id="authBox" aria-label="Unlock model quality dashboard">
    <strong>Sign in required for model evaluations</strong>
    <p class="subtitle">Behind Cloudflare Access this renders automatically. Outside Access, enter your runner or admin token once (kept only in this browser).</p>
    <div class="auth-row">
      <input type="password" id="tokenInput" placeholder="Runner or Admin token…"/>
      <button class="btn" id="unlockBtn" type="button">Unlock</button>
    </div>
    <div class="subtitle" id="authError" style="color:var(--err);margin-top:0.4rem"></div>
  </section>

  <main id="modelsContent" style="display:flex;flex-direction:column;gap:1.1rem">
    ${contentHtml}
  </main>
</div>
${MODELS_DASHBOARD_SCRIPT}
</body>
</html>`;
}

/** Handles `GET /models`, server-rendering live D1 evaluation metrics when authenticated. */
export async function modelsHtmlResponse(
  request: Request,
  env: FeatureKitEnv,
  authenticated: boolean,
  nowMs: number,
): Promise<Response> {
  if (!authenticated) {
    return new Response(renderModelsDashboardHtml(null), {
      status: 200,
      headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
    });
  }
  const url = new URL(request.url);
  const parsedFilter = parseEvalFilter(url.searchParams);
  if (!parsedFilter.ok) {
    return Response.json({ error: "Invalid query parameters.", details: parsedFilter.errors }, { status: 400 });
  }
  const data = await queryBuilderRunEvals(env.DB, parsedFilter.value, nowMs);
  return new Response(renderModelsDashboardHtml(data), {
    status: 200,
    headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
  });
}
