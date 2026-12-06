import { BuilderEvalOutcome, CiFailureCategory, ModelFuckupKind, ModelFuckupSeverity } from "./eval-domain.ts";

/** Escapes HTML special characters for safe server-rendered markup. */
export function escapeHtml(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

/** Formats a duration in seconds as a concise human-readable token (`45s`, `14m`, `2h 15m`). */
export function formatDurationSeconds(seconds: number | null): string {
  if (seconds === null) {
    return "—";
  }
  if (seconds < 60) {
    return `${seconds}s`;
  }
  const mins = Math.round(seconds / 60);
  if (mins < 60) {
    return `${mins}m`;
  }
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
}

/** Formats an optional rubric average (`1.00`..`5.00`) or an em-dash when absent. */
export function formatScore(value: number | null): string {
  return value === null ? "—" : value.toFixed(2);
}

/** Maps a closed `BuilderEvalOutcome` to its dashboard pill tone class. */
export function outcomeTone(outcome: BuilderEvalOutcome): string {
  switch (outcome) {
    case BuilderEvalOutcome.Shipped:
      return "live";
    case BuilderEvalOutcome.Blocked:
      return "warn";
    case BuilderEvalOutcome.Abandoned:
      return "err";
    default: {
      const unhandled: never = outcome;
      throw new Error(`UNHANDLED_OUTCOME_TONE: ${String(unhandled)}`);
    }
  }
}

/** Maps a closed `ModelFuckupSeverity` to its dashboard pill tone class. */
export function severityTone(severity: ModelFuckupSeverity): string {
  switch (severity) {
    case ModelFuckupSeverity.Low:
      return "muted";
    case ModelFuckupSeverity.Medium:
      return "warn";
    case ModelFuckupSeverity.High:
    case ModelFuckupSeverity.Critical:
      return "err";
    default: {
      const unhandled: never = severity;
      throw new Error(`UNHANDLED_SEVERITY_TONE: ${String(unhandled)}`);
    }
  }
}

/** Maps a closed `CiFailureCategory` to its dashboard pill tone class. */
export function categoryTone(category: CiFailureCategory): string {
  switch (category) {
    case CiFailureCategory.Lint:
    case CiFailureCategory.Unit:
      return "warn";
    case CiFailureCategory.Integration:
    case CiFailureCategory.Ui:
      return "purple";
    case CiFailureCategory.InfraFlake:
    case CiFailureCategory.Timeout:
      return "muted";
    case CiFailureCategory.Release:
    case CiFailureCategory.Deploy:
      return "err";
    case CiFailureCategory.Other:
      return "accent";
    default: {
      const unhandled: never = category;
      throw new Error(`UNHANDLED_CATEGORY_TONE: ${String(unhandled)}`);
    }
  }
}

/** Maps a closed `ModelFuckupKind` to its concise human-readable taxonomy label. */
export function fuckupKindLabel(kind: ModelFuckupKind): string {
  switch (kind) {
    case ModelFuckupKind.HallucinatedApi:
      return "Hallucinated API";
    case ModelFuckupKind.MissedSpec:
      return "Missed spec";
    case ModelFuckupKind.BrokeUnrelatedTest:
      return "Broke unrelated test";
    case ModelFuckupKind.PublicHygieneLeak:
      return "Public hygiene leak";
    case ModelFuckupKind.SkippedVerification:
      return "Skipped verification";
    case ModelFuckupKind.OverEngineered:
      return "Over-engineered";
    case ModelFuckupKind.LoopStall:
      return "Loop stall";
    case ModelFuckupKind.WrongScope:
      return "Wrong scope";
    case ModelFuckupKind.UiRegression:
      return "UI regression";
    default: {
      const unhandled: never = kind;
      throw new Error(`UNHANDLED_FUCKUP_KIND_LABEL: ${String(unhandled)}`);
    }
  }
}
