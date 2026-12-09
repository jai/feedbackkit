@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies the prominent "Needs you" top section projection across flat/status and Feature Area grouping modes,
/// proving single-predicate `FeedbackListPartition.needsYou(_:)` membership, zero duplication, stable relative
/// ordering, and immediate live promotion/demotion on background refreshes.
@MainActor
struct FeedbackNeedsYouSectionTests {
    private let url = URL(string: "https://github.com/acme/notes")!
    private let stamp = "2026-12-06T00:00:00Z"

    private func commit(released: Bool = false) -> FeedbackShipped.Commit {
        .init(
            sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
            title: "fix: sample change",
            url: url,
            checks: .success,
            release: released ? .init(tag: "v1.5.0", name: "v1.5.0", url: url) : nil
        )
    }

    private func thread(
        _ id: String,
        agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil,
        ended: Bool = false,
        coordinator: Bool = false,
        area: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: "Thread \(id)",
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: shipped,
            ended: ended,
            initialMessage: "Request \(id)",
            isCoordinator: coordinator,
            area: area
        )
    }

    @Test func onlyActiveNeedsYouNonCoordinatorThreadsBubbleToTopWithoutDuplicationInFlatMode() {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let spokeLast = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: false)
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [
                thread("fb_coord", agent: asking, coordinator: true, area: "Alerts"),
                thread("fb_work", agent: .init(state: .working, activity: "Building"), area: "Sync"),
                thread("fb_ask_1", agent: asking, area: "Alerts"),
                thread("fb_work_asks", agent: .init(state: .working, activity: "Testing", isQueued: false, asks: true), area: "Sync"),
                thread("fb_spoke", agent: spokeLast, area: "Threads"),
                thread("fb_spoke_shipped", agent: spokeLast, shipped: released, area: "Settings"),
                thread("fb_ended", agent: asking, ended: true, area: "Settings"),
                thread("fb_ask_2", agent: asking, shipped: released, area: "Settings"),
                thread("fb_ship", agent: .init(state: .idle), shipped: released, area: "Settings"),
            ],
            builderOnline: true
        )

        #expect(model.showsNeedsYouSection)
        #expect(model.count(for: .needsYou) == 2)
        #expect(model.needsYouFeedbackThreads.map(\.id) == ["fb_ask_1", "fb_ask_2"])
        #expect(model.remainingFeedbackThreads.map(\.id) == [
            "fb_work", "fb_work_asks", "fb_spoke", "fb_spoke_shipped", "fb_ended", "fb_ship",
        ])

        let topIDs = Set(model.needsYouFeedbackThreads.map(\.id))
        let lowerIDs = Set(model.remainingFeedbackThreads.map(\.id))
        #expect(topIDs.isDisjoint(with: lowerIDs))
        #expect(topIDs.union(lowerIDs) == Set(model.filteredFeedbackThreads.map(\.id)))
    }

    @Test func groupedByAreaRemovesAskingItemsFromLowerAreaSectionsAndDropsEmptyAreas() {
        let alertsOnlyAsking = thread(
            "fb_alert_ask",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            area: "Alerts"
        )
        let syncWorking = thread(
            "fb_sync_work",
            agent: .init(state: .working, activity: "Building"),
            area: "Sync"
        )
        let syncAsking = thread(
            "fb_sync_ask",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            area: "Sync"
        )
        let untaggedAsking = thread(
            "fb_general_ask",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            area: nil
        )
        let settingsIdle = thread(
            "fb_settings_idle",
            agent: .init(state: .idle),
            area: "Settings"
        )

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [alertsOnlyAsking, syncWorking, syncAsking, untaggedAsking, settingsIdle],
            builderOnline: true
        )
        model.groupByArea = true

        #expect(model.needsYouFeedbackThreads.map(\.id) == ["fb_alert_ask", "fb_sync_ask", "fb_general_ask"])

        let remainingGroups = model.remainingGroupedFeedbackThreads
        // Alerts and Other held only asking items so they do not render empty lower sections; remaining areas sort alphabetically.
        #expect(remainingGroups.map(\.title) == ["Settings", "Stability"])
        #expect(remainingGroups[0].threads.map(\.id) == ["fb_settings_idle"])
        #expect(remainingGroups[0].activeCount == 0)
        #expect(remainingGroups[1].threads.map(\.id) == ["fb_sync_work"])
        #expect(remainingGroups[1].activeCount == 1)

        let topIDs = Set(model.needsYouFeedbackThreads.map(\.id))
        let lowerIDs = Set(remainingGroups.flatMap { $0.threads.map(\.id) })
        #expect(topIDs.isDisjoint(with: lowerIDs))
        #expect(topIDs.union(lowerIDs) == Set(model.filteredFeedbackThreads.map(\.id)))
    }

    @Test func statusAndAreaFiltersComposeCleanlyWithNeedsYouTopSection() {
        let syncAsking = thread(
            "fb_sync_ask",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            area: "Sync"
        )
        let alertsAsking = thread(
            "fb_alert_ask",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            area: "Alerts"
        )
        let syncSpoke = thread(
            "fb_sync_spoke",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false),
            area: "Sync"
        )
        let syncWorking = thread(
            "fb_sync_work",
            agent: .init(state: .working, activity: "Testing"),
            area: "Sync"
        )

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [syncAsking, alertsAsking, syncSpoke, syncWorking],
            builderOnline: true
        )

        // Filtering to Needs you keeps every thread matching FeedbackListPartition.needsYou in the top card with no
        // stranded Needs-you rows in the lower section, matching the Needs you pill count exactly. Non-asking replies
        // (fb_sync_spoke) never enter Needs you.
        model.statusFilter = .needsYou
        #expect(model.count(for: .needsYou) == 2)
        #expect(model.needsYouFeedbackThreads.map(\.id) == ["fb_sync_ask", "fb_alert_ask"])
        #expect(model.remainingFeedbackThreads.isEmpty)

        // Adding an area filter scopes both pill count and Needs you section identically.
        model.areaFilter = "Sync"
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.needsYouFeedbackThreads.map(\.id) == ["fb_sync_ask"])
        #expect(model.remainingFeedbackThreads.isEmpty)

        // Switching to Working hides the Needs you section completely while the pill keeps the live area count.
        model.statusFilter = .working
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.needsYouFeedbackThreads.isEmpty)
        #expect(!model.showsNeedsYouSection)
        #expect(model.remainingFeedbackThreads.map(\.id) == ["fb_sync_work"])
    }

    @Test func backgroundRefreshPromotesNewlyNeedsYouRowImmediatelyWithoutFilterToggle() async {
        let initial = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Sync"),
                thread("fb_2", agent: .init(state: .idle), area: "Alerts"),
            ],
            builderOnline: true
        )
        let afterQuestion = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Sync"),
                thread(
                    "fb_2",
                    agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
                    area: "Alerts"
                ),
            ],
            builderOnline: true
        )

        let worker = ScriptedProjectionConnection(lists: [initial, afterQuestion])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])

        model.isListScrolledDown = true
        await model.refresh()

        // Background refresh immediately promotes fb_2 into Needs you with zero duplication and pill/badge parity.
        #expect(model.showsNeedsYouSection)
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedNeedsYouThreads[0].needsAttention)
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func cardPositionEdgesMatchContinuousContainerRules() {
        #expect(FeedbackCardPosition.only.roundsTop)
        #expect(FeedbackCardPosition.only.roundsBottom)
        #expect(!FeedbackCardPosition.only.showsBottomDivider)

        #expect(FeedbackCardPosition.top.roundsTop)
        #expect(!FeedbackCardPosition.top.roundsBottom)
        #expect(FeedbackCardPosition.top.showsBottomDivider)

        #expect(!FeedbackCardPosition.middle.roundsTop)
        #expect(!FeedbackCardPosition.middle.roundsBottom)
        #expect(FeedbackCardPosition.middle.showsBottomDivider)

        #expect(!FeedbackCardPosition.bottom.roundsTop)
        #expect(FeedbackCardPosition.bottom.roundsBottom)
        #expect(!FeedbackCardPosition.bottom.showsBottomDivider)
    }
}

private actor ScriptedProjectionConnection: FeedbackConnection {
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
