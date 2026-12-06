import {
  BUILDER_EVAL_OUTCOMES,
  BuilderEvalOutcome,
  type BuilderRunEval,
  type CiFailureBreakdownRow,
  type CiFailureCategory,
  type EvalSummary,
  type ModelFuckupBreakdownRow,
  ModelFuckupKind,
  ModelFuckupSeverity,
  type ModelPairSummary,
} from "./eval-domain.ts";

function emptyKindCounts(): Record<ModelFuckupKind, number> {
  return {
    [ModelFuckupKind.HallucinatedApi]: 0,
    [ModelFuckupKind.MissedSpec]: 0,
    [ModelFuckupKind.BrokeUnrelatedTest]: 0,
    [ModelFuckupKind.PublicHygieneLeak]: 0,
    [ModelFuckupKind.SkippedVerification]: 0,
    [ModelFuckupKind.OverEngineered]: 0,
    [ModelFuckupKind.LoopStall]: 0,
    [ModelFuckupKind.WrongScope]: 0,
    [ModelFuckupKind.UiRegression]: 0,
  };
}

function emptySeverityCounts(): Record<ModelFuckupSeverity, number> {
  return {
    [ModelFuckupSeverity.Low]: 0,
    [ModelFuckupSeverity.Medium]: 0,
    [ModelFuckupSeverity.High]: 0,
    [ModelFuckupSeverity.Critical]: 0,
  };
}

function round1(value: number): number {
  return Math.round(value * 10) / 10;
}

function round2(value: number): number {
  return Math.round(value * 100) / 100;
}

function median(values: readonly number[]): number | null {
  if (values.length === 0) {
    return null;
  }
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  if (sorted.length % 2 === 1) {
    return sorted[mid];
  }
  return Math.round((sorted[mid - 1] + sorted[mid]) / 2);
}

/** Aggregates builder evaluation runs into per-(agent, model) stats, CI failure buckets, and fuckup breakdowns. */
export function aggregateBuilderRunEvals(
  evals: readonly BuilderRunEval[],
  allForFacets: readonly BuilderRunEval[] = evals,
): EvalSummary {
  const byModelMap = new Map<
    string,
    {
      agent: string;
      model: string;
      runs: number;
      shipped: number;
      blocked: number;
      abandoned: number;
      firstPass: number;
      bounces: number;
      codeSum: number;
      specSum: number;
      proofSum: number;
      leadTimes: number[];
      overrides: number;
      ciFailures: number;
      fuckups: number;
      criticalFuckups: number;
      byKind: Record<ModelFuckupKind, number>;
      bySeverity: Record<ModelFuckupSeverity, number>;
    }
  >();

  const ciMap = new Map<
    string,
    { workflow: string; category: CiFailureCategory; count: number; bounceSum: number; models: Map<string, number> }
  >();

  const totalByKind = emptyKindCounts();
  const totalBySeverity = emptySeverityCounts();

  let totalShipped = 0;
  let totalBlocked = 0;
  let totalAbandoned = 0;
  let totalFirstPass = 0;
  let totalBounces = 0;
  let totalCode = 0;
  let totalSpec = 0;
  let totalProof = 0;
  let totalOverrides = 0;
  let totalCiFailures = 0;
  let totalFuckups = 0;
  const allLeadTimes: number[] = [];

  for (const run of evals) {
    const modelKey = `${run.actual_agent}\u0000${run.actual_model}`;
    let bucket = byModelMap.get(modelKey);
    if (!bucket) {
      bucket = {
        agent: run.actual_agent,
        model: run.actual_model,
        runs: 0,
        shipped: 0,
        blocked: 0,
        abandoned: 0,
        firstPass: 0,
        bounces: 0,
        codeSum: 0,
        specSum: 0,
        proofSum: 0,
        leadTimes: [],
        overrides: 0,
        ciFailures: 0,
        fuckups: 0,
        criticalFuckups: 0,
        byKind: emptyKindCounts(),
        bySeverity: emptySeverityCounts(),
      };
      byModelMap.set(modelKey, bucket);
    }

    bucket.runs += 1;
    switch (run.outcome) {
      case BuilderEvalOutcome.Shipped:
        bucket.shipped += 1;
        totalShipped += 1;
        break;
      case BuilderEvalOutcome.Blocked:
        bucket.blocked += 1;
        totalBlocked += 1;
        break;
      case BuilderEvalOutcome.Abandoned:
        bucket.abandoned += 1;
        totalAbandoned += 1;
        break;
      default: {
        const unhandled: never = run.outcome;
        throw new Error(`UNHANDLED_EVAL_OUTCOME: ${String(unhandled)}`);
      }
    }

    if (run.first_pass_ci) {
      bucket.firstPass += 1;
      totalFirstPass += 1;
    }
    bucket.bounces += run.bounce_count;
    totalBounces += run.bounce_count;
    bucket.codeSum += run.code_quality;
    bucket.specSum += run.spec_fit;
    bucket.proofSum += run.proof_quality;
    totalCode += run.code_quality;
    totalSpec += run.spec_fit;
    totalProof += run.proof_quality;

    if (run.lead_time_seconds !== null) {
      bucket.leadTimes.push(run.lead_time_seconds);
      allLeadTimes.push(run.lead_time_seconds);
    }
    if (run.overridden_by_agent) {
      bucket.overrides += 1;
      totalOverrides += 1;
    }

    const modelLabel = `${run.actual_agent} / ${run.actual_model}`;
    for (const failure of run.ci_failures) {
      bucket.ciFailures += 1;
      totalCiFailures += 1;
      const ciKey = `${failure.workflow}\u0000${failure.category}`;
      let ciRow = ciMap.get(ciKey);
      if (!ciRow) {
        ciRow = {
          workflow: failure.workflow,
          category: failure.category,
          count: 0,
          bounceSum: 0,
          models: new Map(),
        };
        ciMap.set(ciKey, ciRow);
      }
      ciRow.count += 1;
      ciRow.bounceSum += failure.recovered_in_bounces;
      ciRow.models.set(modelLabel, (ciRow.models.get(modelLabel) ?? 0) + 1);
    }

    for (const fuckup of run.model_fuckups) {
      bucket.fuckups += 1;
      totalFuckups += 1;
      bucket.byKind[fuckup.kind] += 1;
      bucket.bySeverity[fuckup.severity] += 1;
      totalByKind[fuckup.kind] += 1;
      totalBySeverity[fuckup.severity] += 1;
      if (fuckup.severity === ModelFuckupSeverity.Critical) {
        bucket.criticalFuckups += 1;
      }
    }
  }

  const byModel: ModelPairSummary[] = [...byModelMap.values()]
    .map((b) => ({
      actual_agent: b.agent,
      actual_model: b.model,
      runs: b.runs,
      shipped_count: b.shipped,
      blocked_count: b.blocked,
      abandoned_count: b.abandoned,
      shipped_rate_pct: round1((b.shipped / b.runs) * 100),
      first_pass_ci_count: b.firstPass,
      first_pass_ci_pct: round1((b.firstPass / b.runs) * 100),
      avg_bounces: round2(b.bounces / b.runs),
      avg_code_quality: round2(b.codeSum / b.runs),
      avg_spec_fit: round2(b.specSum / b.runs),
      avg_proof_quality: round2(b.proofSum / b.runs),
      lead_time_p50_seconds: median(b.leadTimes),
      override_count: b.overrides,
      override_rate_pct: round1((b.overrides / b.runs) * 100),
      ci_failure_count: b.ciFailures,
      fuckup_count: b.fuckups,
      critical_fuckup_count: b.criticalFuckups,
    }))
    .sort(
      (a, b) =>
        b.runs - a.runs ||
        b.first_pass_ci_pct - a.first_pass_ci_pct ||
        a.actual_agent.localeCompare(b.actual_agent) ||
        a.actual_model.localeCompare(b.actual_model),
    );

  const ciFailures: CiFailureBreakdownRow[] = [...ciMap.values()]
    .map((c) => ({
      workflow: c.workflow,
      category: c.category,
      count: c.count,
      avg_recovery_bounces: round2(c.bounceSum / c.count),
      models: [...c.models.entries()]
        .map(([label, count]) => ({ label, count }))
        .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label)),
    }))
    .sort((a, b) => b.count - a.count || a.workflow.localeCompare(b.workflow) || a.category.localeCompare(b.category));

  const fuckupsByModel: ModelFuckupBreakdownRow[] = [...byModelMap.values()]
    .map((b) => ({
      actual_agent: b.agent,
      actual_model: b.model,
      total: b.fuckups,
      by_kind: b.byKind,
      by_severity: b.bySeverity,
    }))
    .sort(
      (a, b) =>
        b.total - a.total ||
        a.actual_agent.localeCompare(b.actual_agent) ||
        a.actual_model.localeCompare(b.actual_model),
    );

  const agentCounts = new Map<string, number>();
  const modelCounts = new Map<string, number>();
  const appCounts = new Map<string, number>();
  const outcomeCounts = new Map<BuilderEvalOutcome, number>();
  for (const run of allForFacets) {
    agentCounts.set(run.actual_agent, (agentCounts.get(run.actual_agent) ?? 0) + 1);
    modelCounts.set(run.actual_model, (modelCounts.get(run.actual_model) ?? 0) + 1);
    appCounts.set(run.app, (appCounts.get(run.app) ?? 0) + 1);
    outcomeCounts.set(run.outcome, (outcomeCounts.get(run.outcome) ?? 0) + 1);
  }

  const sortFacet = <T extends string>(map: Map<T, number>) =>
    [...map.entries()]
      .map(([value, count]) => ({ value, count }))
      .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));

  const n = evals.length;
  return {
    totals: {
      runs: n,
      shipped_count: totalShipped,
      blocked_count: totalBlocked,
      abandoned_count: totalAbandoned,
      shipped_rate_pct: n > 0 ? round1((totalShipped / n) * 100) : 0,
      first_pass_ci_pct: n > 0 ? round1((totalFirstPass / n) * 100) : 0,
      avg_bounces: n > 0 ? round2(totalBounces / n) : 0,
      avg_code_quality: n > 0 ? round2(totalCode / n) : null,
      avg_spec_fit: n > 0 ? round2(totalSpec / n) : null,
      avg_proof_quality: n > 0 ? round2(totalProof / n) : null,
      lead_time_p50_seconds: median(allLeadTimes),
      override_rate_pct: n > 0 ? round1((totalOverrides / n) * 100) : 0,
      ci_failure_count: totalCiFailures,
      fuckup_count: totalFuckups,
    },
    by_model: byModel,
    ci_failures: ciFailures,
    model_fuckups: {
      by_model: fuckupsByModel,
      by_kind: totalByKind,
      by_severity: totalBySeverity,
    },
    facets: {
      agents: sortFacet(agentCounts),
      models: sortFacet(modelCounts),
      apps: sortFacet(appCounts),
      outcomes: BUILDER_EVAL_OUTCOMES.filter((o) => (outcomeCounts.get(o) ?? 0) > 0).map((o) => ({
        value: o,
        count: outcomeCounts.get(o) ?? 0,
      })),
    },
  };
}
