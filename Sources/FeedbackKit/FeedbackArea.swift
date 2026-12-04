import AgentChatKit
import SwiftUI

/// A product Feature Area tag attached to a feedback thread (for example "Alerts", "Workspaces", "PR Diff", or
/// "Ask AI") so active builders by feature area are immediately scannable across lists and boards.
public struct FeedbackArea: Equatable, Hashable, Identifiable, Sendable {
    public let name: String

    public init(name: String) {
        self.name = Self.normalized(name) ?? name
    }

    /// Case-insensitive identity so "PR Diff" and "pr diff" group together.
    public var id: String { name.lowercased() }

    /// Trimmed single-line area name, or nil when absent or blank.
    public static func normalized(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let collapsed = raw.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        return collapsed.isEmpty ? nil : collapsed
    }

    /// Semantic SF Symbol matching common feature area names, with a clean tag fallback for custom areas.
    public var symbolName: String {
        switch id {
        case "alerts", "alert", "reminders", "notifications":
            "bell.badge.fill"
        case "workspaces", "workspace":
            "folder.fill"
        case "questions", "question":
            "questionmark.bubble.fill"
        case "threads", "thread", "chat", "agents":
            "bubble.left.and.bubble.right.fill"
        case "pr diff", "diff", "review", "pull requests", "prs":
            "doc.text.magnifyingglass"
        case "ask ai", "ai", "assistant":
            "sparkles"
        case "sync", "network":
            "arrow.triangle.2.circlepath"
        case "settings", "preferences":
            "gearshape.fill"
        case "search":
            "magnifyingglass"
        case "feedback", "changelog", "board":
            "tray.full.fill"
        case "health", "food", "sleep":
            "heart.text.square.fill"
        default:
            "tag.fill"
        }
    }

    /// Deterministic accent tone for this Feature Area so row pills, filter chips, and section headers connect visually.
    public var tone: FeedbackAreaTone {
        switch id {
        case "threads", "thread", "chat", "agents":
            .blue
        case "workspaces", "workspace":
            .purple
        case "sync", "network":
            .teal
        case "alerts", "alert", "reminders", "notifications":
            .amber
        case "ask ai", "ai", "assistant":
            .pink
        case "pr diff", "diff", "review", "pull requests", "prs":
            .indigo
        case "search", "health", "food", "sleep":
            .emerald
        case "questions", "question":
            .coral
        case "settings", "preferences", "feedback", "changelog", "board":
            .plum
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

    /// Stable 64-bit FNV-1a tone index so custom areas keep the same color across launches and platforms.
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
    /// Nil represents threads without an assigned Feature Area ("General").
    public let area: FeedbackArea?
    public let threads: [FeedbackThread]
    /// Count of threads in this section with an active agent currently queued or building.
    public let activeCount: Int

    public init(area: FeedbackArea?, threads: [FeedbackThread], activeCount: Int) {
        self.area = area
        self.threads = threads
        self.activeCount = activeCount
    }

    public var id: String { area?.id ?? "_general" }
    public var title: String { area?.name ?? "General" }
    public var symbolName: String { area?.symbolName ?? "tray" }
}

/// Compact native capsule showing a thread's Feature Area icon and label in its deterministic accent tone
/// (`axiom: design/sf-symbols`).
struct FeedbackAreaChip: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let area: FeedbackArea
    var isMuted = false

    var body: some View {
        let tone = area.tone
        HStack(spacing: 4) {
            Image(systemName: area.symbolName)
                .symbolRenderingMode(.hierarchical)
                .imageScale(.small)
                .accessibilityHidden(true)
            Text(area.name)
                .lineLimit(1)
        }
        .font(theme.font(.caption2).weight(.semibold))
        .foregroundStyle(isMuted ? theme.inkQuiet : tone.foreground(for: colorScheme, contrast: contrast))
        .padding(.horizontal, 7)
        .padding(.vertical, 2.5)
        .background(isMuted ? theme.groundFill : tone.pillBackground(for: colorScheme), in: .capsule)
        .overlay {
            Capsule()
                .strokeBorder(
                    isMuted ? theme.line.opacity(0.6) : tone.pillBorder(for: colorScheme, contrast: contrast),
                    lineWidth: 1
                )
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("Area: \(area.name)")
        .accessibilityIdentifier("feedback-area-chip")
    }
}

/// Compact horizontal Feature Area filter strip and group-by-area toggle shown below the status filter bar whenever
/// threads carry Feature Area tags. Highlights areas with active builders so running work is obvious at a glance.
struct FeedbackAreaFilterBar: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let areas: [FeedbackAreaSummary]
    @Binding var selectedArea: String?
    @Binding var groupByArea: Bool

    var body: some View {
        ScrollView(.horizontal) {
            HStack(spacing: theme.spacing.xs) {
                groupToggle
                ForEach(areas) { summary in
                    areaPill(for: summary)
                }
            }
            .padding(.horizontal, theme.spacing.rowInsets.leading)
        }
        .scrollIndicators(.hidden)
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .fixedSize(horizontal: false, vertical: true)
        .padding(.top, 2)
        .padding(.bottom, verticalPadding)
        .background(theme.groundPage)
        .overlay(alignment: .bottom) {
            Divider()
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("feedback-area-filter-bar")
    }

    private var groupToggle: some View {
        Button {
            withAnimation(ChatMotion.fold) {
                groupByArea.toggle()
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: groupByArea ? "rectangle.3.group.fill" : "rectangle.3.group")
                    .symbolRenderingMode(.hierarchical)
                    .imageScale(.small)
                Text("By area")
                    .font(theme.font(.caption).weight(groupByArea ? .semibold : .medium))
            }
            .foregroundStyle(groupByArea ? Color.accentColor : theme.ink)
            .padding(.horizontal, ChatSpace.sm)
            .padding(.vertical, pillVerticalPadding)
            .frame(minHeight: pillMinHeight)
            .background(groupByArea ? Color.accentColor.opacity(0.16) : theme.groundCard, in: .capsule)
            .overlay {
                Capsule()
                    .strokeBorder(
                        groupByArea ? Color.accentColor.opacity(0.55) : theme.line.opacity(0.6),
                        lineWidth: 1
                    )
            }
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("Group by area")
        .accessibilityAddTraits(groupByArea ? .isSelected : [])
        .accessibilityIdentifier("feedback-group-by-area")
    }

    private func areaPill(for summary: FeedbackAreaSummary) -> some View {
        let isSelected = FeedbackArea.normalized(selectedArea)?.lowercased() == summary.area.id
        let tone = summary.area.tone
        let accent = tone.foreground(for: colorScheme, contrast: contrast)
        return Button {
            withAnimation(ChatMotion.fold) {
                selectedArea = isSelected ? nil : summary.area.name
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: summary.area.symbolName)
                    .symbolRenderingMode(.hierarchical)
                    .imageScale(.small)
                    .foregroundStyle(accent)
                Text(summary.area.name)
                    .font(theme.font(.caption).weight(isSelected ? .semibold : .medium))
                    .lineLimit(1)
                areaPillCount(for: summary, isSelected: isSelected, accent: accent)
            }
            .foregroundStyle(isSelected ? accent : theme.ink)
            .padding(.horizontal, ChatSpace.sm)
            .padding(.vertical, pillVerticalPadding)
            .frame(minHeight: pillMinHeight)
            .background(
                isSelected ? tone.selectedPillBackground(for: colorScheme) : theme.groundCard,
                in: .capsule
            )
            .overlay {
                Capsule()
                    .strokeBorder(
                        isSelected
                            ? tone.selectedPillBorder(for: colorScheme, contrast: contrast)
                            : tone.filterBorder(for: colorScheme, contrast: contrast),
                        lineWidth: 1
                    )
            }
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(accessibilityLabel(for: summary))
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .accessibilityIdentifier("feedback-area-filter-\(summary.area.accessibilityKey)")
    }

    @ViewBuilder
    private func areaPillCount(for summary: FeedbackAreaSummary, isSelected: Bool, accent: Color) -> some View {
        if summary.activeCount > 0 {
            Circle()
                .fill(theme.toneGood)
                .frame(width: 6, height: 6)
                .accessibilityHidden(true)
            Text("\(summary.activeCount)")
                .font(theme.font(.caption2).weight(.semibold))
                .monospacedDigit()
                .foregroundStyle(isSelected ? accent : theme.toneGood)
        } else {
            Text("\(summary.totalCount)")
                .font(theme.font(.caption2).weight(.semibold))
                .monospacedDigit()
                .foregroundStyle(isSelected ? accent : theme.inkQuiet)
        }
    }

    private func accessibilityLabel(for summary: FeedbackAreaSummary) -> String {
        if summary.activeCount > 0 {
            return "\(summary.area.name), \(summary.activeCount) active, \(summary.totalCount) total"
        }
        return "\(summary.area.name), \(summary.totalCount)"
    }

    private var verticalPadding: CGFloat {
        #if os(macOS)
        4
        #else
        6
        #endif
    }

    private var pillVerticalPadding: CGFloat {
        #if os(macOS)
        3
        #else
        5
        #endif
    }

    private var pillMinHeight: CGFloat {
        #if os(macOS)
        24
        #else
        28
        #endif
    }
}

/// Section header shown for each Feature Area group when group-by-area is enabled.
struct FeedbackAreaSectionHeader: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let group: FeedbackAreaGroup

    var body: some View {
        HStack(spacing: ChatSpace.xs) {
            Image(systemName: group.symbolName)
                .symbolRenderingMode(.hierarchical)
                .imageScale(.small)
                .foregroundStyle(group.area?.tone.foreground(for: colorScheme, contrast: contrast) ?? theme.inkQuiet)
                .accessibilityHidden(true)
            Text(group.title)
                .chatTextStyle(.meta)
                .fontWeight(.semibold)
                .foregroundStyle(theme.ink)
            if group.activeCount > 0 {
                Text("\(group.activeCount) active")
                    .font(theme.font(.caption2).weight(.semibold))
                    .foregroundStyle(theme.toneGood)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 1)
                    .background(theme.toneGood.opacity(0.14), in: .capsule)
            }
            Spacer(minLength: ChatSpace.xs)
            Text("\(group.threads.count)")
                .chatTextStyle(.meta)
                .monospacedDigit()
                .foregroundStyle(theme.inkQuiet)
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("feedback-area-section-\(group.id)")
    }
}
