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
            return FeedbackListPartition.needsYou(thread)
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
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.feedbackCardHorizontalInset) private var horizontalInset
    @Binding var selection: FeedbackStatusFilter
    let count: (FeedbackStatusFilter) -> Int
    var showsBottomDivider = true
    var onReselect: (() -> Void)? = nil

    var body: some View {
        // Vertical padding stays outside the horizontal ScrollView and its height is fixed to the pills so UIKit never
        // extends this scroll view into the top navigation safe area or offsets the pills vertically on pop.
        ScrollView(.horizontal) {
            HStack(spacing: 6) {
                ForEach(FeedbackStatusFilter.allCases) { filter in
                    pill(for: filter)
                }
            }
            .animation(reduceMotion ? nil : ChatMotion.swap, value: selection)
            .padding(.horizontal, barHorizontalPadding)
        }
        .scrollIndicators(.hidden)
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .fixedSize(horizontal: false, vertical: true)
        .padding(.top, verticalPadding)
        .padding(.bottom, showsBottomDivider ? verticalPadding : 4)
        .background(theme.groundPage)
        .overlay(alignment: .bottom) {
            if showsBottomDivider {
                theme.line
                    .opacity(colorScheme == .dark ? 0.30 : 0.22)
                    .frame(height: FeedbackCardMetrics.hairline)
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("feedback-status-filter-bar")
    }

    private var barHorizontalPadding: CGFloat {
        #if os(macOS)
        ChatSpace.md
        #else
        horizontalInset
        #endif
    }

    private var verticalPadding: CGFloat {
        #if os(macOS)
        6
        #else
        ChatSpace.sm
        #endif
    }

    private func pill(for filter: FeedbackStatusFilter) -> some View {
        let isSelected = selection == filter
        let value = count(filter)
        let accent = accentColor(for: filter)
        let isDark = colorScheme == .dark
        return Button {
            if isSelected {
                withAnimation(FeedbackNeedsYouMotion.animation(reduceMotion: reduceMotion)) {
                    onReselect?()
                }
            } else {
                selection = filter
            }
        } label: {
            HStack(spacing: 5) {
                Text(filter.label)
                    .font(theme.font(.footnote).weight(isSelected ? .semibold : .medium))
                Text("\(value)")
                    .font(theme.font(.caption2).weight(.semibold))
                    .monospacedDigit()
                    .contentTransition(.numericText(value: Double(value)))
                    .foregroundStyle(countColor(for: filter, count: value, isSelected: isSelected, accent: accent))
                    .animation(FeedbackNeedsYouMotion.animation(reduceMotion: reduceMotion), value: value)
            }
            .foregroundStyle(isSelected ? accent : theme.ink)
            .padding(.horizontal, ChatSpace.md)
            .padding(.vertical, pillVerticalPadding)
            .frame(minHeight: pillMinHeight)
            .background(
                isSelected ? accent.opacity(isDark ? 0.22 : 0.14) : theme.groundCard,
                in: .capsule
            )
            .overlay {
                Capsule()
                    .strokeBorder(
                        isSelected
                            ? accent.opacity(isDark ? 0.62 : 0.48)
                            : theme.line.opacity(isDark ? 0.34 : 0.22),
                        lineWidth: 1
                    )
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

    /// Individual feedback threads matching the currently selected `statusFilter`, optional `areaFilter`, and
    /// client-side `searchQuery`.
    public var filteredFeedbackThreads: [FeedbackThread] {
        let selectedAreaKey = FeedbackArea.normalized(areaFilter)?.lowercased()
        let query = searchQuery
        return feedbackThreads.filter { thread in
            guard statusFilter.matches(thread) else { return false }
            guard Self.matchesArea(thread.area, selectedKey: selectedAreaKey) else { return false }
            return FeedbackSearch.matches(thread, query: query)
        }
    }

    /// Live count of individual feedback threads matching `filter` (scoped by `areaFilter` and `searchQuery` when set).
    public func count(for filter: FeedbackStatusFilter) -> Int {
        let selectedAreaKey = FeedbackArea.normalized(areaFilter)?.lowercased()
        let query = searchQuery
        return feedbackThreads.count { thread in
            guard filter.matches(thread) else { return false }
            guard Self.matchesArea(thread.area, selectedKey: selectedAreaKey) else { return false }
            return FeedbackSearch.matches(thread, query: query)
        }
    }

    /// Distinct coarse Feature Areas present across individual feedback threads, sorted alphabetically with `Other`
    /// placed last. Returns empty when no feedback thread carries an area tag.
    public var availableAreas: [FeedbackAreaSummary] {
        guard feedbackThreads.contains(where: { FeedbackArea.normalized($0.area) != nil }) else {
            return []
        }
        var counts: [String: (area: FeedbackArea, total: Int, active: Int)] = [:]
        for thread in feedbackThreads {
            let area = FeedbackArea(name: FeedbackArea.normalized(thread.area) ?? FeedbackArea.otherName)
            let isActive = FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)?.isActiveWork == true
            if var entry = counts[area.id] {
                entry.total += 1
                if isActive { entry.active += 1 }
                counts[area.id] = entry
            } else {
                counts[area.id] = (area: area, total: 1, active: isActive ? 1 : 0)
            }
        }
        return counts.values
            .sorted { FeedbackArea.sortsBefore($0.area, $1.area) }
            .map { FeedbackAreaSummary(area: $0.area, totalCount: $0.total, activeCount: $0.active) }
    }

    /// Filtered feedback threads grouped by coarse Feature Area, sorted alphabetically (case-insensitive) with
    /// uncategorized and `"Other"` threads placed cleanly at the end.
    public var groupedFeedbackThreads: [FeedbackAreaGroup] {
        var buckets: [String: (area: FeedbackArea, threads: [FeedbackThread], active: Int)] = [:]
        var otherThreads: [FeedbackThread] = []
        var otherActive = 0
        for thread in filteredFeedbackThreads {
            let isActive = FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)?.isActiveWork == true
            if let normalized = FeedbackArea.normalized(thread.area) {
                let area = FeedbackArea(name: normalized)
                if area.isOther {
                    otherThreads.append(thread)
                    if isActive { otherActive += 1 }
                } else if var bucket = buckets[area.id] {
                    bucket.threads.append(thread)
                    if isActive { bucket.active += 1 }
                    buckets[area.id] = bucket
                } else {
                    buckets[area.id] = (area: area, threads: [thread], active: isActive ? 1 : 0)
                }
            } else {
                otherThreads.append(thread)
                if isActive { otherActive += 1 }
            }
        }
        var groups = buckets.values
            .sorted { FeedbackArea.sortsBefore($0.area, $1.area) }
            .map { FeedbackAreaGroup(area: $0.area, threads: $0.threads, activeCount: $0.active) }
        if !otherThreads.isEmpty {
            groups.append(FeedbackAreaGroup(area: nil, threads: otherThreads, activeCount: otherActive))
        }
        return groups
    }

    /// Returns whether the given Feature Area section (`FeedbackAreaGroup.id` or area name) is currently collapsed.
    public func isAreaCollapsed(_ areaID: String) -> Bool {
        collapsedAreas.contains(Self.collapsedKey(for: areaID))
    }

    /// Returns whether the given Feature Area section is collapsed for display right now. Active search temporarily
    /// reveals matches inside collapsed sections without mutating `collapsedAreas`, so clearing search restores them.
    public func isAreaEffectivelyCollapsed(_ areaID: String) -> Bool {
        !hasActiveSearchQuery && isAreaCollapsed(areaID)
    }

    /// Collapses or expands a Feature Area section in `By area` mode while clearing any stale scroll anchor without
    /// unpinning deferred background order changes.
    public func toggleAreaCollapsed(_ areaID: String) {
        let key = Self.collapsedKey(for: areaID)
        if collapsedAreas.contains(key) {
            collapsedAreas.remove(key)
        } else {
            collapsedAreas.insert(key)
        }
        listOrderResetRevision += 1
    }

    private static func collapsedKey(for areaID: String) -> String {
        (FeedbackArea.normalized(areaID) ?? FeedbackArea.otherName).lowercased()
    }

    private static func matchesArea(_ threadArea: String?, selectedKey: String?) -> Bool {
        guard let selectedKey else { return true }
        let effectiveKey = (FeedbackArea.normalized(threadArea) ?? FeedbackArea.otherName).lowercased()
        return effectiveKey == selectedKey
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
