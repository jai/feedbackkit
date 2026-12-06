import AgentChatKit
import SwiftUI

/// Pure display, deduplication, and truncation rules for a feedback list row.
enum FeedbackInitialMessage {
    /// Resolved primary headline and optional secondary message preview for a feedback row.
    struct Display: Equatable, Sendable {
        let primary: String
        /// True when no distinct agentic title exists yet and `primary` itself displays the raw initial message, so it
        /// collapses to `collapsedLineLimit` lines with inline expand instead of repeating in a preview block below.
        let primaryIsRawMessage: Bool
        let preview: String?
    }

    /// How many lines of the initial request show before the row offers an inline expand control.
    static let collapsedLineLimit = 3
    /// Longest auto-derived first line kept as a headline above remaining lines before collapsing the whole message.
    private static let maxAutoDerivedHeadlineLength = 140
    /// Shortest truncated stem treated as an auto-derived prefix of the initial message.
    private static let minTruncatedStemLength = 12

    /// Trimmed initial message text, or nil when absent or blank.
    static func normalized(_ raw: String?) -> String? {
        guard let trimmed = raw?.trimmingCharacters(in: .whitespacesAndNewlines), !trimmed.isEmpty else {
            return nil
        }
        return trimmed
    }

    /// Resolves a row's bold primary text and optional secondary message preview without duplicating raw message text
    /// when no distinct agentic title has been set yet.
    static func display(title: String, initialMessage: String?) -> Display {
        let cleanTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let message = normalized(initialMessage) else {
            return Display(primary: cleanTitle, primaryIsRawMessage: false, preview: nil)
        }
        if cleanTitle.isEmpty {
            return Display(primary: message, primaryIsRawMessage: true, preview: nil)
        }
        if message == cleanTitle {
            return Display(primary: cleanTitle, primaryIsRawMessage: false, preview: nil)
        }
        let parts = message.split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false)
        let firstLine = parts.first.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) } ?? message
        let rest = parts.count > 1 ? normalized(String(parts[1])) : nil

        if isAutoDerivedTitle(cleanTitle, from: message, firstLine: firstLine) {
            if let rest, !firstLine.isEmpty, firstLine.count <= maxAutoDerivedHeadlineLength {
                return Display(primary: firstLine, primaryIsRawMessage: false, preview: rest)
            }
            return Display(primary: message, primaryIsRawMessage: true, preview: nil)
        }
        return Display(primary: cleanTitle, primaryIsRawMessage: false, preview: message)
    }

    /// The initial message to show below a row's title, or nil when absent, blank, or already shown as the primary line.
    static func previewText(title: String, initialMessage: String?) -> String? {
        display(title: title, initialMessage: initialMessage).preview
    }

    /// Whether a title was auto-derived from the raw message rather than written as a distinct agentic description.
    static func isAutoDerivedTitle(_ title: String, from message: String, firstLine: String) -> Bool {
        if title == firstLine || title == sampleTitle(from: message) {
            return true
        }
        let stem: String? = if title.hasSuffix("…") {
            String(title.dropLast()).trimmingCharacters(in: .whitespacesAndNewlines)
        } else if title.hasSuffix("...") {
            String(title.dropLast(3)).trimmingCharacters(in: .whitespacesAndNewlines)
        } else {
            nil
        }
        guard let stem, stem.count >= minTruncatedStemLength else {
            return false
        }
        if firstLine.hasPrefix(stem) {
            return true
        }
        let collapsedMessage = message.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        let collapsedStem = stem.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        return collapsedMessage.hasPrefix(collapsedStem)
    }

    /// Whether the row should render `FeedbackShippedChips` below the preview. Active work (`.queued`, `.building`)
    /// hides stale shipped chips so a row never shows both "Building" and "main"; `.onMain` hides the redundant "main"
    /// chip because the green "Merged" status already conveys it.
    static func showsShippedChips(status: FeedbackStatus?, shipped: FeedbackShipped?) -> Bool {
        guard let shipped, shipped.stage != nil else {
            return false
        }
        switch status {
        case .queued, .building, .onMain:
            return false
        case .checksFailed, .pullRequestOpen, .released, .needsYou, .idle, nil:
            return true
        }
    }

    /// Collapses empty blank lines for the 3-line preview so paragraph breaks never leave an empty third line above
    /// the expand button; expanding restores the full verbatim spacing.
    static func collapsedText(_ text: String) -> String {
        text.split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
            .joined(separator: "\n")
    }

    /// Fast pre-layout check: explicit non-empty lines alone already exceed the collapsed preview limit.
    static func hasMoreLinesThanPreview(_ text: String, limit: Int = collapsedLineLimit) -> Bool {
        collapsedText(text).split(separator: "\n", omittingEmptySubsequences: false).count > limit
    }

    /// Whether the unconstrained text is taller than the collapsed line-limited preview at the same width.
    static func isTruncated(collapsedHeight: CGFloat, fullHeight: CGFloat, tolerance: CGFloat = 1) -> Bool {
        collapsedHeight > 0 && fullHeight > collapsedHeight + tolerance
    }

    /// Show the toggle whenever the preview overflows its collapsed lines, or while expanded so it can collapse back.
    static func showsToggle(isExpanded: Bool, isTruncated: Bool) -> Bool {
        isExpanded || isTruncated
    }

    static func toggleLabel(isExpanded: Bool) -> String {
        isExpanded ? "Show less" : "Show more"
    }

    static func toggleSymbol(isExpanded: Bool) -> String {
        isExpanded ? "chevron.up" : "chevron.down"
    }

    /// First line trimmed to 60 characters, matching the Worker's `titleOf`.
    static func sampleTitle(from text: String, untitled: String = "Screenshot") -> String {
        guard let trimmed = normalized(text) else {
            return untitled
        }
        let line = trimmed.split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false)
            .first.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) } ?? trimmed
        guard line.count > 60 else {
            return line
        }
        return "\(line.prefix(59))…"
    }

    static func sampleThread(id: String, text: String, createdAt: String) -> FeedbackThread {
        FeedbackThread(id: id, title: sampleTitle(from: text), createdAt: createdAt, initialMessage: text)
    }
}

/// The sender's initial request text: 3 lines when collapsed, full text when expanded, measuring whether the collapsed
/// text overflows at the row's actual width and Dynamic Type size.
struct FeedbackInitialMessagePreview: View {
    enum Style {
        case preview
        case primaryMessage
    }

    @Environment(\.chatTheme) private var theme
    let text: String
    let isExpanded: Bool
    @Binding var isTruncated: Bool
    var style: Style = .preview
    @State private var collapsedHeight: CGFloat = 0
    @State private var fullHeight: CGFloat = 0

    private var collapsedDisplayText: String {
        FeedbackInitialMessage.collapsedText(text)
    }

    var body: some View {
        switch style {
        case .preview:
            HStack(alignment: .firstTextBaseline, spacing: ChatSpace.xs) {
                Image(systemName: "paperplane.fill")
                    .symbolRenderingMode(.hierarchical)
                    .font(theme.font(.caption2))
                    .foregroundStyle(theme.inkQuiet)
                    .accessibilityLabel("Your message")
                    .accessibilityIdentifier("feedback-row-sent-marker")
                measuredText
            }
        case .primaryMessage:
            measuredText
        }
    }

    private var measuredText: some View {
        styledText(isExpanded ? text : collapsedDisplayText)
            .lineLimit(isExpanded ? nil : FeedbackInitialMessage.collapsedLineLimit)
            .multilineTextAlignment(.leading)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityIdentifier("feedback-row-initial-message")
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                guard !isExpanded else { return }
                collapsedHeight = height
                updateTruncation()
            }
            .background {
                // Measures full intrinsic height at the exact same width without changing the row's layout.
                styledText(collapsedDisplayText)
                    .lineLimit(nil)
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .hidden()
                    .accessibilityHidden(true)
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                        fullHeight = height
                        updateTruncation()
                    }
                    .clipped()
            }
            .onAppear {
                if FeedbackInitialMessage.hasMoreLinesThanPreview(text) {
                    isTruncated = true
                }
            }
            .onChange(of: text) { _, next in
                collapsedHeight = 0
                fullHeight = 0
                isTruncated = FeedbackInitialMessage.hasMoreLinesThanPreview(next)
            }
    }

    @ViewBuilder
    private func styledText(_ value: String) -> some View {
        switch style {
        case .preview:
            Text(value)
                .font(theme.font(.footnote))
                .foregroundStyle(theme.inkQuiet)
                .lineSpacing(2)
        case .primaryMessage:
            Text(value)
                .chatTextStyle(.objectTitle)
                .foregroundStyle(theme.ink)
        }
    }

    private func updateTruncation() {
        guard collapsedHeight > 0, fullHeight > 0 else { return }
        let truncated = FeedbackInitialMessage.isTruncated(collapsedHeight: collapsedHeight, fullHeight: fullHeight)
        if isTruncated != truncated {
            isTruncated = truncated
        }
    }
}

/// Inline expand/collapse button kept as a sibling of the row's navigation link/button so toggling never opens the chat.
struct FeedbackInitialMessageToggle: View {
    @Environment(\.chatTheme) private var theme
    let title: String
    let isExpanded: Bool
    let toggle: () -> Void

    var body: some View {
        let label = FeedbackInitialMessage.toggleLabel(isExpanded: isExpanded)
        Button(action: toggle) {
            HStack(spacing: theme.spacing.xs) {
                Text(label)
                Image(systemName: FeedbackInitialMessage.toggleSymbol(isExpanded: isExpanded))
                    .imageScale(.small)
            }
            .font(theme.font(.caption).weight(.medium))
            .foregroundStyle(.tint)
            .padding(.vertical, 4)
            .contentShape(.rect)
        }
        .buttonStyle(.borderless)
        .accessibilityLabel("\(label) for \(title)")
        .accessibilityIdentifier("feedback-row-toggle")
    }
}

extension FeedbackRequestsModel {
    func isExpanded(_ thread: String) -> Bool { expandedThreads.contains(thread) }

    func toggleExpanded(_ thread: String) {
        if expandedThreads.contains(thread) {
            expandedThreads.remove(thread)
        } else {
            expandedThreads.insert(thread)
        }
    }
}
