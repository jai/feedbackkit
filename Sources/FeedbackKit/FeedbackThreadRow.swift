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
    let open: () -> Void
    let toggleExpanded: () -> Void
    @State private var isTruncated = false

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
        hasStatus || date != nil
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
            if hasExpandableBody, FeedbackInitialMessage.showsToggle(isExpanded: isExpanded, isTruncated: isTruncated) {
                FeedbackInitialMessageToggle(title: display.primary, isExpanded: isExpanded, toggle: toggleExpanded)
            }
        }
        .rowGround(isSelected: isSelected && !isStacked)
    }

    private var rowLabel: some View {
        Group {
            if let custom {
                custom
            } else {
                VStack(alignment: .leading, spacing: theme.spacing.xs) {
                    HStack(alignment: .top, spacing: theme.spacing.sm) {
                        primaryText
                        if !statusOnOwnLine, hasMeta {
                            rowMeta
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
                    if areaBadge != nil || (showsShippedChips && thread?.shipped != nil) {
                        HStack(spacing: ChatSpace.xs) {
                            if let areaBadge {
                                FeedbackAreaChip(area: areaBadge)
                            }
                            if showsShippedChips, let shipped = thread?.shipped {
                                FeedbackShippedChips(shipped: shipped)
                                    .chatTextStyle(.meta)
                            }
                        }
                    }
                }
                .padding(.vertical, theme.spacing.xs)
                .accessibilityElement(children: .contain)
                // Greyed out: a reply can't reach its agent any more.
                .environment(\.chatTheme, thread?.ended == true ? theme.readOnly : theme)
            }
        }
        .contentShape(.rect)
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
                if let thread, hasStatus {
                    FeedbackRowStatus(thread: thread)
                }
                if let date {
                    ageText(date)
                }
            }
            .chatTextStyle(.meta)
            .fixedSize(horizontal: false, vertical: true)
        } else {
            VStack(alignment: .trailing, spacing: 2) {
                if let thread, hasStatus {
                    FeedbackRowStatus(thread: thread)
                }
                if let date {
                    ageText(date)
                }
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
