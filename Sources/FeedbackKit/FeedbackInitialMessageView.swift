import AgentChatKit
import SwiftUI

/// Pure display and truncation rules for a row's initial feedback message preview.
enum FeedbackInitialMessage {
    /// How many lines of the initial request show before the row offers an inline expand control.
    static let collapsedLineLimit = 3

    /// Trimmed initial message text, or nil when absent or blank.
    static func normalized(_ raw: String?) -> String? {
        guard let trimmed = raw?.trimmingCharacters(in: .whitespacesAndNewlines), !trimmed.isEmpty else {
            return nil
        }
        return trimmed
    }

    /// The initial message to show below a row's title, or nil when absent, blank, or already identical to the title.
    static func previewText(title: String, initialMessage: String?) -> String? {
        guard let message = normalized(initialMessage) else {
            return nil
        }
        let cleanTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        return message == cleanTitle ? nil : message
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

/// The sender's initial request in smaller secondary text under the row's title: 3 lines when collapsed, full text when
/// expanded, measuring whether the collapsed text overflows at the row's actual width and Dynamic Type size.
struct FeedbackInitialMessagePreview: View {
    @Environment(\.chatTheme) private var theme
    let text: String
    let isExpanded: Bool
    @Binding var isTruncated: Bool
    @State private var collapsedHeight: CGFloat = 0
    @State private var fullHeight: CGFloat = 0

    private var collapsedDisplayText: String {
        FeedbackInitialMessage.collapsedText(text)
    }

    var body: some View {
        Text(isExpanded ? text : collapsedDisplayText)
            .font(theme.font(.footnote))
            .foregroundStyle(theme.inkQuiet)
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
                Text(collapsedDisplayText)
                    .font(theme.font(.footnote))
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

/// One feedback row: its title, status, age, optional initial-request preview, shipped chips, and a sibling expand
/// control when the preview overflows so toggling never opens the chat.
struct FeedbackThreadRow: View {
    @Environment(\.chatTheme) private var theme
    let route: FeedbackRoute
    let title: String
    let date: Date?
    let isStacked: Bool
    let isSelected: Bool
    let thread: FeedbackThread?
    let custom: AnyView?
    let isExpanded: Bool
    let open: () -> Void
    let toggleExpanded: () -> Void
    @State private var isTruncated = false

    private var preview: String? {
        guard custom == nil, let thread else { return nil }
        return FeedbackInitialMessage.previewText(title: title, initialMessage: thread.initialMessage)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if isStacked {
                NavigationLink(value: route) {
                    rowLabel
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("feedback-thread")
            } else {
                Button(action: open) {
                    rowLabel
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("feedback-thread")
            }
            if preview != nil, FeedbackInitialMessage.showsToggle(isExpanded: isExpanded, isTruncated: isTruncated) {
                FeedbackInitialMessageToggle(title: title, isExpanded: isExpanded, toggle: toggleExpanded)
            }
        }
        .rowGround(isSelected: isSelected && !isStacked)
    }

    private var rowLabel: some View {
        Group {
            if let custom {
                custom
            } else {
                ChatThreadRow(title: title) {
                    HStack(spacing: ChatSpace.sm) {
                        if let thread {
                            FeedbackRowStatus(thread: thread)
                        }
                        if let date {
                            Text(ThreadTimeFormat().age(date, now: .now))
                                .chatTextStyle(.meta)
                                .monospacedDigit()
                                .foregroundStyle(theme.inkQuiet)
                        }
                    }
                } chips: {
                    if preview != nil || thread?.shipped != nil {
                        VStack(alignment: .leading, spacing: theme.spacing.xs) {
                            if let preview {
                                FeedbackInitialMessagePreview(
                                    text: preview, isExpanded: isExpanded, isTruncated: $isTruncated
                                )
                            }
                            if let shipped = thread?.shipped {
                                FeedbackShippedChips(shipped: shipped)
                            }
                        }
                    }
                }
                // Greyed out: a reply can't reach its agent any more.
                .environment(\.chatTheme, thread?.ended == true ? theme.readOnly : theme)
            }
        }
        .contentShape(.rect)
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
