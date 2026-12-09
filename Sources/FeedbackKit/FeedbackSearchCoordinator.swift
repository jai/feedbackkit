import Foundation

/// Mutable `@MainActor` search scheduling and cache storage owned by `FeedbackRequestsModel`.
@MainActor
struct FeedbackSearchState {
    var corpusRevision: UInt64 = 1
    let engine: FeedbackSearchEngine
    var generation: UInt64 = 0
    var activeTask: Task<Void, Never>?
    var indexWarmTask: Task<Void, Never>?
    var pendingInteractiveQuery: String?
    var isCommittingResult = false
    var committedResult: FeedbackSearchResult?
    var prewarmedCorpusRevision: UInt64?
    var fallbackSyncIndex: FeedbackSearchIndex?
    var corpusCache: FeedbackListCorpusCache?
    var queryCache: FeedbackListQueryCache?

    init(engine: FeedbackSearchEngine = FeedbackSearchEngine()) {
        self.engine = engine
    }
}

/// Prepared off-main search index / query result built during `executeListRefresh` ahead of mutating `list`.
struct FeedbackPreparedRefreshSearch {
    let expectedRevision: UInt64
    let archived: Set<String>
    let startedCoordinatorID: String?
    let activeQuery: String
    let result: FeedbackSearchResult?
}

extension FeedbackRequestsModel {
    /// Schedules client-side search off `@MainActor` for interactive typing so keystrokes never block the main thread.
    /// Cancels any older in-flight search task and applies results back on `@MainActor` only if this query's generation
    /// and thread corpus revision are still current.
    func scheduleInteractiveSearch(_ rawQuery: String) {
        let normalized = FeedbackSearch.normalizedQuery(rawQuery)
        if normalized.isEmpty {
            clearInteractiveSearch(rawQuery: rawQuery)
            return
        }
        guard !isRedundantInteractiveSearch(rawQuery: rawQuery, normalized: normalized) else {
            return
        }

        searchState.activeTask?.cancel()
        searchState.generation &+= 1
        let generation = searchState.generation
        searchState.pendingInteractiveQuery = rawQuery

        let corpus = derivedCorpusSnapshot()
        let threads = corpus.feedbackThreads
        let revision = corpus.revision
        let engine = searchState.engine

        searchState.activeTask = Task { @MainActor [weak self] in
            await self?.runInteractiveSearch(
                rawQuery: rawQuery,
                generation: generation,
                threads: threads,
                revision: revision,
                engine: engine
            )
        }
    }

    /// Awaits any in-flight interactive search task (used by deterministic unit and performance tests).
    func waitForActiveSearch() async {
        while let task = searchState.activeTask {
            await task.value
        }
    }

    /// Awaits any in-flight background search index warm task (used by tests verifying pre-warmed search latency).
    func waitForSearchIndexWarm() async {
        if let task = searchState.indexWarmTask {
            await task.value
        }
    }

    private func clearInteractiveSearch(rawQuery: String) {
        let wasActive = FeedbackSearch.isActive(searchQuery) || searchState.pendingInteractiveQuery != nil
        searchState.activeTask?.cancel()
        searchState.activeTask = nil
        searchState.generation &+= 1
        searchState.pendingInteractiveQuery = nil
        searchState.committedResult = nil
        invalidateQueryCache()
        if searchQuery != rawQuery {
            searchState.isCommittingResult = true
            searchQuery = rawQuery
            searchState.isCommittingResult = false
        }
        committedSearchRevision &+= 1
        if wasActive {
            applyPendingListOrder()
        }
    }

    private func isRedundantInteractiveSearch(rawQuery: String, normalized: String) -> Bool {
        if searchState.pendingInteractiveQuery == rawQuery, searchState.activeTask != nil {
            return true
        }
        return searchState.pendingInteractiveQuery == nil
            && searchQuery == rawQuery
            && searchState.committedResult?.revision == searchState.corpusRevision
            && searchState.committedResult?.normalizedQuery == normalized
    }

    private func runInteractiveSearch(
        rawQuery: String,
        generation: UInt64,
        threads: [FeedbackThread],
        revision: UInt64,
        engine: FeedbackSearchEngine
    ) async {
        do {
            let result = try await engine.search(query: rawQuery, threads: threads, revision: revision)
            guard !Task.isCancelled, searchState.generation == generation else {
                return
            }
            if result.revision != searchState.corpusRevision {
                searchState.activeTask = nil
                scheduleInteractiveSearch(rawQuery)
                return
            }
            searchState.activeTask = nil
            commitInteractiveSearchResult(rawQuery: rawQuery, result: result)
        } catch is CancellationError {
            // Superseded by a newer keystroke or clear action.
        } catch {
            // `FeedbackSearchEngine.search` only throws `CancellationError`.
        }
    }

    private func commitInteractiveSearchResult(rawQuery: String, result: FeedbackSearchResult) {
        let previousNormalized = FeedbackSearch.normalizedQuery(searchQuery)
        searchState.committedResult = result
        searchState.pendingInteractiveQuery = nil
        invalidateQueryCache()
        searchState.isCommittingResult = true
        searchQuery = rawQuery
        searchState.isCommittingResult = false
        committedSearchRevision &+= 1
        if result.normalizedQuery != previousNormalized || listPresentation.isPinned {
            applyPendingListOrder()
        }
    }

    func handleThreadsCorpusChanged() {
        searchState.corpusRevision &+= 1
        searchState.corpusCache = nil
        searchState.queryCache = nil
        searchState.fallbackSyncIndex = nil
        if searchState.committedResult?.revision != searchState.corpusRevision {
            searchState.committedResult = nil
        }
        if searchState.prewarmedCorpusRevision == searchState.corpusRevision {
            searchState.prewarmedCorpusRevision = nil
        } else {
            scheduleSearchIndexWarm()
        }
        if let pending = searchState.pendingInteractiveQuery {
            scheduleInteractiveSearch(pending)
        }
    }

    func prepareSearchForRefresh(_ read: FeedbackList) async -> FeedbackPreparedRefreshSearch {
        let expectedRevision = read == list ? searchState.corpusRevision : (searchState.corpusRevision &+ 1)
        let snapshotArchived = archived
        let snapshotCoordinatorID = startedCoordinatorID
        let activeQuery = searchState.pendingInteractiveQuery ?? searchQuery
        let nextFeedback = FeedbackListCorpusCache.extractFeedbackThreads(
            from: read.threads,
            archived: snapshotArchived,
            startedCoordinatorID: snapshotCoordinatorID
        )
        let result: FeedbackSearchResult?
        if FeedbackSearch.isActive(activeQuery) {
            result = try? await searchState.engine.search(
                query: activeQuery,
                threads: nextFeedback,
                revision: expectedRevision
            )
        } else {
            _ = try? await searchState.engine.warmIndex(threads: nextFeedback, revision: expectedRevision)
            result = nil
        }
        return FeedbackPreparedRefreshSearch(
            expectedRevision: expectedRevision,
            archived: snapshotArchived,
            startedCoordinatorID: snapshotCoordinatorID,
            activeQuery: activeQuery,
            result: result
        )
    }

    func applyPreparedList(_ read: FeedbackList, prepared: FeedbackPreparedRefreshSearch) {
        let stillMatches = archived == prepared.archived
            && startedCoordinatorID == prepared.startedCoordinatorID
            && (searchState.pendingInteractiveQuery ?? searchQuery) == prepared.activeQuery
        guard stillMatches else {
            list = read
            return
        }
        let adoptsNextRevision = read != list && (searchState.corpusRevision &+ 1 == prepared.expectedRevision)
        if adoptsNextRevision {
            searchState.prewarmedCorpusRevision = prepared.expectedRevision
            if let result = prepared.result, result.revision == prepared.expectedRevision {
                searchState.committedResult = result
            }
        }
        list = read
        if !adoptsNextRevision, let result = prepared.result, result.revision == searchState.corpusRevision {
            searchState.committedResult = result
            invalidateQueryCache()
        }
    }

    func invalidateQueryCache() {
        searchState.queryCache = nil
    }

    func scheduleSearchIndexWarm() {
        searchState.indexWarmTask?.cancel()
        let corpus = derivedCorpusSnapshot()
        guard !corpus.feedbackThreads.isEmpty else {
            searchState.indexWarmTask = nil
            return
        }
        let threads = corpus.feedbackThreads
        let revision = corpus.revision
        let engine = searchState.engine
        searchState.indexWarmTask = Task {
            _ = try? await engine.warmIndex(threads: threads, revision: revision)
        }
    }

    func derivedCorpusSnapshot() -> FeedbackListCorpusCache {
        let currentList = list
        let currentArchived = archived
        let currentStartedCoordinatorID = startedCoordinatorID
        if let existing = searchState.corpusCache, existing.revision == searchState.corpusRevision {
            return existing
        }
        let built = FeedbackListCorpusCache.build(
            revision: searchState.corpusRevision,
            threads: currentList.threads,
            archived: currentArchived,
            startedCoordinatorID: currentStartedCoordinatorID
        )
        searchState.corpusCache = built
        return built
    }

    func derivedQuerySnapshot() -> FeedbackListQueryCache {
        let corpus = derivedCorpusSnapshot()
        let key = FeedbackListQueryCache.Key(
            corpusRevision: corpus.revision,
            statusFilter: statusFilter,
            normalizedAreaFilterKey: FeedbackArea.normalized(areaFilter)?.lowercased(),
            normalizedSearchQuery: FeedbackSearch.normalizedQuery(searchQuery),
            isIssueMode: list.notice != nil
        )
        _ = committedSearchRevision
        if let existing = searchState.queryCache, existing.key == key {
            return existing
        }
        let matchingIDs = resolveMatchingSearchIDs(for: key.normalizedSearchQuery, corpus: corpus)
        let built = FeedbackListQueryCache.build(key: key, corpus: corpus, matchingSearchIDs: matchingIDs)
        searchState.queryCache = built
        return built
    }

    private func resolveMatchingSearchIDs(
        for normalizedQuery: String,
        corpus: FeedbackListCorpusCache
    ) -> Set<String>? {
        guard !normalizedQuery.isEmpty else {
            return nil
        }
        if let committed = searchState.committedResult,
           committed.revision == corpus.revision,
           committed.normalizedQuery == normalizedQuery {
            return committed.matchingIDs
        }
        let index = syncSearchIndex(for: corpus)
        let ids = (try? index.matchingIDs(for: normalizedQuery, checkCancellation: false)) ?? nil
        searchState.committedResult = FeedbackSearchResult(
            revision: corpus.revision,
            normalizedQuery: normalizedQuery,
            matchingIDs: ids
        )
        return ids
    }

    private func syncSearchIndex(for corpus: FeedbackListCorpusCache) -> FeedbackSearchIndex {
        if let existing = searchState.fallbackSyncIndex, existing.revision == corpus.revision {
            return existing
        }
        let built = (try? FeedbackSearchIndex.build(
            from: corpus.feedbackThreads,
            revision: corpus.revision,
            checkCancellation: false
        )) ?? FeedbackSearchIndex(revision: corpus.revision, entries: [])
        searchState.fallbackSyncIndex = built
        return built
    }

    /// O(1) active-search membership test against the memoized query snapshot.
    func matchesActiveSearch(_ thread: FeedbackThread) -> Bool {
        guard hasActiveSearchQuery, let matchingIDs = derivedQuerySnapshot().matchingSearchIDs else {
            return true
        }
        return matchingIDs.contains(thread.id)
    }

    /// O(1) normalized Feature Area key lookup from the memoized corpus snapshot.
    func normalizedAreaKey(for thread: FeedbackThread) -> String {
        derivedCorpusSnapshot().areaKeyByThreadID[thread.id]
            ?? (FeedbackArea.normalized(thread.area) ?? FeedbackArea.otherName).lowercased()
    }
}
