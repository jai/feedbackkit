@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Deterministic counting tests verifying that active search stays off `@MainActor` during open-thread updates,
/// archive/unarchive mutations, and debounced rapid typing bursts.
@MainActor
struct FeedbackSearchActiveUpdateTests {
    private let stamp = "2026-12-09T09:00:00Z"

    @Test func singleThreadUpdatesWhileSearchActiveAvoidMainActorIndexRebuild() async {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [
                thread("fb_1", title: "Sync badge lag", area: "Sync", needsYou: true),
                thread("fb_2", title: "Sync pull refresh", area: "Sync", needsYou: true),
                thread("fb_3", title: "Unrelated layout note", area: "Settings", needsYou: false),
            ],
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()
        model.scheduleInteractiveSearch("sync")
        await model.waitForActiveSearch()
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])

        model.searchState.diagnostics = FeedbackSearchDiagnostics()

        // 1. Status-only update (user answered a Needs-you thread while search stays active).
        let answeredChanged = model.change("fb_1") { $0.answered() }
        #expect(answeredChanged)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.needsYouFeedbackThreads.map(\.id) == ["fb_2"])
        #expect(model.searchState.diagnostics.syncMainActorIndexBuilds == 0)
        #expect(model.searchState.diagnostics.syncMainActorQueryScans == 0)
        #expect(model.searchState.diagnostics.areaGroupBuilds == 0)

        // 2. Searchable text update removes a non-matching thread and admits a newly matching one in O(1).
        _ = model.change("fb_1") {
            self.reworded($0, title: "Closed layout polish", area: "Settings", initialMessage: "No longer matches")
        }
        _ = model.change("fb_3") {
            self.reworded($0, title: "Sync settings fix", area: $0.area, initialMessage: $0.initialMessage)
        }
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_2", "fb_3"])
        #expect(model.searchState.diagnostics.syncMainActorIndexBuilds == 0)
        #expect(model.searchState.diagnostics.syncMainActorQueryScans == 0)
        #expect(model.searchState.diagnostics.areaGroupBuilds == 0)
    }

    private func reworded(
        _ current: FeedbackThread,
        title: String,
        area: String?,
        initialMessage: String?
    ) -> FeedbackThread {
        FeedbackThread(
            id: current.id,
            title: title,
            createdAt: current.createdAt,
            thread: current.thread,
            agent: current.agent,
            shipped: current.shipped,
            ended: current.ended,
            initialMessage: initialMessage,
            isCoordinator: false,
            area: area
        )
    }

    @Test func archiveAndUnarchiveWhileSearchActiveAvoidMainActorIndexRebuild() async {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [
                thread("fb_1", title: "Sync badge lag", area: "Sync", needsYou: false),
                thread("fb_2", title: "Sync pull refresh", area: "Sync", needsYou: false),
            ],
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()
        model.scheduleInteractiveSearch("sync")
        await model.waitForActiveSearch()
        model.searchState.diagnostics = FeedbackSearchDiagnostics()

        model.archive("fb_1")
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_2"])
        #expect(model.searchState.diagnostics.syncMainActorIndexBuilds == 0)
        #expect(model.searchState.diagnostics.syncMainActorQueryScans == 0)

        model.unarchive("fb_1")
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.searchState.diagnostics.syncMainActorIndexBuilds == 0)
        #expect(model.searchState.diagnostics.syncMainActorQueryScans == 0)
    }

    @Test func incrementalIndexBuildReusesUnchangedEntriesAndReflectsEdits() throws {
        let first = [
            thread("fb_1", title: "Alpha search item", area: "Alerts", needsYou: false),
            thread("fb_2", title: "Beta layout polish", area: "Settings", needsYou: false),
        ]
        let base = try FeedbackSearchIndex.build(from: first, revision: 1, checkCancellation: false)
        let second = [
            first[0],
            thread("fb_2", title: "Gamma sync improvement", area: "Sync", needsYou: false),
            thread("fb_3", title: "Alpha follow-up", area: "Alerts", needsYou: false),
        ]
        let incremental = try FeedbackSearchIndex.build(
            from: second,
            revision: 2,
            reusing: base,
            checkCancellation: false
        )
        #expect(try incremental.matchingIDs(for: "alpha", checkCancellation: false) == Set(["fb_1", "fb_3"]))
        #expect(try incremental.matchingIDs(for: "gamma", checkCancellation: false) == Set(["fb_2"]))
        #expect(try incremental.matchingIDs(for: "beta", checkCancellation: false) == Set())
    }

    @Test func debouncedInteractiveSearchCoalescesRapidKeystrokesAndClearsImmediately() async {
        let debounceGate = DebounceGate()
        let executedQueries = ExecutedQueries()
        let engine = FeedbackSearchEngine { query in
            await executedQueries.record(query)
        }
        let model = FeedbackRequestsModel(
            client: FeedbackHTTP().client,
            defaults: nil,
            searchEngine: engine,
            searchDebounce: .milliseconds(120),
            wait: { _ in try await debounceGate.wait() }
        )
        model.list = FeedbackList(
            threads: [
                thread("fb_1", title: "Feedback search polish", area: "Search", needsYou: false),
                thread("fb_2", title: "Unrelated row", area: "Settings", needsYou: false),
            ],
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()

        let startOrderRev = model.listOrderResetRevision
        for prefix in ["s", "se", "sea", "sear", "searc", "search"] {
            model.scheduleInteractiveSearch(prefix)
            await Task.yield()
        }

        // Before the debounce timer fires, zero searches or list commits have executed.
        #expect(await executedQueries.values.isEmpty)
        #expect(model.searchState.diagnostics.interactiveSearchCommits == 0)

        await debounceGate.releaseAll()
        await model.waitForActiveSearch()

        #expect(await executedQueries.values == ["search"])
        #expect(model.searchQuery == "search")
        #expect(model.searchState.diagnostics.interactiveSearchCommits == 1)
        #expect(model.listOrderResetRevision - startOrderRev == 1)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1"])

        // Clearing search commits immediately without waiting on the debounce gate.
        let clearRevBefore = model.searchClearRevision
        model.clearSearch()
        #expect(!model.hasActiveSearchQuery)
        #expect(model.searchClearRevision == clearRevBefore + 1)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
    }

    private func thread(_ id: String, title: String, area: String?, needsYou: Bool) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: stamp,
            thread: nil,
            agent: FeedbackThreadAgent(
                state: needsYou ? .needsYou : .idle,
                activity: nil,
                isQueued: false,
                asks: needsYou
            ),
            shipped: nil,
            ended: false,
            initialMessage: "Body for \(title)",
            isCoordinator: false,
            area: area
        )
    }
}

private actor ExecutedQueries {
    private(set) var values: [String] = []

    func record(_ query: String) {
        values.append(query)
    }
}

private actor DebounceGate {
    private var waiters: [UUID: CheckedContinuation<Void, Error>] = [:]

    func wait() async throws {
        let id = UUID()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                waiters[id] = continuation
            }
        } onCancel: {
            Task { await self.cancel(id) }
        }
    }

    func releaseAll() {
        let pending = waiters.values
        waiters.removeAll()
        for continuation in pending {
            continuation.resume()
        }
    }

    private func cancel(_ id: UUID) {
        if let continuation = waiters.removeValue(forKey: id) {
            continuation.resume(throwing: CancellationError())
        }
    }
}
