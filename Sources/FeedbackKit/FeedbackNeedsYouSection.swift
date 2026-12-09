import AgentChatKit
import SwiftUI

/// Single source of truth for "Needs you" membership and list partitioning across the status filter pill,
/// the highlighted top "Needs you" section, section badges, and selection helpers.
///
/// Membership rule: a thread needs the user when its live `FeedbackStatus` is `.needsYou` — i.e., not ended,
/// not actively working, and the agent explicitly asked an open question (`asks == true`, even if something shipped
/// earlier). Non-asking replies settle to their shipped stage or `.idle` (with an unread dot until opened).
///
/// Scope notes:
/// - `FeedbackRequestsModel.needsAttentionCount` (the host app/tab badge) stays scoped to explicit open questions
///   (`FeedbackThread.needsAttention`, `asks == true`, including Coordinator) because non-question replies have no
///   read receipt to clear a global tab badge.
/// - On the Feedback list screen, the "Needs you" filter pill, row "Needs you" status badge, and highlighted top
///   "Needs you" section all derive from `FeedbackListPartition.needsYou(_:)` over `feedbackThreads` (excluding
///   Coordinator and archived rows, scoped by `areaFilter` and `searchQuery`), so counts and membership always
///   match under `.all` and `.needsYou`. Under `.working` or `.shipped`, the top section is intentionally hidden
///   while the "Needs you" pill continues reporting the live count for the active area/search scope.
public struct FeedbackListPartition: Equatable, Sendable {
    public let needsYou: [FeedbackThread]
    public let remaining: [FeedbackThread]

    public init(needsYou: [FeedbackThread], remaining: [FeedbackThread]) {
        self.needsYou = needsYou
        self.remaining = remaining
    }

    /// Single source of truth for whether a feedback thread belongs in "Needs you".
    public static func needsYou(_ thread: FeedbackThread) -> Bool {
        FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped) == .needsYou
    }

    /// Partitions `threads` into disjoint `needsYou` and `remaining` slices, preserving each slice's relative order.
    /// Every input thread appears in exactly one slice.
    public static func partition(_ threads: [FeedbackThread]) -> Self {
        var needsYou: [FeedbackThread] = []
        var remaining: [FeedbackThread] = []
        needsYou.reserveCapacity(threads.count)
        remaining.reserveCapacity(threads.count)
        for thread in threads {
            if Self.needsYou(thread) {
                needsYou.append(thread)
            } else {
                remaining.append(thread)
            }
        }
        return Self(needsYou: needsYou, remaining: remaining)
    }
}

extension FeedbackThread {
    /// True when this thread's live status is "Needs you" (`FeedbackListPartition.needsYou(_:)`).
    public var isNeedsYou: Bool {
        FeedbackListPartition.needsYou(self)
    }
}

/// Pure, non-duplicating projection separating items matching `FeedbackListPartition.needsYou(_:)` into a top
/// "Needs you" bucket above the remaining flat or area-grouped sections.
extension FeedbackRequestsModel {
    /// Canonical partition of `filteredFeedbackThreads` into "Needs you" and remaining rows.
    /// Public issue lists have no agent status, so all rows remain in `remaining`.
    public var feedbackListPartition: FeedbackListPartition {
        derivedQuerySnapshot().partition
    }

    /// Filtered feedback threads matching `FeedbackListPartition.needsYou(_:)`, preserving their canonical
    /// newest-first relative order.
    public var needsYouFeedbackThreads: [FeedbackThread] {
        derivedQuerySnapshot().partition.needsYou
    }

    /// Filtered feedback threads excluding items already surfaced in `needsYouFeedbackThreads`, so rows never duplicate
    /// between the top "Needs you" section and the lower list.
    public var remainingFeedbackThreads: [FeedbackThread] {
        derivedQuerySnapshot().partition.remaining
    }

    /// Area-grouped feedback sections excluding items already surfaced in `needsYouFeedbackThreads`, recomputing active
    /// counts and omitting any area section that becomes empty.
    public var remainingGroupedFeedbackThreads: [FeedbackAreaGroup] {
        derivedQuerySnapshot().remainingGroupedFeedbackThreads
    }

    /// Displayed threads inside the highlighted "Needs you" top section: promotes newly-matching rows immediately and
    /// demotes resolved rows immediately while preserving relative order among surviving pinned "Needs you" rows.
    var displayedNeedsYouThreads: [FeedbackThread] {
        guard listPresentation.pinnedNeedsYouIDs != nil else {
            return needsYouFeedbackThreads
        }
        return listPresentation.displayedNeedsYou(
            canonical: needsYouFeedbackThreads,
            allAvailable: feedbackThreads,
            isEligible: pinnedThreadSurvivesInList
        )
    }

    /// Displayed flat feedback threads below the "Needs you" top section, guaranteed disjoint from
    /// `displayedNeedsYouThreads`.
    var displayedRemainingFeedbackThreads: [FeedbackThread] {
        if listPresentation.pinnedThreadIDs == nil, listPresentation.pinnedNeedsYouIDs == nil {
            return remainingFeedbackThreads
        }
        let highlighted = Set(displayedNeedsYouThreads.map(\.id))
        return displayedFeedbackThreads.filter { !highlighted.contains($0.id) }
    }

    /// Displayed Feature Area sections below the "Needs you" top section, guaranteed disjoint from
    /// `displayedNeedsYouThreads`.
    var displayedRemainingGroupedFeedbackThreads: [FeedbackAreaGroup] {
        if listPresentation.pinnedGroups == nil, listPresentation.pinnedNeedsYouIDs == nil {
            return remainingGroupedFeedbackThreads
        }
        let highlighted = Set(displayedNeedsYouThreads.map(\.id))
        return Self.groupsExcluding(highlighted, from: displayedGroupedFeedbackThreads)
    }

    /// True when the prominent highlighted "Needs you" top section should appear above remaining list sections.
    var showsNeedsYouSection: Bool {
        !isIssueMode && !displayedNeedsYouThreads.isEmpty
    }

    nonisolated static func groupsExcluding(
        _ excludedIDs: Set<String>,
        from groups: [FeedbackAreaGroup]
    ) -> [FeedbackAreaGroup] {
        guard !excludedIDs.isEmpty else { return groups }
        return groups.compactMap { group in
            let remaining = group.threads.filter { !excludedIDs.contains($0.id) }
            guard !remaining.isEmpty else { return nil }
            let active = remaining.count { thread in
                FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)?.isActiveWork == true
            }
            return FeedbackAreaGroup(area: group.area, threads: remaining, activeCount: active)
        }
    }
}

extension FeedbackListPresentation {
    /// Projects the latest live `FeedbackThread` values onto the "Needs you" top section.
    /// Resolved rows leave immediately and newly matching rows promote immediately into their canonical position,
    /// while surviving pinned "Needs you" rows preserve their relative order so nothing swaps under the reader.
    func displayedNeedsYou(
        canonical: [FeedbackThread],
        allAvailable: [FeedbackThread],
        isEligible: (FeedbackThread) -> Bool = { _ in true }
    ) -> [FeedbackThread] {
        guard let pinnedNeedsYouIDs else { return canonical }
        let byID = Dictionary(uniqueKeysWithValues: allAvailable.map { ($0.id, $0) })
        guard hasSurvivingPinnedRows(in: byID, isEligible: isEligible) else { return canonical }
        let canonicalByID = Dictionary(uniqueKeysWithValues: canonical.map { ($0.id, $0) })
        var seen: Set<String> = []
        var kept: [FeedbackThread] = []
        for id in pinnedNeedsYouIDs where seen.insert(id).inserted {
            if let thread = canonicalByID[id] {
                kept.append(thread)
            }
        }
        let promoted = canonical.filter { !seen.contains($0.id) }
        return Self.merging(promoted, into: kept, canonicalOrder: canonical)
    }

    /// Records live-promoted "Needs you" threads into an active pinned snapshot at their canonical positions so a
    /// thread that promoted on a background refresh (or under the `.needsYou` filter) keeps a stable home if it
    /// later demotes before pending order is applied.
    mutating func syncPromotedNeedsYou(
        _ needsYou: [FeedbackThread],
        canonicalFlat: [FeedbackThread],
        canonicalGroups: @autoclosure () -> [FeedbackAreaGroup]
    ) {
        guard isPinned, !needsYou.isEmpty else { return }
        if var ids = pinnedThreadIDs {
            Self.insertMissingIDs(needsYou.map(\.id), into: &ids, canonicalIDs: canonicalFlat.map(\.id))
            pinnedThreadIDs = ids
        }
        if var pinnedNeeds = pinnedNeedsYouIDs {
            Self.insertMissingIDs(needsYou.map(\.id), into: &pinnedNeeds, canonicalIDs: needsYou.map(\.id))
            pinnedNeedsYouIDs = pinnedNeeds
        }
        if var groups = pinnedGroups {
            Self.insertMissingThreads(needsYou, into: &groups, canonicalGroups: canonicalGroups())
            pinnedGroups = groups
        }
    }

    static func merging(
        _ additions: [FeedbackThread],
        into base: [FeedbackThread],
        canonicalOrder: [FeedbackThread]
    ) -> [FeedbackThread] {
        guard !additions.isEmpty else { return base }
        let rankByID = Dictionary(uniqueKeysWithValues: canonicalOrder.enumerated().map { ($1.id, $0) })
        var merged = base
        for thread in additions {
            let rank = rankByID[thread.id] ?? Int.max
            let index = merged.firstIndex { (rankByID[$0.id] ?? Int.max) > rank } ?? merged.endIndex
            merged.insert(thread, at: index)
        }
        return merged
    }

    private static func insertMissingIDs(
        _ candidateIDs: [String],
        into existing: inout [String],
        canonicalIDs: [String]
    ) {
        let rankByID = Dictionary(uniqueKeysWithValues: canonicalIDs.enumerated().map { ($1, $0) })
        var seen = Set(existing)
        for id in candidateIDs where seen.insert(id).inserted {
            let rank = rankByID[id] ?? Int.max
            let index = existing.firstIndex { (rankByID[$0] ?? Int.max) > rank } ?? existing.endIndex
            existing.insert(id, at: index)
        }
    }

    private static func insertMissingThreads(
        _ candidates: [FeedbackThread],
        into groups: inout [PinnedGroup],
        canonicalGroups: [FeedbackAreaGroup]
    ) {
        var seen = Set(groups.flatMap(\.threadIDs))
        let missing = candidates.filter { !seen.contains($0.id) }
        guard !missing.isEmpty else { return }
        let rankByID = Dictionary(
            uniqueKeysWithValues: canonicalGroups.flatMap(\.threads).enumerated().map { ($1.id, $0) }
        )
        for thread in missing where seen.insert(thread.id).inserted {
            let liveArea = Self.area(for: thread)
            let liveID = liveArea?.id ?? FeedbackArea.otherName.lowercased()
            if let groupIndex = groups.firstIndex(where: { $0.id == liveID }) {
                let rank = rankByID[thread.id] ?? Int.max
                let ids = groups[groupIndex].threadIDs
                let insertAt = ids.firstIndex { (rankByID[$0] ?? Int.max) > rank } ?? ids.endIndex
                groups[groupIndex].threadIDs.insert(thread.id, at: insertAt)
            } else {
                let newGroup = PinnedGroup(id: liveID, area: liveArea, threadIDs: [thread.id])
                insertGroup(newGroup, into: &groups)
            }
        }
    }

    private static func insertGroup(_ group: PinnedGroup, into groups: inout [PinnedGroup]) {
        guard let area = group.area else {
            groups.append(group)
            return
        }
        let insertAt = groups.firstIndex { existing in
            guard let existingArea = existing.area else { return true }
            return FeedbackArea.sortsBefore(area, existingArea)
        } ?? groups.endIndex
        groups.insert(group, at: insertAt)
    }
}

/// Motion policy for live "Needs you" promotions, demotions, and 0 <-> 1 section appearance/disappearance.
///
/// Uses a critically-damped snappy spring (no overshoot) over SwiftUI `List`'s native diffable section updates with
/// stable `FeedbackThread.id` identity (`matchedGeometryEffect` is intentionally omitted inside `List` because
/// recycled `UICollectionView`/`NSTableView` cells clip cross-section geometry effects). Respects Reduce Motion with
/// a gentle opacity cross-fade, skips first load and filter switches, coalesces simultaneous row updates into one
/// transaction, and avoids fighting `FeedbackListScrollStabilizer` when scrolled down or covered.
enum FeedbackNeedsYouMotion {
    struct LiveContext: Equatable, Sendable {
        let hadDisplayedRows: Bool
        let applyingOrder: Bool
        let isListScrolledDown: Bool
        let isListScrolling: Bool
        let isConversationPushed: Bool
    }

    /// Critically-damped snappy spring (zero overshoot) for smooth live cross-section moves in `List`.
    static let promoteDemote = Animation.snappy(duration: 0.32, extraBounce: 0)
    /// Gentle opacity cross-fade used when Reduce Motion is enabled.
    static let reduceMotionCrossFade = Animation.easeInOut(duration: 0.16)

    /// Returns the animation for live Needs-you moves, respecting Reduce Motion.
    static func animation(reduceMotion: Bool) -> Animation {
        reduceMotion ? reduceMotionCrossFade : promoteDemote
    }

    /// Returns the transition for 0 <-> 1 Needs-you section appearance/disappearance without spatial motion when
    /// Reduce Motion is enabled.
    static func sectionTransition(reduceMotion: Bool) -> AnyTransition {
        reduceMotion ? .opacity : .opacity.combined(with: .scale(scale: 0.98, anchor: .top))
    }

    /// True only when a live update (not first load, not filter/order reset, not scrolled down or actively scrolling,
    /// and not covered by a pushed chat) actually changed displayed Needs-you section membership.
    static func shouldAnimateLiveMove(
        context: LiveContext,
        beforeNeedsYouIDs: [String],
        afterNeedsYouIDs: [String]
    ) -> Bool {
        guard context.hadDisplayedRows,
              !context.applyingOrder,
              !context.isListScrolledDown,
              !context.isListScrolling,
              !context.isConversationPushed
        else {
            return false
        }
        return beforeNeedsYouIDs != afterNeedsYouIDs
    }
}

/// Prominent warm-amber header for the top "Needs you" section above all remaining status or Feature Area sections.
struct FeedbackNeedsYouSectionHeader: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    let count: Int

    var body: some View {
        HStack(spacing: ChatSpace.sm) {
            #if os(macOS)
            Capsule()
                .fill(theme.toneWaiting)
                .frame(width: FeedbackCardMetrics.accentBarWidth, height: 14)
                .accessibilityHidden(true)
            #endif
            iconBadge
            Text("Needs you")
                .font(titleFont)
                .foregroundStyle(theme.toneWaiting)
                .lineLimit(1)
            Spacer(minLength: ChatSpace.xs)
            FeedbackCountBadge(count: count, tone: .waiting)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("Needs you, \(count)")
        .accessibilityAddTraits(.isHeader)
        .accessibilityIdentifier("feedback-needs-you-section-header")
    }

    private var iconBadge: some View {
        Image(systemName: "exclamationmark.bubble.fill")
            .symbolRenderingMode(.hierarchical)
            .font(theme.font(.caption).weight(.semibold))
            .foregroundStyle(theme.toneWaiting)
            .frame(width: iconSlotSize, height: iconSlotSize)
            .background(
                theme.toneWaiting.opacity(colorScheme == .dark ? 0.22 : 0.14),
                in: .circle
            )
            .accessibilityHidden(true)
    }

    private var iconSlotSize: CGFloat {
        #if os(macOS)
        22
        #else
        26
        #endif
    }

    private var titleFont: Font {
        #if os(macOS)
        theme.font(.subheadline).weight(.semibold)
        #else
        theme.font(.headline)
        #endif
    }
}
