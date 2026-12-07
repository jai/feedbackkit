import Foundation

/// Lightweight map of rendered thread sections so the iOS scroll stabilizer can anchor to a stable thread ID
/// across section insertions or removals (for example when the top "Needs you" section disappears above the viewport).
struct FeedbackListSectionLayout: Equatable, Sendable {
    struct Section: Equatable, Sendable {
        let hasHeader: Bool
        let threadIDs: [String]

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
        guard let start = firstSectionIndex(in: sectionItemCounts) else { return nil }
        let localSection = section - start
        guard localSection >= 0, localSection < sections.count else { return nil }
        return sections[localSection].threadID(atItem: item)
    }

    func location(forThreadID id: String, sectionItemCounts: [Int]) -> (section: Int, item: Int)? {
        guard let start = firstSectionIndex(in: sectionItemCounts) else { return nil }
        for (offset, section) in sections.enumerated() {
            if let item = section.itemIndex(forThreadID: id) {
                return (start + offset, item)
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
            sections.append(.init(hasHeader: true, threadIDs: model.displayedNeedsYouThreads.map(\.id)))
        }
        if model.groupByArea {
            for group in model.displayedRemainingGroupedFeedbackThreads {
                let ids = model.isAreaEffectivelyCollapsed(group.id) ? [] : group.threads.map(\.id)
                sections.append(.init(hasHeader: true, threadIDs: ids))
            }
        } else if !model.displayedRemainingFeedbackThreads.isEmpty {
            sections.append(.init(hasHeader: !model.isIssueMode, threadIDs: model.displayedRemainingFeedbackThreads.map(\.id)))
        }
        return FeedbackListSectionLayout(hasTopHeader: hasTopHeader, sections: sections)
    }
}
