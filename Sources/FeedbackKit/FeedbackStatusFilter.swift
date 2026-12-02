import AgentChatKit
import SwiftUI

/// Status filter applied to the individual feedback list above the pinned Coordinator entry.
public enum FeedbackStatusFilter: String, CaseIterable, Identifiable, Hashable, Sendable {
    case all
    case needsYou = "needs_you"
    case working
    case shipped

    public var id: String { rawValue }

    public var label: String {
        switch self {
        case .all: "All"
        case .needsYou: "Needs you"
        case .working: "Working"
        case .shipped: "Shipped"
        }
    }

    public var accessibilityIdentifier: String {
        "feedback-filter-\(rawValue)"
    }

    /// Whether a feedback thread belongs in this filter bucket, matching the row's live `FeedbackStatus`.
    public func matches(_ thread: FeedbackThread) -> Bool {
        switch self {
        case .all:
            return true
        case .needsYou:
            return FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped) == .needsYou
        case .working:
            return FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)?.isActiveWork == true
        case .shipped:
            switch FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped) {
            case .onMain, .released, .pullRequestOpen, .checksFailed:
                return true
            default:
                return false
            }
        }
    }

    /// Helpful copy shown when a non-`all` filter has no matching feedback threads.
    var emptyMessage: String {
        switch self {
        case .all: FeedbackList.agentNotice
        case .needsYou: "Nothing needs your reply right now."
        case .working: "Nothing is building right now."
        case .shipped: "Nothing has shipped yet."
        }
    }
}

/// Native horizontal status filter bar pinned above the feedback list with live counts per status.
struct FeedbackStatusFilterBar: View {
    @Environment(\.chatTheme) private var theme
    @Binding var selection: FeedbackStatusFilter
    let count: (FeedbackStatusFilter) -> Int

    var body: some View {
        ScrollView(.horizontal) {
            HStack(spacing: theme.spacing.xs) {
                ForEach(FeedbackStatusFilter.allCases) { filter in
                    pill(for: filter)
                }
            }
            .padding(.horizontal, theme.spacing.rowInsets.leading)
            .padding(.vertical, verticalPadding)
        }
        .scrollIndicators(.hidden)
        .background(theme.groundPage)
        .overlay(alignment: .bottom) {
            Divider()
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("feedback-status-filter-bar")
    }

    private var verticalPadding: CGFloat {
        #if os(macOS)
        ChatSpace.xs
        #else
        ChatSpace.sm
        #endif
    }

    private func pill(for filter: FeedbackStatusFilter) -> some View {
        let isSelected = selection == filter
        let value = count(filter)
        let accent = accentColor(for: filter)
        return Button {
            withAnimation(ChatMotion.fold) {
                selection = filter
            }
        } label: {
            HStack(spacing: ChatSpace.xs) {
                Text(filter.label)
                    .font(theme.font(.footnote).weight(isSelected ? .semibold : .medium))
                Text("\(value)")
                    .font(theme.font(.caption).weight(.semibold))
                    .monospacedDigit()
                    .foregroundStyle(countColor(for: filter, count: value, isSelected: isSelected, accent: accent))
            }
            .foregroundStyle(isSelected ? accent : theme.ink)
            .padding(.horizontal, ChatSpace.md)
            .padding(.vertical, pillVerticalPadding)
            .frame(minHeight: pillMinHeight)
            .background(
                isSelected ? accent.opacity(0.16) : theme.groundCard,
                in: .capsule
            )
            .overlay {
                Capsule()
                    .strokeBorder(isSelected ? accent.opacity(0.55) : theme.line.opacity(0.6), lineWidth: 1)
            }
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(filter.label), \(value)")
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .accessibilityIdentifier(filter.accessibilityIdentifier)
    }

    private var pillVerticalPadding: CGFloat {
        #if os(macOS)
        4
        #else
        6
        #endif
    }

    private var pillMinHeight: CGFloat {
        #if os(macOS)
        28
        #else
        34
        #endif
    }

    private func accentColor(for filter: FeedbackStatusFilter) -> Color {
        switch filter {
        case .all, .working: .accentColor
        case .needsYou: theme.toneWaiting
        case .shipped: theme.toneGood
        }
    }

    private func countColor(
        for filter: FeedbackStatusFilter, count: Int, isSelected: Bool, accent: Color
    ) -> Color {
        if isSelected {
            return accent
        }
        if filter == .needsYou, count > 0 {
            return theme.toneWaiting
        }
        return theme.inkQuiet
    }
}

/// Pinned Coordinator lookup, status filtering, and route mapping on `FeedbackRequestsModel`.
extension FeedbackRequestsModel {
    /// True when the Worker routes feedback to public GitHub issues rather than a coding agent/coordinator.
    var isIssueMode: Bool { list.notice != nil }

    /// The app's active persistent Coordinator conversation, if one exists.
    public var coordinatorThread: FeedbackThread? {
        if let active = list.threads.first(where: { $0.isCoordinator && !$0.ended }) {
            return active
        }
        if let id = startedCoordinatorID, let match = list.threads.first(where: { $0.id == id && !$0.ended }) {
            return match
        }
        return nil
    }

    /// The list's chats less the archived ones, newest first.
    var visibleThreads: [FeedbackThread] { list.threads.filter { !archived.contains($0.id) } }

    /// Individual non-archived feedback threads (excluding the pinned Coordinator chat).
    public var feedbackThreads: [FeedbackThread] {
        let coordinatorID = coordinatorThread?.id
        return visibleThreads.filter { !$0.isCoordinator && $0.id != coordinatorID }
    }

    /// Individual feedback threads matching the currently selected `statusFilter`.
    public var filteredFeedbackThreads: [FeedbackThread] {
        feedbackThreads.filter { statusFilter.matches($0) }
    }

    /// Live count of individual feedback threads matching `filter`.
    public func count(for filter: FeedbackStatusFilter) -> Int {
        feedbackThreads.count(where: filter.matches)
    }

    /// The archived chats the list still has, newest first.
    var archivedThreads: [FeedbackThread] { list.threads.filter { archived.contains($0.id) } }

    /// The thread a conversation is, once it is one.
    func thread(for route: FeedbackRoute) -> String? {
        switch route {
        case .new(let id): started[id]
        case .thread(let id): id
        case .coordinator: coordinatorThread?.id ?? startedCoordinatorID
        }
    }

    /// Native selection may echo the same thread after a refresh. Keep its starting route and draft box then.
    func route(for selection: String?, keeping current: FeedbackRoute?) -> FeedbackRoute? {
        if selection == nil, case .coordinator = current { return .coordinator }
        if let selection, selection == coordinatorThread?.id { return .coordinator }
        if current.flatMap(thread(for:)) == selection { return current }
        return selection.map(FeedbackRoute.thread)
    }

    /// Where a requested chat shows: alone over the list in the narrow layout, picked in the wide one. A conversation
    /// started here that became that chat keeps its route, and so its draft.
    func open(
        _ request: FeedbackOpenRequest, stacked path: [FeedbackRoute], selected: FeedbackRoute?
    ) -> (path: [FeedbackRoute], selection: FeedbackRoute?) {
        let stacked = route(for: request.chat, keeping: path.last) ?? .thread(request.chat)
        return ([stacked], route(for: request.chat, keeping: selected))
    }

    func compose(reusing route: FeedbackRoute?) -> FeedbackRoute {
        if case .new(let id) = route, started[id] == nil {
            return .new(id)
        }
        return .new(UUID())
    }

    /// Its title: Coordinator for the pinned coordinator chat, else the list's, else the first words sent.
    func title(for route: FeedbackRoute) -> String? {
        if case .coordinator = route {
            return "Coordinator"
        }
        guard let id = thread(for: route) else {
            return nil
        }
        return list.threads.first { $0.id == id }?.title
            ?? chats[id]?.messages.first { $0.isJai }?.text
            ?? pending[route.box]?.text
    }
}
