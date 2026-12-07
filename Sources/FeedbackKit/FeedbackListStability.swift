import AgentChatKit
import Foundation
import SwiftUI

/// Preserves feedback list row order, filter membership, and Feature Area section order across background refreshes
/// while live status badges, filter counts, titles, and shipped chips continue updating in place.
struct FeedbackListPresentation: Equatable, Sendable {
    struct PinnedGroup: Equatable, Sendable {
        let id: String
        let area: FeedbackArea?
        var threadIDs: [String]
    }

    /// Pinned thread IDs for the flat list; nil means display canonical `filteredFeedbackThreads`.
    var pinnedThreadIDs: [String]?
    /// Pinned thread IDs for the top "Needs you" section; non-nil (including empty) freezes membership across refreshes.
    var pinnedNeedsYouIDs: [String]?
    /// Pinned section order and per-section thread IDs for `By area` mode; nil means display canonical `groupedFeedbackThreads`.
    var pinnedGroups: [PinnedGroup]?
    /// Pinned Feature Area pill order so filter chips stay steady during live status changes.
    var pinnedAreaIDs: [String]?

    /// True when at least one non-empty thread or section snapshot is pinned.
    var isPinned: Bool {
        !(pinnedThreadIDs ?? []).isEmpty || !(pinnedGroups ?? []).isEmpty
    }

    /// Captures the currently displayed layout before a background refresh updates `list`, unless already pinned.
    /// An empty presentation is never pinned so the first populated fetch renders immediately with no pending pill.
    mutating func pinIfNeeded(
        flatThreads: [FeedbackThread],
        groups: [FeedbackAreaGroup],
        areas: [FeedbackAreaSummary],
        needsYouThreads: [FeedbackThread] = []
    ) {
        guard !flatThreads.isEmpty || !groups.isEmpty else {
            return
        }
        let wasPinned = isPinned
        if pinnedThreadIDs?.isEmpty != false, !flatThreads.isEmpty {
            pinnedThreadIDs = flatThreads.map(\.id)
        }
        if pinnedNeedsYouIDs == nil || !wasPinned {
            pinnedNeedsYouIDs = needsYouThreads.map(\.id)
        }
        if pinnedGroups?.isEmpty != false, !groups.isEmpty {
            pinnedGroups = groups.map {
                PinnedGroup(id: $0.id, area: $0.area, threadIDs: $0.threads.map(\.id))
            }
        }
        if pinnedAreaIDs?.isEmpty != false, !areas.isEmpty {
            pinnedAreaIDs = areas.map(\.id)
        }
    }

    /// Clears pinned order and membership so the list syncs immediately to canonical order.
    mutating func reset() {
        pinnedThreadIDs = nil
        pinnedNeedsYouIDs = nil
        pinnedGroups = nil
        pinnedAreaIDs = nil
    }

    /// Resets any pinned snapshot that has zero surviving rows in `allAvailable` (for example empty or stale IDs) so
    /// newly arrived rows populate immediately instead of leaving a stale pending state.
    mutating func resetIfUnmatched(in allAvailable: [FeedbackThread]) {
        guard pinnedThreadIDs != nil || pinnedNeedsYouIDs != nil || pinnedGroups != nil || pinnedAreaIDs != nil else {
            return
        }
        let availableIDs = Set(allAvailable.map(\.id))
        if !hasSurvivingPinnedRows(in: availableIDs) {
            reset()
        }
    }

    /// Removes one user-archived thread from the pinned snapshot in place without rearranging remaining rows.
    mutating func remove(_ threadID: String) {
        if var ids = pinnedThreadIDs {
            ids.removeAll { $0 == threadID }
            pinnedThreadIDs = ids.isEmpty ? nil : ids
        }
        if var needsYou = pinnedNeedsYouIDs {
            needsYou.removeAll { $0 == threadID }
            pinnedNeedsYouIDs = pinnedThreadIDs == nil ? nil : needsYou
        }
        if var groups = pinnedGroups {
            groups = groups.compactMap { group in
                var updated = group
                updated.threadIDs.removeAll { $0 == threadID }
                return updated.threadIDs.isEmpty ? nil : updated
            }
            pinnedGroups = groups.isEmpty ? nil : groups
        }
    }

    /// Projects the latest live `FeedbackThread` values onto the pinned "Needs you" top section order so rows never
    /// jump into or out of the top section while the user is reading or scrolling.
    func displayedNeedsYou(
        canonical: [FeedbackThread],
        allAvailable: [FeedbackThread]
    ) -> [FeedbackThread] {
        guard let pinnedNeedsYouIDs else { return canonical }
        let byID = Dictionary(uniqueKeysWithValues: allAvailable.map { ($0.id, $0) })
        guard hasSurvivingPinnedRows(in: Set(byID.keys)) else { return canonical }
        return pinnedNeedsYouIDs.compactMap { byID[$0] }
    }

    /// Projects the latest live `FeedbackThread` values onto the pinned flat order so status badges, titles, and
    /// shipped chips update in place without inserting, deleting, or moving rows under the user.
    func displayedThreads(
        canonical: [FeedbackThread],
        allAvailable: [FeedbackThread]
    ) -> [FeedbackThread] {
        guard let pinnedThreadIDs, !pinnedThreadIDs.isEmpty else { return canonical }
        let byID = Dictionary(uniqueKeysWithValues: allAvailable.map { ($0.id, $0) })
        let projected = pinnedThreadIDs.compactMap { byID[$0] }
        return projected.isEmpty ? canonical : projected
    }

    /// Projects the latest live `FeedbackThread` values and active builder counts onto pinned Feature Area sections so
    /// sections never leapfrog each other while the user is reading or scrolling.
    func displayedGroups(
        canonical: [FeedbackAreaGroup],
        allAvailable: [FeedbackThread]
    ) -> [FeedbackAreaGroup] {
        guard let pinnedGroups, !pinnedGroups.isEmpty else { return canonical }
        let byID = Dictionary(uniqueKeysWithValues: allAvailable.map { ($0.id, $0) })
        let projected: [FeedbackAreaGroup] = pinnedGroups.compactMap { group in
            let threads = group.threadIDs.compactMap { byID[$0] }
            guard !threads.isEmpty else { return nil }
            let active = threads.count { thread in
                FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)?.isActiveWork == true
            }
            return FeedbackAreaGroup(area: group.area, threads: threads, activeCount: active)
        }
        return projected.isEmpty ? canonical : projected
    }

    /// Projects live counts onto pinned area chip order, appending newly discovered areas at the trailing end.
    func displayedAreas(canonical: [FeedbackAreaSummary]) -> [FeedbackAreaSummary] {
        guard let pinnedAreaIDs, !pinnedAreaIDs.isEmpty else { return canonical }
        let byID = Dictionary(uniqueKeysWithValues: canonical.map { ($0.id, $0) })
        var ordered = pinnedAreaIDs.compactMap { byID[$0] }
        let seen = Set(ordered.map(\.id))
        ordered.append(contentsOf: canonical.filter { !seen.contains($0.id) })
        return ordered
    }

    private func hasSurvivingPinnedRows(in availableIDs: Set<String>) -> Bool {
        if let pinnedThreadIDs, pinnedThreadIDs.contains(where: { availableIDs.contains($0) }) {
            return true
        }
        if let pinnedGroups, pinnedGroups.contains(where: { group in
            group.threadIDs.contains(where: { availableIDs.contains($0) })
        }) {
            return true
        }
        return false
    }
}

extension FeedbackRequestsModel {
    /// True when at least one feedback row is currently displayed in the active list presentation.
    var hasDisplayedFeedbackRows: Bool {
        if groupByArea {
            return !displayedNeedsYouThreads.isEmpty || !displayedRemainingGroupedFeedbackThreads.isEmpty
        }
        return !displayedFeedbackThreads.isEmpty
    }
    /// Flat feedback threads currently displayed, keeping pinned order and membership steady during background refreshes
    /// while projecting live status, title, shipped, and area updates in place.
    var displayedFeedbackThreads: [FeedbackThread] {
        listPresentation.displayedThreads(canonical: filteredFeedbackThreads, allAvailable: feedbackThreads)
    }

    /// Area-grouped feedback sections currently displayed, keeping section order and thread placement steady during
    /// background refreshes while updating each row's status and each section's active count live.
    var displayedGroupedFeedbackThreads: [FeedbackAreaGroup] {
        listPresentation.displayedGroups(canonical: groupedFeedbackThreads, allAvailable: feedbackThreads)
    }

    /// Feature Area filter pills in a stable horizontal order with live active and total counts.
    var displayedAvailableAreas: [FeedbackAreaSummary] {
        listPresentation.displayedAreas(canonical: availableAreas)
    }

    /// Number of newly arrived matching threads not yet shown in the pinned list.
    var pendingNewThreadCount: Int {
        let displayedIDs: Set<String> = if groupByArea {
            Set(displayedNeedsYouThreads.map(\.id))
                .union(displayedRemainingGroupedFeedbackThreads.flatMap { $0.threads.map(\.id) })
        } else {
            Set(displayedFeedbackThreads.map(\.id))
        }
        return filteredFeedbackThreads.count { !displayedIDs.contains($0.id) }
    }

    /// True when canonical sort order, "Needs you" top-section membership, section order, or filter membership differs
    /// from the currently pinned display.
    var hasPendingListOrderChanges: Bool {
        if displayedNeedsYouThreads.map(\.id) != needsYouFeedbackThreads.map(\.id) {
            return true
        }
        if groupByArea {
            let displayed = displayedRemainingGroupedFeedbackThreads
            let canonical = remainingGroupedFeedbackThreads
            guard displayed.count == canonical.count else { return true }
            return zip(displayed, canonical).contains { lhs, rhs in
                lhs.id != rhs.id || lhs.threads.map(\.id) != rhs.threads.map(\.id)
            }
        }
        return displayedRemainingFeedbackThreads.map(\.id) != remainingFeedbackThreads.map(\.id)
    }

    /// Concise label for the floating update pill when deferred order or new-thread changes are waiting.
    var pendingListUpdateLabel: String {
        let newCount = pendingNewThreadCount
        if newCount > 0, statusFilter == .all, areaFilter == nil, !hasActiveSearchQuery {
            return "\(newCount) new"
        }
        return "List updated"
    }

    /// Captures the current displayed layout before a background update mutates `list`.
    func pinCurrentPresentation() {
        listPresentation.pinIfNeeded(
            flatThreads: filteredFeedbackThreads,
            groups: groupedFeedbackThreads,
            areas: availableAreas,
            needsYouThreads: needsYouFeedbackThreads
        )
    }

    /// Commits any deferred re-sorting, section reordering, filter changes, or newly arrived threads into view.
    func applyPendingListOrder() {
        listPresentation.reset()
        listOrderResetRevision += 1
    }
}

/// Floating pill surfaced at the top of the list when background refreshes have deferred row or section order updates.
struct FeedbackPendingOrderPill: View {
    @Environment(\.chatTheme) private var theme
    let label: String
    let apply: () -> Void

    var body: some View {
        Button(action: apply) {
            HStack(spacing: ChatSpace.xs) {
                Image(systemName: "arrow.up.circle.fill")
                    .symbolRenderingMode(.hierarchical)
                    .imageScale(.small)
                Text(label)
                    .font(theme.font(.footnote).weight(.semibold))
            }
            .foregroundStyle(Color.accentColor)
            .padding(.horizontal, ChatSpace.md)
            .padding(.vertical, 6)
            .background(.ultraThinMaterial, in: .capsule)
            .overlay {
                Capsule()
                    .strokeBorder(Color.accentColor.opacity(0.35), lineWidth: 1)
            }
            .shadow(color: .black.opacity(0.08), radius: 6, y: 2)
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .padding(.top, ChatSpace.sm)
        .transition(.move(edge: .top).combined(with: .opacity))
        .accessibilityIdentifier("feedback-list-order-update")
    }
}
