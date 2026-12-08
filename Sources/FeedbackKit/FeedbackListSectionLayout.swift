import CoreGraphics
import Foundation

/// Lightweight map of rendered thread sections so the iOS scroll stabilizer can anchor to a stable stationary row
/// (or section header) across section insertions, removals, promotions, and demotions (for example when rows promote
/// into or demote out of the top "Needs you" section above the viewport in flat or `By area` mode).
struct FeedbackListSectionLayout: Equatable, Sendable {
    struct Section: Equatable, Sendable {
        /// Stable logical section identifier (e.g. `"needs_you"`, `"feedback"`, `"area:alerts"`).
        let id: String
        let hasHeader: Bool
        let threadIDs: [String]

        init(id: String = "", hasHeader: Bool, threadIDs: [String]) {
            self.id = id
            self.hasHeader = hasHeader
            self.threadIDs = threadIDs
        }

        var itemCount: Int {
            (hasHeader ? 1 : 0) + threadIDs.count
        }

        func threadID(atItem item: Int) -> String? {
            let index = item - (hasHeader ? 1 : 0)
            guard index >= 0, index < threadIDs.count else { return nil }
            return threadIDs[index]
        }

        func itemIndex(forThreadID id: String) -> Int? {
            guard let index = threadIDs.firstIndex(of: id) else { return nil }
            return (hasHeader ? 1 : 0) + index
        }
    }

    /// One visible row or section header captured before a live layout mutation.
    struct CapturedItem: Equatable, Sendable {
        let sectionID: String
        let threadID: String?
        let viewportOffsetY: CGFloat
    }

    struct ResolvedAnchor: Equatable, Sendable {
        let section: Int
        let item: Int
        let viewportOffsetY: CGFloat
    }

    let hasTopHeader: Bool
    let sections: [Section]

    /// Finds the first `UICollectionView` section index matching `sections`, verifying that live section item counts
    /// match this layout snapshot before trusting section/item index translations.
    func firstSectionIndex(in sectionItemCounts: [Int]) -> Int? {
        guard !sections.isEmpty else { return nil }
        let expected = sections.map(\.itemCount)
        let candidates: [Int] = hasTopHeader ? [1] : [0, 1]
        for start in candidates {
            let end = start + expected.count
            guard end <= sectionItemCounts.count else { continue }
            if Array(sectionItemCounts[start..<end]) == expected {
                return start
            }
        }
        return nil
    }

    func threadID(atSection section: Int, item: Int, sectionItemCounts: [Int]) -> String? {
        itemInfo(atSection: section, item: item, sectionItemCounts: sectionItemCounts)?.threadID
    }

    func itemInfo(atSection section: Int, item: Int, sectionItemCounts: [Int]) -> (sectionID: String, threadID: String?)? {
        guard let start = firstSectionIndex(in: sectionItemCounts) else { return nil }
        let localSection = section - start
        guard localSection >= 0, localSection < sections.count else { return nil }
        let target = sections[localSection]
        guard item >= 0, item < target.itemCount else { return nil }
        return (target.id, target.threadID(atItem: item))
    }

    func location(forThreadID id: String, sectionItemCounts: [Int]) -> (section: Int, item: Int)? {
        guard let start = firstSectionIndex(in: sectionItemCounts) else { return nil }
        guard let found = locationWithSection(forThreadID: id, start: start) else { return nil }
        return (found.section, found.item)
    }

    /// Resolves the best stationary anchor from `captured` (ordered top-to-bottom across the viewport):
    /// 1. First fully visible thread row (`viewportOffsetY >= 0`) that stayed in the same logical section and whose
    ///    section's thread membership did not change (immune to rows promoting/demoting in neighboring sections).
    /// 2. First fully visible thread row that stayed in the same logical section (flat mode or mutated section).
    /// 3. First partially visible thread row (`viewportOffsetY < 0`) that stayed in the same logical section.
    /// 4. First visible section header whose logical section survived (e.g. collapsed Area sections).
    /// 5. Fallback to the first captured thread row still present anywhere in the layout.
    func resolveStationaryAnchor(
        from captured: [CapturedItem],
        previousLayout: FeedbackListSectionLayout,
        sectionItemCounts: [Int]
    ) -> ResolvedAnchor? {
        guard let start = firstSectionIndex(in: sectionItemCounts) else { return nil }
        let previousThreadsBySection = Dictionary(
            uniqueKeysWithValues: previousLayout.sections.filter { !$0.id.isEmpty }.map { ($0.id, $0.threadIDs) }
        )
        let currentThreadsBySection = Dictionary(
            uniqueKeysWithValues: sections.filter { !$0.id.isEmpty }.map { ($0.id, $0.threadIDs) }
        )

        if let match = firstMatchingRow(
            in: captured,
            start: start,
            fullyVisibleOnly: true,
            requireSameSection: true,
            requireUnchangedSection: { sectionID in
                guard let before = previousThreadsBySection[sectionID],
                      let after = currentThreadsBySection[sectionID]
                else {
                    return false
                }
                return before == after
            }
        ) {
            return match
        }
        if let match = firstMatchingRow(in: captured, start: start, fullyVisibleOnly: true, requireSameSection: true) {
            return match
        }
        if let match = firstMatchingRow(in: captured, start: start, fullyVisibleOnly: false, requireSameSection: true) {
            return match
        }
        for entry in captured where entry.threadID == nil && !entry.sectionID.isEmpty {
            if let offset = sections.firstIndex(where: { $0.id == entry.sectionID && $0.hasHeader }) {
                return ResolvedAnchor(section: start + offset, item: 0, viewportOffsetY: entry.viewportOffsetY)
            }
        }
        return firstMatchingRow(in: captured, start: start, fullyVisibleOnly: false, requireSameSection: false)
    }

    private func firstMatchingRow(
        in captured: [CapturedItem],
        start: Int,
        fullyVisibleOnly: Bool,
        requireSameSection: Bool,
        requireUnchangedSection: ((String) -> Bool)? = nil
    ) -> ResolvedAnchor? {
        for entry in captured {
            if fullyVisibleOnly, entry.viewportOffsetY < 0 { continue }
            guard let threadID = entry.threadID,
                  let found = locationWithSection(forThreadID: threadID, start: start)
            else {
                continue
            }
            if requireSameSection, found.sectionID != entry.sectionID { continue }
            if let requireUnchangedSection, !requireUnchangedSection(entry.sectionID) { continue }
            return ResolvedAnchor(section: found.section, item: found.item, viewportOffsetY: entry.viewportOffsetY)
        }
        return nil
    }

    private func locationWithSection(
        forThreadID id: String,
        start: Int
    ) -> (section: Int, item: Int, sectionID: String)? {
        for (offset, section) in sections.enumerated() {
            if let item = section.itemIndex(forThreadID: id) {
                return (start + offset, item, section.id)
            }
        }
        return nil
    }
}

extension FeedbackListView {
    var listSectionLayout: FeedbackListSectionLayout {
        let isEmpty = model.groupByArea
            ? (model.displayedNeedsYouThreads.isEmpty && model.displayedRemainingGroupedFeedbackThreads.isEmpty)
            : model.displayedFeedbackThreads.isEmpty
        let hasTopHeader = (model.hasReadList && !model.list.builderOnline)
            || (!model.isIssueMode && !model.hasActiveSearchQuery)
            || unsent != nil
            || isEmpty
        var sections: [FeedbackListSectionLayout.Section] = []
        if model.showsNeedsYouSection {
            sections.append(.init(id: "needs_you", hasHeader: true, threadIDs: model.displayedNeedsYouThreads.map(\.id)))
        }
        if model.groupByArea {
            for group in model.displayedRemainingGroupedFeedbackThreads {
                let ids = model.isAreaEffectivelyCollapsed(group.id) ? [] : group.threads.map(\.id)
                sections.append(.init(id: "area:\(group.id)", hasHeader: true, threadIDs: ids))
            }
        } else if !model.displayedRemainingFeedbackThreads.isEmpty {
            sections.append(.init(id: "feedback", hasHeader: !model.isIssueMode, threadIDs: model.displayedRemainingFeedbackThreads.map(\.id)))
        }
        return FeedbackListSectionLayout(hasTopHeader: hasTopHeader, sections: sections)
    }
}
