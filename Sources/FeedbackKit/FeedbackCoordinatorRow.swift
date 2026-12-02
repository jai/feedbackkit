import AgentChatKit
import SwiftUI

/// Pinned top entry for the app's persistent Coordinator conversation, cleanly separated from individual feedback
/// threads below. Tapping opens the existing Coordinator chat or starts one when none exists yet.
struct FeedbackCoordinatorRow: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.dynamicTypeSize) private var typeSize
    let thread: FeedbackThread?
    let isStacked: Bool
    let isSelected: Bool
    let open: () -> Void

    private var date: Date? {
        guard let createdAt = thread?.createdAt else { return nil }
        return try? Date(createdAt, strategy: .iso8601)
    }

    private var subtitle: String {
        if let message = thread?.initialMessage {
            let line = message.split(whereSeparator: \.isNewline)
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .first { !$0.isEmpty }
            if let line {
                return line
            }
        }
        return thread == nil
            ? "Start a persistent conversation for this app"
            : "Persistent conversation for this app"
    }

    private var statusOnOwnLine: Bool {
        typeSize.isAccessibilitySize
    }

    var body: some View {
        Group {
            if isStacked {
                NavigationLink(value: FeedbackRoute.coordinator) {
                    rowContent
                }
                .buttonStyle(.plain)
            } else {
                Button(action: open) {
                    rowContent
                }
                .buttonStyle(.plain)
            }
        }
        .accessibilityIdentifier("feedback-coordinator-row")
        .rowGround(isSelected: isSelected && !isStacked)
        .pinnedRow(isSelected: isSelected && !isStacked)
    }

    private var rowContent: some View {
        HStack(alignment: .center, spacing: theme.spacing.sm) {
            iconBadge
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: theme.spacing.xs) {
                    HStack(spacing: ChatSpace.xs) {
                        Text("Coordinator")
                            .chatTextStyle(.objectTitle)
                            .foregroundStyle(theme.ink)
                            .lineLimit(1)
                        Image(systemName: "pin.fill")
                            .imageScale(.small)
                            .foregroundStyle(theme.inkQuiet)
                            .accessibilityHidden(true)
                    }
                    Spacer(minLength: ChatSpace.xs)
                    if !statusOnOwnLine {
                        trailingMeta
                    }
                }
                if statusOnOwnLine {
                    trailingMeta
                }
                Text(subtitle)
                    .font(theme.font(.footnote))
                    .foregroundStyle(theme.inkQuiet)
                    .lineLimit(1)
            }
        }
        .contentShape(.rect)
        .accessibilityElement(children: .contain)
    }

    private var iconBadge: some View {
        Image(systemName: "bubble.left.and.text.bubble.right.fill")
            .imageScale(.medium)
            .foregroundStyle(.tint)
            .frame(width: 30, height: 30)
            .background(Color.accentColor.opacity(0.14), in: .circle)
            .accessibilityHidden(true)
    }

    @ViewBuilder
    private var trailingMeta: some View {
        if let thread {
            HStack(spacing: ChatSpace.xs) {
                FeedbackRowStatus(thread: thread)
                if let date {
                    Text(ThreadTimeFormat().age(date, now: .now))
                        .chatTextStyle(.meta)
                        .monospacedDigit()
                        .foregroundStyle(theme.inkQuiet)
                }
            }
            .fixedSize()
        } else {
            Text("Start")
                .chatTextStyle(.meta)
                .fontWeight(.semibold)
                .foregroundStyle(.tint)
                .fixedSize()
        }
    }
}
