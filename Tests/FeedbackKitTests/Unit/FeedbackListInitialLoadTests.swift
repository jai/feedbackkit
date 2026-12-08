@testable import FeedbackKit
import Foundation
import Testing

/// Verifies cold first-visit population, empty/stale presentation synchronization, coalesced initial refresh
/// cancellation resilience, genuine empty lists, and retry recovery after an initial fetch failure.
@MainActor
struct FeedbackListInitialLoadTests {
    private let stamp = "2026-12-05T09:00:00Z"

    private func thread(
        _ id: String,
        agent: FeedbackThreadAgent? = nil,
        isCoordinator: Bool = false,
        area: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: isCoordinator ? "Coordinator" : id,
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: nil,
            ended: false,
            initialMessage: "Initial message for \(id)",
            isCoordinator: isCoordinator,
            area: area
        )
    }

    @Test func emptyPresentationToFirstLoadedRowsAppliesImmediatelyWithoutPendingPill() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let loaded = FeedbackList(
            threads: [
                thread("fb_1", agent: asking, area: "Alerts"),
                thread("fb_2", agent: .init(state: .working, activity: "Building"), area: "Settings"),
            ],
            builderOnline: true
        )
        let changed = FeedbackList(
            threads: [
                thread("fb_3", agent: .init(state: .working, activity: "Queued", isQueued: true), area: "Threads"),
                thread("fb_2", agent: asking, area: "Settings"),
                thread("fb_1", agent: .init(state: .idle), area: "Alerts"),
            ],
            builderOnline: true
        )

        var emptyPin = FeedbackListPresentation()
        emptyPin.pinIfNeeded(flatThreads: [], groups: [], areas: [], needsYouThreads: [])
        #expect(!emptyPin.isPinned)

        let presentation = FeedbackListPresentation(
            pinnedThreadIDs: [],
            pinnedNeedsYouIDs: [],
            pinnedGroups: [],
            pinnedAreaIDs: []
        )
        let canonical = loaded.threads
        let canonicalNeedsYou = canonical.filter(\.needsAttention)
        #expect(presentation.displayedThreads(canonical: canonical, allAvailable: canonical).map(\.id) == ["fb_1", "fb_2"])
        #expect(presentation.displayedNeedsYou(canonical: canonicalNeedsYou, allAvailable: canonical).map(\.id) == ["fb_1"])

        let worker = SequenceListConnection(lists: [loaded, changed])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        model.listPresentation = presentation
        model.isListScrolledDown = true

        await model.refresh()

        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)

        // Subsequent live refresh pins unrelated new threads behind the pill, while fb_1 (now idle) demotes out of
        // Needs you and fb_2 (now asking) promotes into Needs you immediately.
        await model.refresh()

        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(model.hasPendingListOrderChanges)
        #expect(model.pendingNewThreadCount == 1)
    }

    @Test func stalePinnedPresentationWithUnmatchedIDsSyncsImmediatelyOnRefresh() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let loaded = FeedbackList(
            threads: [
                thread("fb_new_1", agent: asking, area: "Alerts"),
                thread("fb_new_2", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = SequenceListConnection(lists: [loaded])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        model.list = FeedbackList(
            threads: [thread("coord_1", agent: .init(state: .idle), isCoordinator: true)],
            builderOnline: true
        )
        model.hasReadList = true
        model.listPresentation = FeedbackListPresentation(
            pinnedThreadIDs: ["fb_gone"],
            pinnedNeedsYouIDs: [],
            pinnedGroups: nil,
            pinnedAreaIDs: nil
        )

        await model.refresh()

        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_new_1", "fb_new_2"])
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_new_1"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func overlappingInitialLoadCoalescesAndSurvivesOuterContainerCancellation() async {
        let loaded = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), area: "Alerts"),
                thread("fb_2", agent: .init(state: .working, activity: "Building"), area: "Settings"),
            ],
            builderOnline: true
        )
        let connection = ControlledListConnection(results: [.success(loaded)])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: connection), defaults: nil)

        #expect(!model.hasReadList)
        #expect(!model.isLoadingList)

        let outerTask = Task { await model.refresh() }
        await connection.waitForReadStart(count: 1)
        #expect(model.isLoadingList)

        let listViewTask = Task { await model.ensureInitialLoad() }
        await Task.yield()

        outerTask.cancel()
        await outerTask.value

        #expect(await connection.readCount == 1)
        #expect(model.isLoadingList)

        await connection.releaseNext()
        await listViewTask.value

        #expect(!model.isLoadingList)
        #expect(model.hasReadList)
        #expect(model.listError == nil)
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func failedFirstFetchSetsErrorAndRetryPopulatesImmediately() async {
        let loaded = FeedbackList(
            threads: [thread("fb_1", agent: .init(state: .idle), area: "Settings")],
            builderOnline: true
        )
        let connection = ControlledListConnection(results: [
            .failure(URLError(.timedOut)),
            .success(loaded),
        ])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: connection), defaults: nil)

        let first = Task { await model.refresh() }
        await connection.waitForReadStart(count: 1)
        await connection.releaseNext()
        await first.value

        #expect(!model.hasReadList)
        #expect(!model.isLoadingList)
        #expect(model.listError != nil)
        #expect(model.displayedFeedbackThreads.isEmpty)

        // Calling ensureInitialLoad after a failed read must not silently hammer the network; explicit retry does.
        await model.ensureInitialLoad()
        #expect(await connection.readCount == 1)

        let retry = Task { await model.refresh(applyingOrder: true) }
        await connection.waitForReadStart(count: 2)
        #expect(model.isLoadingList)
        await connection.releaseNext()
        await retry.value

        #expect(model.hasReadList)
        #expect(!model.isLoadingList)
        #expect(model.listError == nil)
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func genuineEmptyFirstFetchMarksHasReadListWithoutError() async {
        let worker = SequenceListConnection(lists: [FeedbackList(threads: [], builderOnline: true)])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)

        await model.refresh()

        #expect(model.hasReadList)
        #expect(!model.isLoadingList)
        #expect(model.listError == nil)
        #expect(model.displayedFeedbackThreads.isEmpty)
        #expect(!model.hasPendingListOrderChanges)
    }
}

private actor SequenceListConnection: FeedbackConnection {
    private let lists: [FeedbackList]
    private var cursor = 0

    init(lists: [FeedbackList]) {
        self.lists = lists
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        let index = min(cursor, max(0, lists.count - 1))
        cursor += 1
        guard let answer = lists[index] as? Answer else {
            throw URLError(.cannotDecodeContentData)
        }
        return answer
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        throw URLError(.unsupportedURL)
    }
}

/// Deterministic mock connection that pauses each `/feedback` read until released by the test.
private actor ControlledListConnection: FeedbackConnection {
    private let results: [Result<FeedbackList, any Error>]
    private(set) var readCount = 0
    private var readStartWaiters: [(target: Int, continuation: CheckedContinuation<Void, Never>)] = []
    private var pendingReleases: [CheckedContinuation<Void, Never>] = []
    private var queuedReleases = 0

    init(results: [Result<FeedbackList, any Error>]) {
        self.results = results
    }

    func waitForReadStart(count: Int) async {
        guard readCount < count else { return }
        await withCheckedContinuation { continuation in
            readStartWaiters.append((count, continuation))
        }
    }

    func releaseNext() {
        if !pendingReleases.isEmpty {
            pendingReleases.removeFirst().resume()
        } else {
            queuedReleases += 1
        }
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        let index = min(readCount, max(0, results.count - 1))
        readCount += 1
        let ready = readStartWaiters.filter { $0.target <= readCount }
        readStartWaiters.removeAll { $0.target <= readCount }
        for waiter in ready {
            waiter.continuation.resume()
        }
        if queuedReleases > 0 {
            queuedReleases -= 1
        } else {
            await withCheckedContinuation { continuation in
                pendingReleases.append(continuation)
            }
        }
        try Task.checkCancellation()
        let list = try results[index].get()
        guard let answer = list as? Answer else {
            throw URLError(.cannotDecodeContentData)
        }
        return answer
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        throw URLError(.unsupportedURL)
    }
}
