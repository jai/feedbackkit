import AgentChatKit
import SwiftUI

/// Pure, non-duplicating projection separating items that actively need a user reply (`needsAttention`, i.e.
/// `asks == true` while non-ended and waiting) into a top "Needs you" bucket above the remaining flat or area-grouped
/// sections.
extension FeedbackRequestsModel {
    /// Filtered feedback threads that currently ask the user a question (`needsAttention == true`), preserving their
    /// canonical newest-first relative order.
    public var needsYouFeedbackThreads: [FeedbackThread] {
        filteredFeedbackThreads.filter(\.needsAttention)
    }

    /// Filtered feedback threads excluding items already surfaced in `needsYouFeedbackThreads`, so rows never duplicate
    /// between the top "Needs you" section and the lower list.
    public var remainingFeedbackThreads: [FeedbackThread] {
        filteredFeedbackThreads.filter { !$0.needsAttention }
    }

    /// Area-grouped feedback sections excluding items already surfaced in `needsYouFeedbackThreads`, recomputing active
    /// counts and omitting any area section that becomes empty.
    public var remainingGroupedFeedbackThreads: [FeedbackAreaGroup] {
        Self.groupsExcluding(Set(needsYouFeedbackThreads.map(\.id)), from: groupedFeedbackThreads)
    }

    /// Displayed threads inside the highlighted "Needs you" top section: pinned steady while still needing the user,
    /// and removed immediately as soon as a row stops needing the user or leaves active filters/search.
    var displayedNeedsYouThreads: [FeedbackThread] {
        listPresentation.displayedNeedsYou(
            canonical: needsYouFeedbackThreads,
            allAvailable: feedbackThreads,
            isEligible: pinnedThreadSurvivesInList
        )
    }

    /// Displayed flat feedback threads below the "Needs you" top section, guaranteed disjoint from
    /// `displayedNeedsYouThreads`.
    var displayedRemainingFeedbackThreads: [FeedbackThread] {
        let highlighted = Set(displayedNeedsYouThreads.map(\.id))
        return displayedFeedbackThreads.filter { !highlighted.contains($0.id) }
    }

    /// Displayed Feature Area sections below the "Needs you" top section, guaranteed disjoint from
    /// `displayedNeedsYouThreads`.
    var displayedRemainingGroupedFeedbackThreads: [FeedbackAreaGroup] {
        let highlighted = Set(displayedNeedsYouThreads.map(\.id))
        return Self.groupsExcluding(highlighted, from: displayedGroupedFeedbackThreads)
    }

    /// True when the prominent highlighted "Needs you" top section should appear above remaining list sections.
    var showsNeedsYouSection: Bool {
        !isIssueMode && !displayedNeedsYouThreads.isEmpty
    }

    static func groupsExcluding(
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
