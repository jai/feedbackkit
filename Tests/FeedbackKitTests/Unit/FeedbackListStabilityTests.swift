@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies that background list refreshes never rearrange visible rows, drop filtered rows under the user's finger,
/// or leapfrog Feature Area sections while still updating live statuses, counts, and shipped metadata in place.
@MainActor
struct FeedbackListStabilityTests {
    private let url = URL(string: "https://github.com/acme/notes")!
    private let stamp = "2026-12-05T09:00:00Z"

    private func commit(released: Bool = false) -> FeedbackShipped.Commit {
        .init(
            sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
            title: "fix: stabilize list",
            url: url,
            checks: .success,
            release: released ? .init(tag: "v1.4.0", name: "v1.4.0", url: url) : nil
        )
    }

    private func thread(
        _ id: String,
        title: String? = nil,
        agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil,
        area: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title ?? id,
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: shipped,
            ended: false,
            initialMessage: "Initial message for \(id)",
            isCoordinator: false,
            area: area
        )
    }

    @Test func backgroundStatusChangeUpdatesInPlaceWithoutRearrangingOrPendingPillWhenOrderMatches() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let onMain = FeedbackShipped(commits: [commit()], prs: [])
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])
        let initial = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Sync"),
                thread("fb_2", agent: asking, area: "Alerts"),
                thread("fb_3", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )
        let sameSectionUpdate = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .idle), shipped: onMain, area: "Sync"),
                thread("fb_2", agent: asking, area: "Alerts"),
                thread("fb_3", agent: .init(state: .idle), shipped: released, area: "Settings"),
            ],
            builderOnline: true
        )
        let crossesNeedsYouBoundary = FeedbackList(
            threads: [
                thread("fb_1", agent: asking, shipped: onMain, area: "Sync"),
                thread("fb_2", agent: .init(state: .idle), shipped: onMain, area: "Alerts"),
                thread("fb_3", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = ScriptedListConnection(lists: [initial, sameSectionUpdate, crossesNeedsYouBoundary])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2", "fb_3"])
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(!model.hasPendingListOrderChanges)

        await model.refresh()

        // Same section membership & order: live status badges and shipped chips update in place with no noisy pill.
        let rows = model.displayedFeedbackThreads
        #expect(rows.map(\.id) == ["fb_1", "fb_2", "fb_3"])
        #expect(FeedbackStatus(agent: rows[0].agent, shipped: rows[0].shipped) == .onMain)
        #expect(FeedbackStatus(agent: rows[2].agent, shipped: rows[2].shipped) == .released(commit(released: true).release!))
        #expect(!model.hasPendingListOrderChanges)

        // When fb_2 stops needing the user (Merged), it leaves "Needs you" immediately for its sorted place in the
        // remaining list, and fb_1 becoming "Needs you" promotes immediately into "Needs you" with pill/badge parity.
        await model.refresh()
        #expect(model.showsNeedsYouSection)
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_2", "fb_3"])
        #expect(FeedbackStatus(agent: model.displayedNeedsYouThreads[0].agent, shipped: model.displayedNeedsYouThreads[0].shipped) == .needsYou)
        #expect(FeedbackStatus(agent: model.displayedRemainingFeedbackThreads[0].agent, shipped: model.displayedRemainingFeedbackThreads[0].shipped) == .onMain)
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func backgroundReorderAndNewThreadDeferDisruptiveMovementUntilUserApplies() async {
        let initial = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Testing"), area: "Sync"),
                thread("fb_2", agent: .init(state: .idle), area: "Alerts"),
                thread("fb_3", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )
        // Server promotes fb_3 to top and prepends a newly arrived fb_0 while user is scrolled mid-list.
        let reordered = FeedbackList(
            threads: [
                thread("fb_0", agent: .init(state: .working, activity: "Queued", isQueued: true), area: "Sync"),
                thread("fb_3", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), area: "Settings"),
                thread("fb_1", agent: .init(state: .idle), shipped: .init(commits: [commit()], prs: []), area: "Sync"),
                thread("fb_2", agent: .init(state: .idle), area: "Alerts"),
            ],
            builderOnline: true
        )

        let worker = ScriptedListConnection(lists: [initial, reordered, reordered])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.isListScrolledDown = true

        await model.refresh()

        // Displayed order stays frozen so rows never jump under the user; statuses update live in place.
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2", "fb_3"])
        #expect(FeedbackStatus(agent: model.displayedFeedbackThreads[0].agent, shipped: model.displayedFeedbackThreads[0].shipped) == .onMain)
        #expect(FeedbackStatus(agent: model.displayedFeedbackThreads[2].agent, shipped: model.displayedFeedbackThreads[2].shipped) == .needsYou)
        #expect(model.hasPendingListOrderChanges)
        #expect(model.pendingNewThreadCount == 1)
        #expect(model.pendingListUpdateLabel == "1 new")
        // Live counts reflect canonical truth immediately.
        #expect(model.count(for: .all) == 4)
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.count(for: .shipped) == 1)

        // Tapping the update pill commits the canonical order cleanly.
        model.applyPendingListOrder()
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_0", "fb_3", "fb_1", "fb_2"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func filteredListKeepsRowsInPlaceWhenStatusLeavesActiveFilterUntilUserRefreshes() async {
        let initial = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building")),
                thread("fb_2", agent: .init(state: .working, activity: "Testing")),
                thread("fb_3", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true)),
            ],
            builderOnline: true
        )
        // fb_1 finishes building and moves to Needs you while user is reading the Working filter.
        let updated = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true)),
                thread("fb_2", agent: .init(state: .working, activity: "Testing")),
                thread("fb_3", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true)),
            ],
            builderOnline: true
        )

        let worker = ScriptedListConnection(lists: [initial, updated, updated])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        model.statusFilter = .working
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])

        await model.refresh()

        // fb_1 stays at index 0 showing its live Needs you badge so fb_2 does not jump up under the user's finger.
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(FeedbackStatus(agent: model.displayedFeedbackThreads[0].agent, shipped: nil) == .needsYou)
        #expect(model.count(for: .working) == 1)
        #expect(model.count(for: .needsYou) == 2)
        #expect(model.hasPendingListOrderChanges)
        #expect(model.pendingListUpdateLabel == "List updated")

        // Pull-to-refresh applies the updated filter membership cleanly.
        await model.refresh(applyingOrder: true)
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_2"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func groupedByAreaKeepsAlphabeticalSectionOrderAndAreaChipsStableDuringLiveStatusChanges() async {
        let initial = FeedbackList(
            threads: [
                thread("fb_a", agent: .init(state: .working, activity: "Building"), area: "Sync"),
                thread("fb_b", agent: .init(state: .idle), area: "Alerts"),
                thread("fb_c", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )
        // Stability finishes building while Settings starts building, and a brand-new UI & Design area appears.
        let flipped = FeedbackList(
            threads: [
                thread("fb_a", agent: .init(state: .idle), shipped: .init(commits: [commit()], prs: []), area: "Sync"),
                thread("fb_b", agent: .init(state: .idle), area: "Alerts"),
                thread("fb_c", agent: .init(state: .working, activity: "Building"), area: "Settings"),
                thread("fb_d", agent: .init(state: .working, activity: "Building"), area: "Search"),
            ],
            builderOnline: true
        )

        let worker = ScriptedListConnection(lists: [initial, flipped])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.groupByArea = true

        // Alphabetical order stays consistent regardless of which section is actively building.
        #expect(model.displayedGroupedFeedbackThreads.map(\.title) == ["Alerts", "Settings", "Stability"])
        #expect(model.displayedAvailableAreas.map(\.area.name) == ["Alerts", "Settings", "Stability"])

        // Collapsing a section survives live background refreshes without unpinning pending order changes.
        model.toggleAreaCollapsed("settings")
        #expect(model.isAreaCollapsed("settings"))

        await model.refresh()

        // Canonical groups now include UI & Design, while displayed sections remain pinned until applied.
        #expect(model.groupedFeedbackThreads.map(\.title) == ["Alerts", "Settings", "Stability", "UI & Design"])
        #expect(model.displayedGroupedFeedbackThreads.map(\.title) == ["Alerts", "Settings", "Stability"])
        #expect(model.displayedGroupedFeedbackThreads.map(\.activeCount) == [0, 1, 0])
        #expect(model.isAreaCollapsed("settings"))
        #expect(FeedbackStatus(agent: model.displayedGroupedFeedbackThreads[2].threads[0].agent,
                               shipped: model.displayedGroupedFeedbackThreads[2].threads[0].shipped) == .onMain)
        #expect(FeedbackStatus(agent: model.displayedGroupedFeedbackThreads[1].threads[0].agent,
                               shipped: nil) == .building(activity: "Building"))
        // Existing area filter chips keep their horizontal slots; brand-new area appends at the end.
        #expect(model.displayedAvailableAreas.map(\.area.name) == ["Alerts", "Settings", "Stability", "UI & Design"])
        #expect(model.hasPendingListOrderChanges)

        model.applyPendingListOrder()
        #expect(model.displayedGroupedFeedbackThreads.map(\.title) == ["Alerts", "Settings", "Stability", "UI & Design"])
        #expect(model.isAreaCollapsed("settings"))
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func pushedConversationAndScrolledStatePinEvenBeforeFirstLiveRefreshCompletes() async {
        let cached = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Sync"),
                thread("fb_2", agent: .init(state: .idle), area: "Alerts"),
                thread("fb_3", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )
        let refreshed = FeedbackList(
            threads: [
                thread("fb_2", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), area: "Alerts"),
                thread("fb_3", agent: .init(state: .working, activity: "Testing"), area: "Settings"),
                thread("fb_1", agent: .init(state: .idle), area: "Sync"),
            ],
            builderOnline: true
        )

        let worker = ScriptedListConnection(lists: [refreshed])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        model.list = cached
        model.isConversationPushed = true

        await model.refresh()

        // Returning from the pushed conversation finds remaining rows pinned in their cached order with live badges,
        // while fb_2 promotes immediately into Needs you.
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1", "fb_3"])
        #expect(FeedbackStatus(agent: model.displayedNeedsYouThreads[0].agent, shipped: nil) == .needsYou)
        #expect(model.hasPendingListOrderChanges)
    }

    @Test func answeringQuestionAndArchivingRespectStabilityRules() {
        let first = thread("fb_1", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true))
        let second = thread("fb_2", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true))
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(threads: [first, second], builderOnline: true)
        model.statusFilter = .needsYou

        // Answering fb_1 clears asks so it leaves the Needs you section and Needs you filter immediately.
        model.change("fb_1") { $0.answered() }
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedRemainingFeedbackThreads.isEmpty)
        #expect(model.count(for: .needsYou) == 1)

        // Switching to All shows fb_1 at its sorted place in the remaining list with its Queued badge.
        model.statusFilter = .all
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(FeedbackStatus(agent: model.displayedRemainingFeedbackThreads[0].agent, shipped: nil) == .queued)

        // Explicitly archiving removes that row cleanly; unarchiving restores canonical order.
        model.archive("fb_1")
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_2"])
        model.unarchive("fb_1")
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
    }
}

/// Deterministic mock connection that returns a scripted sequence of `FeedbackList` snapshots.
private actor ScriptedListConnection: FeedbackConnection {
    private var lists: [FeedbackList]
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
