import Foundation

/// Cached per-corpus projections of `FeedbackRequestsModel.list`, `archived`, and `startedCoordinatorID`, computed once
/// per corpus revision so SwiftUI body passes never re-normalize Feature Areas or re-scan threads repeatedly.
struct FeedbackListCorpusCache {
    let revision: UInt64
    let coordinatorThread: FeedbackThread?
    let visibleThreads: [FeedbackThread]
    let feedbackThreads: [FeedbackThread]
    let archivedThreads: [FeedbackThread]
    let availableAreas: [FeedbackAreaSummary]
    let threadByID: [String: FeedbackThread]
    let areaByThreadID: [String: FeedbackArea?]
    let areaKeyByThreadID: [String: String]
    let statusByThreadID: [String: FeedbackStatus?]

    static func build(
        revision: UInt64,
        threads: [FeedbackThread],
        archived: Set<String>,
        startedCoordinatorID: String?
    ) -> Self {
        let coordinator = resolveCoordinator(in: threads, startedCoordinatorID: startedCoordinatorID)
        let coordinatorID = coordinator?.id
        var builder = CorpusBuilder(capacity: threads.count)
        for thread in threads {
            builder.append(thread, archived: archived, coordinatorID: coordinatorID)
        }
        return builder.finish(revision: revision, coordinator: coordinator)
    }

    static func extractFeedbackThreads(
        from threads: [FeedbackThread],
        archived: Set<String>,
        startedCoordinatorID: String?
    ) -> [FeedbackThread] {
        let coordinatorID = resolveCoordinator(in: threads, startedCoordinatorID: startedCoordinatorID)?.id
        return threads.filter { thread in
            !archived.contains(thread.id) && !thread.isCoordinator && thread.id != coordinatorID
        }
    }

    private static func resolveCoordinator(
        in threads: [FeedbackThread],
        startedCoordinatorID: String?
    ) -> FeedbackThread? {
        if let active = threads.first(where: { $0.isCoordinator && !$0.ended }) {
            return active
        }
        if let id = startedCoordinatorID, let match = threads.first(where: { $0.id == id && !$0.ended }) {
            return match
        }
        return nil
    }
}

private struct CorpusBuilder {
    private var visible: [FeedbackThread] = []
    private var feedback: [FeedbackThread] = []
    private var archivedList: [FeedbackThread] = []
    private var threadByID: [String: FeedbackThread] = [:]
    private var areaByID: [String: FeedbackArea?] = [:]
    private var areaKeyByID: [String: String] = [:]
    private var statusByID: [String: FeedbackStatus?] = [:]
    private var hasAnyArea = false
    private var areaCounts: [String: (area: FeedbackArea, total: Int, active: Int)] = [:]

    init(capacity: Int) {
        visible.reserveCapacity(capacity)
        feedback.reserveCapacity(capacity)
        threadByID.reserveCapacity(capacity)
        areaByID.reserveCapacity(capacity)
        areaKeyByID.reserveCapacity(capacity)
        statusByID.reserveCapacity(capacity)
    }

    mutating func append(_ thread: FeedbackThread, archived: Set<String>, coordinatorID: String?) {
        if threadByID[thread.id] == nil {
            threadByID[thread.id] = thread
        }
        if archived.contains(thread.id) {
            archivedList.append(thread)
            return
        }
        visible.append(thread)
        guard !thread.isCoordinator, thread.id != coordinatorID else {
            return
        }
        feedback.append(thread)

        let normalizedArea = FeedbackArea.normalized(thread.area)
        if normalizedArea != nil {
            hasAnyArea = true
        }
        let area = FeedbackArea(name: normalizedArea ?? FeedbackArea.otherName)
        areaByID[thread.id] = area.isOther ? nil : area
        areaKeyByID[thread.id] = area.id

        let status = FeedbackStatus(agent: thread.ended ? nil : thread.agent, shipped: thread.shipped)
        statusByID[thread.id] = status
        recordAreaCount(area: area, isActive: status?.isActiveWork == true)
    }

    private mutating func recordAreaCount(area: FeedbackArea, isActive: Bool) {
        if var entry = areaCounts[area.id] {
            entry.total += 1
            if isActive { entry.active += 1 }
            areaCounts[area.id] = entry
        } else {
            areaCounts[area.id] = (area: area, total: 1, active: isActive ? 1 : 0)
        }
    }

    func finish(revision: UInt64, coordinator: FeedbackThread?) -> FeedbackListCorpusCache {
        let areas: [FeedbackAreaSummary] = if hasAnyArea {
            areaCounts.values
                .sorted { FeedbackArea.sortsBefore($0.area, $1.area) }
                .map { FeedbackAreaSummary(area: $0.area, totalCount: $0.total, activeCount: $0.active) }
        } else {
            []
        }
        return FeedbackListCorpusCache(
            revision: revision,
            coordinatorThread: coordinator,
            visibleThreads: visible,
            feedbackThreads: feedback,
            archivedThreads: archivedList,
            availableAreas: areas,
            threadByID: threadByID,
            areaByThreadID: areaByID,
            areaKeyByThreadID: areaKeyByID,
            statusByThreadID: statusByID
        )
    }
}

/// Cached filter, status-count, partition, and lazy area-grouping output for one `(corpusRevision, filter, search)` key.
@MainActor
final class FeedbackListQueryCache {
    struct Key: Equatable {
        let corpusRevision: UInt64
        let statusFilter: FeedbackStatusFilter
        let normalizedAreaFilterKey: String?
        let normalizedSearchQuery: String
        let isIssueMode: Bool
    }

    let key: Key
    let matchingSearchIDs: Set<String>?
    let countsByStatus: [FeedbackStatusFilter: Int]
    let filteredFeedbackThreads: [FeedbackThread]
    let partition: FeedbackListPartition
    private let areaByThreadID: [String: FeedbackArea?]
    private let statusByThreadID: [String: FeedbackStatus?]
    private let onAreaGroupsBuilt: (() -> Void)?
    private var cachedGrouped: [FeedbackAreaGroup]?
    private var cachedRemainingGrouped: [FeedbackAreaGroup]?

    init(
        key: Key,
        matchingSearchIDs: Set<String>?,
        countsByStatus: [FeedbackStatusFilter: Int],
        filteredFeedbackThreads: [FeedbackThread],
        partition: FeedbackListPartition,
        areaByThreadID: [String: FeedbackArea?],
        statusByThreadID: [String: FeedbackStatus?],
        onAreaGroupsBuilt: (() -> Void)? = nil
    ) {
        self.key = key
        self.matchingSearchIDs = matchingSearchIDs
        self.countsByStatus = countsByStatus
        self.filteredFeedbackThreads = filteredFeedbackThreads
        self.partition = partition
        self.areaByThreadID = areaByThreadID
        self.statusByThreadID = statusByThreadID
        self.onAreaGroupsBuilt = onAreaGroupsBuilt
    }

    var groupedFeedbackThreads: [FeedbackAreaGroup] {
        if let cachedGrouped {
            return cachedGrouped
        }
        onAreaGroupsBuilt?()
        let built = Self.buildGroups(
            from: filteredFeedbackThreads,
            areaByID: areaByThreadID,
            statusByID: statusByThreadID
        )
        cachedGrouped = built
        return built
    }

    var remainingGroupedFeedbackThreads: [FeedbackAreaGroup] {
        if let cachedRemainingGrouped {
            return cachedRemainingGrouped
        }
        let built: [FeedbackAreaGroup] = if partition.needsYou.isEmpty {
            groupedFeedbackThreads
        } else {
            FeedbackRequestsModel.groupsExcluding(
                Set(partition.needsYou.map(\.id)),
                from: groupedFeedbackThreads
            )
        }
        cachedRemainingGrouped = built
        return built
    }

    static func build(
        key: Key,
        corpus: FeedbackListCorpusCache,
        matchingSearchIDs: Set<String>?,
        onAreaGroupsBuilt: (() -> Void)? = nil
    ) -> FeedbackListQueryCache {
        var accumulator = QueryAccumulator(
            key: key,
            capacity: matchingSearchIDs?.count ?? corpus.feedbackThreads.count
        )
        for thread in corpus.feedbackThreads {
            guard matchesScope(thread, key: key, corpus: corpus, matchingSearchIDs: matchingSearchIDs) else {
                continue
            }
            let status = corpus.statusByThreadID[thread.id] ?? FeedbackStatus(
                agent: thread.ended ? nil : thread.agent,
                shipped: thread.shipped
            )
            accumulator.append(thread, status: status)
        }
        return accumulator.finish(
            corpus: corpus,
            matchingSearchIDs: matchingSearchIDs,
            onAreaGroupsBuilt: onAreaGroupsBuilt
        )
    }

    private static func matchesScope(
        _ thread: FeedbackThread,
        key: Key,
        corpus: FeedbackListCorpusCache,
        matchingSearchIDs: Set<String>?
    ) -> Bool {
        if let matchingSearchIDs, !matchingSearchIDs.contains(thread.id) {
            return false
        }
        if let selectedAreaKey = key.normalizedAreaFilterKey {
            let liveKey = corpus.areaKeyByThreadID[thread.id]
                ?? (FeedbackArea.normalized(thread.area) ?? FeedbackArea.otherName).lowercased()
            if liveKey != selectedAreaKey {
                return false
            }
        }
        return true
    }

    private static func buildGroups(
        from threads: [FeedbackThread],
        areaByID: [String: FeedbackArea?],
        statusByID: [String: FeedbackStatus?]
    ) -> [FeedbackAreaGroup] {
        var buckets: [String: (area: FeedbackArea, threads: [FeedbackThread], active: Int)] = [:]
        var otherThreads: [FeedbackThread] = []
        var otherActive = 0

        for thread in threads {
            let isActive = resolvedStatus(for: thread, statusByID: statusByID)?.isActiveWork == true
            if let area = resolvedArea(for: thread, areaByID: areaByID) {
                if var bucket = buckets[area.id] {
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

    private static func resolvedStatus(
        for thread: FeedbackThread,
        statusByID: [String: FeedbackStatus?]
    ) -> FeedbackStatus? {
        statusByID[thread.id] ?? FeedbackStatus(
            agent: thread.ended ? nil : thread.agent,
            shipped: thread.shipped
        )
    }

    private static func resolvedArea(
        for thread: FeedbackThread,
        areaByID: [String: FeedbackArea?]
    ) -> FeedbackArea? {
        if let cached = areaByID[thread.id] {
            return cached
        }
        guard let normalized = FeedbackArea.normalized(thread.area) else {
            return nil
        }
        let area = FeedbackArea(name: normalized)
        return area.isOther ? nil : area
    }
}

private struct QueryAccumulator {
    let key: FeedbackListQueryCache.Key
    private var allCount = 0
    private var needsYouCount = 0
    private var workingCount = 0
    private var shippedCount = 0
    private var filtered: [FeedbackThread] = []
    private var needsYou: [FeedbackThread] = []
    private var remaining: [FeedbackThread] = []

    init(key: FeedbackListQueryCache.Key, capacity: Int) {
        self.key = key
        filtered.reserveCapacity(capacity)
        remaining.reserveCapacity(capacity)
    }

    mutating func append(_ thread: FeedbackThread, status: FeedbackStatus?) {
        allCount += 1
        let isNeedsYou = status == .needsYou
        let isWorking = status?.isActiveWork == true
        let isShipped = Self.isShippedStatus(status)
        if isNeedsYou { needsYouCount += 1 }
        if isWorking { workingCount += 1 }
        if isShipped { shippedCount += 1 }

        guard matchesStatus(isNeedsYou: isNeedsYou, isWorking: isWorking, isShipped: isShipped) else {
            return
        }
        filtered.append(thread)
        if !key.isIssueMode, isNeedsYou {
            needsYou.append(thread)
        } else {
            remaining.append(thread)
        }
    }

    @MainActor
    func finish(
        corpus: FeedbackListCorpusCache,
        matchingSearchIDs: Set<String>?,
        onAreaGroupsBuilt: (() -> Void)? = nil
    ) -> FeedbackListQueryCache {
        FeedbackListQueryCache(
            key: key,
            matchingSearchIDs: matchingSearchIDs,
            countsByStatus: [
                .all: allCount,
                .needsYou: needsYouCount,
                .working: workingCount,
                .shipped: shippedCount,
            ],
            filteredFeedbackThreads: filtered,
            partition: FeedbackListPartition(needsYou: needsYou, remaining: remaining),
            areaByThreadID: corpus.areaByThreadID,
            statusByThreadID: corpus.statusByThreadID,
            onAreaGroupsBuilt: onAreaGroupsBuilt
        )
    }

    private func matchesStatus(isNeedsYou: Bool, isWorking: Bool, isShipped: Bool) -> Bool {
        switch key.statusFilter {
        case .all: true
        case .needsYou: isNeedsYou
        case .working: isWorking
        case .shipped: isShipped
        }
    }

    private static func isShippedStatus(_ status: FeedbackStatus?) -> Bool {
        switch status {
        case .onMain, .released, .pullRequestOpen, .checksFailed: true
        default: false
        }
    }
}
