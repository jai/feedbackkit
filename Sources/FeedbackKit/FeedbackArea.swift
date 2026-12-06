import Foundation

/// A coarse product Feature Area bucket attached to a feedback thread (for example "Alerts", "Threads",
/// "UI & Design", or "Workspaces") so active builders and grouped lists stay scannable across screens.
public struct FeedbackArea: Equatable, Hashable, Identifiable, Sendable {
    /// Canonical catch-all bucket name, always ordered last in filter bars and grouped sections.
    public static let otherName = FeedbackAreaNormalization.otherName

    /// Coarse canonical Feature Area buckets in display order (alphabetical, with `Other` last).
    public static let canonicalNames = FeedbackAreaNormalization.canonicalNames

    public let name: String

    public init(name: String) {
        self.name = Self.normalized(name) ?? Self.otherName
    }

    /// Case-insensitive identity so variants of the same bucket group together.
    public var id: String { name.lowercased() }

    /// True when this area represents the trailing catch-all `"Other"` bucket.
    public var isOther: Bool { id == Self.otherName.lowercased() }

    /// Folds a raw Feature Area label into a coarse canonical bucket, or returns `nil` when absent or blank.
    public static func normalized(_ raw: String?) -> String? {
        FeedbackAreaNormalization.normalize(raw)
    }

    /// Case-insensitive alphabetical ordering that always places `"Other"` at the end.
    public static func sortsBefore(_ lhs: FeedbackArea, _ rhs: FeedbackArea) -> Bool {
        FeedbackAreaNormalization.sortsBefore(lhs.name, rhs.name)
    }

    /// Semantic SF Symbol matching each canonical Feature Area bucket, with a clean tag fallback.
    public var symbolName: String {
        switch id {
        case "alerts":
            "bell.badge.fill"
        case "feedback":
            "tray.full.fill"
        case "release & ci":
            "shippingbox.fill"
        case "settings":
            "gearshape.fill"
        case "stability":
            "bolt.shield.fill"
        case "threads":
            "bubble.left.and.bubble.right.fill"
        case "ui & design":
            "paintbrush.fill"
        case "workspaces":
            "folder.fill"
        default:
            "tag.fill"
        }
    }

    /// Deterministic accent tone for this Feature Area so row pills, filter chips, and section headers connect visually.
    public var tone: FeedbackAreaTone {
        switch id {
        case "alerts":
            .amber
        case "feedback":
            .plum
        case "release & ci":
            .coral
        case "settings":
            .emerald
        case "stability":
            .teal
        case "threads":
            .blue
        case "ui & design":
            .pink
        case "workspaces":
            .purple
        case "other":
            .indigo
        default:
            Self.stableTone(for: id)
        }
    }

    /// Lowercase hyphenated identifier segment for accessibility identifiers and UI tests.
    public var accessibilityKey: String {
        let scalars = id.unicodeScalars.map { scalar -> Character in
            CharacterSet.alphanumerics.contains(scalar) ? Character(scalar) : "-"
        }
        return String(scalars)
            .split(separator: "-")
            .joined(separator: "-")
    }

    /// Stable 64-bit FNV-1a tone index so any future bucket keeps the same color across launches and platforms.
    private static func stableTone(for key: String) -> FeedbackAreaTone {
        var hash: UInt64 = 14_695_981_039_346_656_037
        for byte in key.utf8 {
            hash ^= UInt64(byte)
            hash &*= 1_099_511_628_211
        }
        let all = FeedbackAreaTone.allCases
        return all[Int(hash % UInt64(all.count))]
    }
}

/// Per-area thread and active-agent counts shown in the Feature Area filter strip.
public struct FeedbackAreaSummary: Equatable, Hashable, Identifiable, Sendable {
    public let area: FeedbackArea
    public let totalCount: Int
    /// Count of threads in this area with an active agent currently queued or building.
    public let activeCount: Int

    public init(area: FeedbackArea, totalCount: Int, activeCount: Int) {
        self.area = area
        self.totalCount = totalCount
        self.activeCount = activeCount
    }

    public var id: String { area.id }
}

/// One grouped section when the feedback list is organized by Feature Area.
public struct FeedbackAreaGroup: Equatable, Identifiable, Sendable {
    /// Nil represents uncategorized / `"Other"` threads placed cleanly at the end.
    public let area: FeedbackArea?
    public let threads: [FeedbackThread]
    /// Count of threads in this section with an active agent currently queued or building.
    public let activeCount: Int

    public init(area: FeedbackArea?, threads: [FeedbackThread], activeCount: Int) {
        self.area = area
        self.threads = threads
        self.activeCount = activeCount
    }

    public var id: String { area?.id ?? FeedbackArea.otherName.lowercased() }
    public var title: String { area?.name ?? FeedbackArea.otherName }
    public var symbolName: String { area?.symbolName ?? "tag.fill" }
    public var accessibilityKey: String { area?.accessibilityKey ?? FeedbackArea.otherName.lowercased() }
}
