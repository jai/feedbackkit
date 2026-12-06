/**
 * Coarse Feature Area taxonomy and extensible normalization rules.
 *
 * Keeps horizontal filter chip bars and grouped lists scannable by folding arbitrary free-form `--area` tags into a
 * bounded set of generic canonical buckets, with `Other` always sorted last.
 */

export const OTHER_AREA = "Other" as const;

export const CANONICAL_AREAS = [
  "Alerts",
  "Feedback",
  "Release & CI",
  "Settings",
  "Stability",
  "Threads",
  "UI & Design",
  "Workspaces",
  OTHER_AREA,
] as const;

export type CanonicalArea = (typeof CANONICAL_AREAS)[number];

export interface AreaNormalizationRule {
  readonly area: CanonicalArea;
  readonly phrases?: readonly string[];
  readonly tokens: readonly string[];
}

const MAX_AREA_LENGTH = 40;

const CANONICAL_BY_LOWER = new Map<string, CanonicalArea>(CANONICAL_AREAS.map((area) => [area.toLowerCase(), area]));

const OTHER_ALIASES = new Set([
  "other",
  "general",
  "misc",
  "miscellaneous",
  "uncategorized",
  "unknown",
  "none",
  "n/a",
  "na",
]);

/**
 * Priority-ordered matching rules. Specific product domains appear ahead of broad cross-cutting buckets (`UI & Design`)
 * so compound tags like `"Threads UI"` or `"Mac UI CI"` stay in their primary functional bucket.
 */
export const AREA_NORMALIZATION_RULES: readonly AreaNormalizationRule[] = [
  {
    area: "Release & CI",
    phrases: ["release clock", "release ops", "ci cd"],
    tokens: [
      "ci",
      "cd",
      "release",
      "releases",
      "deploy",
      "deployment",
      "deployments",
      "build",
      "builds",
      "workflow",
      "workflows",
      "pipeline",
      "pipelines",
      "testflight",
      "packaging",
      "distribution",
      "ops",
      "devops",
      "shipping",
      "versioning",
    ],
  },
  {
    area: "Feedback",
    phrases: ["bug report", "feature request", "feedback kit"],
    tokens: [
      "feedback",
      "feedbackkit",
      "changelog",
      "board",
      "kanban",
      "triage",
      "issue",
      "issues",
      "runner",
      "coordinator",
    ],
  },
  {
    area: "Alerts",
    phrases: ["push notification", "push notifications"],
    tokens: [
      "alert",
      "alerts",
      "notification",
      "notifications",
      "notify",
      "reminder",
      "reminders",
      "monitor",
      "monitors",
      "monitoring",
      "pager",
      "paging",
      "push",
      "apns",
      "badge",
      "badges",
      "digest",
      "digests",
      "alarm",
      "alarms",
      "escalation",
      "bell",
    ],
  },
  {
    area: "Threads",
    phrases: ["ask ai", "live status", "thread status"],
    tokens: [
      "thread",
      "threads",
      "chat",
      "chats",
      "message",
      "messages",
      "messaging",
      "conversation",
      "conversations",
      "question",
      "questions",
      "ai",
      "assistant",
      "agent",
      "agents",
      "reply",
      "replies",
      "composer",
      "transcript",
    ],
  },
  {
    area: "Workspaces",
    phrases: ["pull request", "pull requests", "code review", "code reviews", "pr list", "pr diff", "pr detail"],
    tokens: [
      "workspace",
      "workspaces",
      "project",
      "projects",
      "repo",
      "repos",
      "repository",
      "repositories",
      "folder",
      "folders",
      "file",
      "files",
      "branch",
      "branches",
      "git",
      "pr",
      "prs",
      "diff",
      "diffs",
      "review",
      "reviews",
      "merge",
      "commit",
      "commits",
    ],
  },
  {
    area: "Settings",
    phrases: ["sign in", "sign up", "log in"],
    tokens: [
      "setting",
      "settings",
      "preference",
      "preferences",
      "prefs",
      "config",
      "configuration",
      "auth",
      "authentication",
      "authorization",
      "oauth",
      "login",
      "signin",
      "signup",
      "account",
      "accounts",
      "profile",
      "onboarding",
      "permission",
      "permissions",
      "security",
      "token",
      "tokens",
      "keychain",
      "billing",
      "subscription",
      "paywall",
    ],
  },
  {
    area: "Stability",
    phrases: ["offline mode", "error handling"],
    tokens: [
      "stability",
      "stable",
      "sync",
      "syncing",
      "offline",
      "network",
      "networking",
      "crash",
      "crashes",
      "hang",
      "hangs",
      "freeze",
      "perf",
      "performance",
      "latency",
      "memory",
      "battery",
      "energy",
      "cache",
      "caching",
      "storage",
      "database",
      "sqlite",
      "d1",
      "architecture",
      "reliability",
      "resilience",
      "reconnect",
      "retry",
      "export",
      "import",
      "backup",
      "migration",
    ],
  },
  {
    area: "UI & Design",
    phrases: ["dark mode", "light mode", "dynamic type", "macos layout", "ui polish", "foldable ui"],
    tokens: [
      "ui",
      "ux",
      "design",
      "layout",
      "navigation",
      "nav",
      "search",
      "filter",
      "filters",
      "polish",
      "visual",
      "theme",
      "theming",
      "color",
      "colors",
      "contrast",
      "typography",
      "font",
      "fonts",
      "icon",
      "icons",
      "animation",
      "animations",
      "motion",
      "scroll",
      "scrolling",
      "foldable",
      "collapsible",
      "sidebar",
      "toolbar",
      "tab",
      "tabs",
      "sheet",
      "modal",
      "popover",
      "widget",
      "widgets",
      "accessibility",
      "a11y",
      "voiceover",
      "shortcut",
      "shortcuts",
      "keyboard",
      "gesture",
      "gestures",
      "swipe",
      "haptic",
      "haptics",
      "responsive",
      "ipad",
      "macos",
      "ios",
    ],
  },
];

/**
 * Normalizes a Feature Area tag into a canonical coarse bucket (`CANONICAL_AREAS`), or returns `null` when absent,
 * blank, non-string, or longer than 40 characters.
 */
export function normalizeArea(
  raw: unknown,
  rules: readonly AreaNormalizationRule[] = AREA_NORMALIZATION_RULES,
): CanonicalArea | null {
  if (typeof raw !== "string") {
    return null;
  }
  const clean = raw.replace(/\s+/g, " ").trim();
  if (clean.length === 0 || clean.length > MAX_AREA_LENGTH) {
    return null;
  }
  const lower = clean.toLowerCase();
  const exact = CANONICAL_BY_LOWER.get(lower);
  if (exact) {
    return exact;
  }
  if (OTHER_ALIASES.has(lower)) {
    return OTHER_AREA;
  }
  const tokens = lower.split(/[^a-z0-9]+/).filter(Boolean);
  if (tokens.length === 0) {
    return OTHER_AREA;
  }
  const tokenSet = new Set(tokens);
  const paddedPhrase = ` ${tokens.join(" ")} `;

  for (const rule of rules) {
    if (rule.phrases?.some((phrase) => paddedPhrase.includes(` ${phrase} `))) {
      return rule.area;
    }
    if (rule.tokens.some((token) => tokenSet.has(token))) {
      return rule.area;
    }
  }
  return OTHER_AREA;
}

/** Case-insensitive alphabetical comparator that always places `Other` at the end. */
export function compareAreas(lhs: string, rhs: string): number {
  const lhsIsOther = lhs.toLowerCase() === OTHER_AREA.toLowerCase();
  const rhsIsOther = rhs.toLowerCase() === OTHER_AREA.toLowerCase();
  if (lhsIsOther !== rhsIsOther) {
    return lhsIsOther ? 1 : -1;
  }
  return lhs.localeCompare(rhs, undefined, { sensitivity: "base" });
}
