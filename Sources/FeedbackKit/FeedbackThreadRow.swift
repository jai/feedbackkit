import AgentChatKit
import SwiftUI

/// One feedback row: its agentic title (or non-duplicated initial message), compact two-line status & age, optional
/// initial-request preview, non-contradictory shipped chips, and a sibling expand control when the text overflows so
/// toggling never opens the chat.
struct FeedbackThreadRow: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.dynamicTypeSize) private var typeSize
    let route: FeedbackRoute
    let title: String
    let date: Date?
    let isStacked: Bool
    let isSelected: Bool
    let thread: FeedbackThread?
    let custom: AnyView?
    let isExpanded: Bool
    var showsAreaChip = true
    var isUnread = false
    let open: () -> Void
    let toggleExpanded: () -> Void
    @State private var isTruncated = false
    @State private var rowLabelWidth: CGFloat = 0

    private var areaBadge: FeedbackArea? {
        guard custom == nil, showsAreaChip, let name = FeedbackArea.normalized(thread?.area) else {
            return nil
        }
        return FeedbackArea(name: name)
    }

    private var display: FeedbackInitialMessage.Display {
        guard custom == nil, let thread else {
            return FeedbackInitialMessage.Display(primary: title, primaryIsRawMessage: false, preview: nil)
        }
        return FeedbackInitialMessage.display(title: title, initialMessage: thread.initialMessage)
    }

    private var rowStatus: FeedbackStatus? {
        guard let thread else { return nil }
        return FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)
    }

    private var hasStatus: Bool {
        rowStatus != nil || thread?.ended == true
    }

    private var hasMeta: Bool {
        hasStatus || isUnread || date != nil
    }

    private var statusOnOwnLine: Bool {
        typeSize.isAccessibilitySize
    }

    private var showsShippedChips: Bool {
        FeedbackInitialMessage.showsShippedChips(status: rowStatus, shipped: thread?.shipped)
    }

    private var hasExpandableBody: Bool {
        custom == nil && (display.preview != nil || display.primaryIsRawMessage)
    }

    private var showsToggle: Bool {
        hasExpandableBody && FeedbackInitialMessage.showsToggle(isExpanded: isExpanded, isTruncated: isTruncated)
    }

    /// When `Show more` is visible, pair it with the trailing Area pill on one compact footer row so the row avoids an
    /// awkward stair-step while keeping `Show more` outside the `NavigationLink` / row button.
    private var showsAreaInFooter: Bool {
        showsToggle && areaBadge != nil
    }

    private var isEnded: Bool {
        thread?.ended == true
    }

    private var showsStackedChevron: Bool {
        #if os(iOS)
        isStacked
        #else
        false
        #endif
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button(action: open) {
                rowLabel
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("feedback-thread")
            if showsToggle {
                toggleFooter
                    .padding(.top, 2)
            }
        }
        .accessibilityAddTraits(isSelected && !isStacked ? .isSelected : [])
        .feedbackKeyboardDismissExcluded()
    }

    private var rowLabel: some View {
        Group {
            if let custom {
                HStack(alignment: .center, spacing: theme.spacing.sm) {
                    custom
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if showsStackedChevron {
                        FeedbackCardChevron()
                    }
                }
            } else {
                VStack(alignment: .leading, spacing: 6) {
                    HStack(alignment: .top, spacing: theme.spacing.sm) {
                        primaryText
                        if !statusOnOwnLine, hasMeta || showsStackedChevron {
                            HStack(alignment: .center, spacing: ChatSpace.xs) {
                                if hasMeta {
                                    rowMeta
                                }
                                if showsStackedChevron {
                                    FeedbackCardChevron()
                                }
                            }
                        }
                    }
                    if statusOnOwnLine, hasMeta {
                        rowMeta
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    if let preview = display.preview {
                        FeedbackInitialMessagePreview(
                            text: preview, isExpanded: isExpanded, isTruncated: $isTruncated
                        )
                    }
                    metadataRow
                }
                .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width in
                    if width > 0, abs(rowLabelWidth - width) > 0.5 {
                        rowLabelWidth = width
                    }
                }
                .accessibilityElement(children: .contain)
                // Greyed out: a reply can't reach its agent any more.
                .environment(\.chatTheme, isEnded ? theme.readOnly : theme)
            }
        }
        .contentShape(.rect)
    }

    /// Trailing-aligned Feature Area pill and leading shipped chips (`axiom: swiftui/layout`: `ViewThatFits` wraps
    /// cleanly at large Dynamic Type sizes instead of truncating either pill).
    @ViewBuilder
    private var metadataRow: some View {
        let shipped = showsShippedChips ? thread?.shipped : nil
        let area = showsAreaInFooter ? nil : areaBadge
        if let shipped, let area {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .center, spacing: ChatSpace.xs) {
                    FeedbackShippedChips(shipped: shipped)
                        .chatTextStyle(.meta)
                        .fixedSize(horizontal: true, vertical: false)
                    Spacer(minLength: ChatSpace.xs)
                    FeedbackAreaChip(area: area, isMuted: isEnded)
                        .fixedSize(horizontal: true, vertical: false)
                }
                VStack(alignment: .leading, spacing: ChatSpace.xs) {
                    FeedbackShippedChips(shipped: shipped)
                        .chatTextStyle(.meta)
                    HStack(spacing: 0) {
                        Spacer(minLength: 0)
                        FeedbackAreaChip(area: area, isMuted: isEnded)
                    }
                }
            }
        } else if let shipped {
            FeedbackShippedChips(shipped: shipped)
                .chatTextStyle(.meta)
        } else if let area {
            HStack(spacing: 0) {
                Spacer(minLength: 0)
                FeedbackAreaChip(area: area, isMuted: isEnded)
            }
        }
    }

    /// Sibling footer holding `Show more` (leading) and any Feature Area pill (trailing), constrained to `rowLabel`'s
    /// exact width so the Area pill aligns flush with every other row's trailing edge (even beside iOS chevrons).
    @ViewBuilder
    private var toggleFooter: some View {
        let toggle = FeedbackInitialMessageToggle(title: display.primary, isExpanded: isExpanded, toggle: toggleExpanded)
        if let areaBadge {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .center, spacing: ChatSpace.xs) {
                    toggle
                        .fixedSize(horizontal: true, vertical: false)
                    Spacer(minLength: ChatSpace.xs)
                    footerAreaChip(areaBadge)
                        .fixedSize(horizontal: true, vertical: false)
                }
                VStack(alignment: .leading, spacing: ChatSpace.xs) {
                    toggle
                    HStack(spacing: 0) {
                        Spacer(minLength: 0)
                        footerAreaChip(areaBadge)
                    }
                }
            }
            .frame(maxWidth: rowLabelWidth > 0 ? rowLabelWidth : .infinity, alignment: .leading)
        } else {
            toggle
        }
    }

    private func footerAreaChip(_ area: FeedbackArea) -> some View {
        FeedbackAreaChip(area: area, isMuted: isEnded)
            .environment(\.chatTheme, isEnded ? theme.readOnly : theme)
            .contentShape(.capsule)
            .onTapGesture(perform: open)
    }

    @ViewBuilder
    private var primaryText: some View {
        if display.primaryIsRawMessage {
            FeedbackInitialMessagePreview(
                text: display.primary, isExpanded: isExpanded, isTruncated: $isTruncated, style: .primaryMessage
            )
        } else {
            Text(display.primary)
                .chatTextStyle(.objectTitle)
                .foregroundStyle(theme.ink)
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    @ViewBuilder
    private var rowMeta: some View {
        if statusOnOwnLine {
            HStack(spacing: ChatSpace.sm) {
                if isUnread { FeedbackUnreadDot() }
                if let thread, hasStatus { FeedbackRowStatus(thread: thread) }
                if let date { ageText(date) }
            }
            .chatTextStyle(.meta)
            .fixedSize(horizontal: false, vertical: true)
        } else {
            VStack(alignment: .trailing, spacing: 2) {
                if isUnread || (thread != nil && hasStatus) {
                    HStack(spacing: 5) {
                        if isUnread { FeedbackUnreadDot() }
                        if let thread, hasStatus { FeedbackRowStatus(thread: thread) }
                    }
                }
                if let date { ageText(date) }
            }
            .chatTextStyle(.meta)
            .fixedSize()
        }
    }

    private func ageText(_ date: Date) -> some View {
        Text(ThreadTimeFormat().age(date, now: .now))
            .chatTextStyle(.meta)
            .monospacedDigit()
            .foregroundStyle(theme.inkQuiet)
    }
}

/// Subtle accent indicator for unread non-asking agent replies.
private struct FeedbackUnreadDot: View {
    var body: some View {
        Circle()
            .fill(Color.accentColor)
            .frame(width: 8, height: 8)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Unread reply")
            .accessibilityIdentifier("feedback-row-unread")
    }
}
