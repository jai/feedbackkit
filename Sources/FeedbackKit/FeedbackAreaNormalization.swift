import Foundation

/// Coarse Feature Area normalization rules shared with the FeedbackKit Worker so filter bars and grouped lists stay
/// compact and scannable even when callers supply free-form area tags.
enum FeedbackAreaNormalization {
    struct Rule: Sendable {
        let area: String
        let phrases: [String]
        let tokens: Set<String>

        init(area: String, phrases: [String] = [], tokens: [String]) {
            self.area = area
            self.phrases = phrases
            self.tokens = Set(tokens)
        }
    }

    static let otherName = "Other"

    static let canonicalNames: [String] = [
        "Alerts",
        "Feedback",
        "Release & CI",
        "Settings",
        "Stability",
        "Threads",
        "UI & Design",
        "Workspaces",
        otherName,
    ]

    private static let canonicalByLower: [String: String] = Dictionary(
        uniqueKeysWithValues: canonicalNames.map { ($0.lowercased(), $0) }
    )

    private static let otherAliases: Set<String> = [
        "other", "general", "misc", "miscellaneous", "uncategorized", "unknown", "none", "n/a", "na",
    ]

    /// Priority-ordered rules matching specific domains ahead of cross-cutting buckets such as `UI & Design`.
    static let defaultRules: [Rule] = [
        Rule(
            area: "Release & CI",
            phrases: ["release clock", "release ops", "ci cd"],
            tokens: [
                "ci", "cd", "release", "releases", "deploy", "deployment", "deployments", "build", "builds",
                "workflow", "workflows", "pipeline", "pipelines", "testflight", "packaging", "distribution",
                "ops", "devops", "shipping", "versioning",
            ]
        ),
        Rule(
            area: "Feedback",
            phrases: ["bug report", "feature request", "feedback kit"],
            tokens: [
                "feedback", "feedbackkit", "changelog", "board", "kanban", "triage", "issue", "issues",
                "runner", "coordinator",
            ]
        ),
        Rule(
            area: "Alerts",
            phrases: ["push notification", "push notifications"],
            tokens: [
                "alert", "alerts", "notification", "notifications", "notify", "reminder", "reminders",
                "monitor", "monitors", "monitoring", "pager", "paging", "push", "apns", "badge", "badges",
                "digest", "digests", "alarm", "alarms", "escalation", "bell",
            ]
        ),
        Rule(
            area: "Threads",
            phrases: ["ask ai", "live status", "thread status"],
            tokens: [
                "thread", "threads", "chat", "chats", "message", "messages", "messaging", "conversation",
                "conversations", "question", "questions", "ai", "assistant", "agent", "agents", "reply",
                "replies", "composer", "transcript",
            ]
        ),
        Rule(
            area: "Workspaces",
            phrases: ["pull request", "pull requests", "code review", "code reviews", "pr list", "pr diff", "pr detail"],
            tokens: [
                "workspace", "workspaces", "project", "projects", "repo", "repos", "repository", "repositories",
                "folder", "folders", "file", "files", "branch", "branches", "git", "pr", "prs", "diff", "diffs",
                "review", "reviews", "merge", "commit", "commits",
            ]
        ),
        Rule(
            area: "Settings",
            phrases: ["sign in", "sign up", "log in"],
            tokens: [
                "setting", "settings", "preference", "preferences", "prefs", "config", "configuration",
                "auth", "authentication", "authorization", "oauth", "login", "signin", "signup", "account",
                "accounts", "profile", "onboarding", "permission", "permissions", "security", "token",
                "tokens", "keychain", "billing", "subscription", "paywall",
            ]
        ),
        Rule(
            area: "Stability",
            phrases: ["offline mode", "error handling"],
            tokens: [
                "stability", "stable", "sync", "syncing", "offline", "network", "networking", "crash",
                "crashes", "hang", "hangs", "freeze", "perf", "performance", "latency", "memory", "battery",
                "energy", "cache", "caching", "storage", "database", "sqlite", "d1", "architecture",
                "reliability", "resilience", "reconnect", "retry", "export", "import", "backup", "migration",
            ]
        ),
        Rule(
            area: "UI & Design",
            phrases: ["dark mode", "light mode", "dynamic type", "macos layout", "ui polish", "foldable ui"],
            tokens: [
                "ui", "ux", "design", "layout", "navigation", "nav", "search", "filter", "filters", "polish",
                "visual", "theme", "theming", "color", "colors", "contrast", "typography", "font", "fonts",
                "icon", "icons", "animation", "animations", "motion", "scroll", "scrolling", "foldable",
                "collapsible", "sidebar", "toolbar", "tab", "tabs", "sheet", "modal", "popover", "widget",
                "widgets", "accessibility", "a11y", "voiceover", "shortcut", "shortcuts", "keyboard",
                "gesture", "gestures", "swipe", "haptic", "haptics", "responsive", "ipad", "macos", "ios",
            ]
        ),
    ]

    /// Folds a raw Feature Area label into one of `canonicalNames`, or returns `nil` when absent or blank.
    static func normalize(_ raw: String?, rules: [Rule] = defaultRules) -> String? {
        guard let raw else { return nil }
        let collapsed = raw.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        guard !collapsed.isEmpty else { return nil }

        let lower = collapsed.lowercased()
        if let exact = canonicalByLower[lower] {
            return exact
        }
        if otherAliases.contains(lower) {
            return otherName
        }

        let tokens = tokenize(lower)
        guard !tokens.isEmpty else { return otherName }
        let tokenSet = Set(tokens)
        let paddedPhrase = " \(tokens.joined(separator: " ")) "

        for rule in rules {
            if rule.phrases.contains(where: { paddedPhrase.contains(" \($0) ") }) {
                return rule.area
            }
            if !rule.tokens.isDisjoint(with: tokenSet) {
                return rule.area
            }
        }
        return otherName
    }

    /// Case-insensitive alphabetical ordering that always places `"Other"` at the end.
    static func sortsBefore(_ lhs: String, _ rhs: String) -> Bool {
        let lhsIsOther = lhs.caseInsensitiveCompare(otherName) == .orderedSame
        let rhsIsOther = rhs.caseInsensitiveCompare(otherName) == .orderedSame
        if lhsIsOther != rhsIsOther {
            return !lhsIsOther
        }
        return lhs.localizedCaseInsensitiveCompare(rhs) == .orderedAscending
    }

    private static func tokenize(_ lower: String) -> [String] {
        var result: [String] = []
        var current = ""
        for scalar in lower.unicodeScalars {
            if CharacterSet.alphanumerics.contains(scalar) {
                current.unicodeScalars.append(scalar)
            } else if !current.isEmpty {
                result.append(current)
                current.removeAll(keepingCapacity: true)
            }
        }
        if !current.isEmpty {
            result.append(current)
        }
        return result
    }
}
