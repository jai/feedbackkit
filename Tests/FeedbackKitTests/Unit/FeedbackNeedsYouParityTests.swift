@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies single-predicate parity and immediate live promotion/demotion between the "Needs you" filter pill,
/// the highlighted top "Needs you" section, and remaining flat or Feature Area sections across status transitions,
/// filters, collapsed areas, pushes, and scoped search.
@MainActor
struct FeedbackNeedsYouParityTests {
    private let url = URL(string: "https://github.com/acme/notes")!
    private let stamp = "2026-12-08T09:00:00Z"

    private func commit(released: Bool = false) -> FeedbackShipped.Commit {
        .init(
            sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
            title: "fix: sample update",
            url: url,
            checks: .success,
            release: released ? .init(tag: "v1.7.0", name: "v1.7.0", url: url) : nil
        )
    }

    private func thread(
        _ id: String,
        title: String? = nil,
        agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil,
        ended: Bool = false,
        coordinator: Bool = false,
        area: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title ?? "Request \(id)",
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: shipped,
            ended: ended,
            initialMessage: "Details for \(id)",
            isCoordinator: coordinator,
            area: area
        )
    }

    @Test func liveWorkingToNeedsYouToWorkingAndDonePromotesAndDemotesWithoutFilterToggle() async {
        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let spokeLast = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: false)
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])

        func snapshot(_ aAgent: FeedbackThreadAgent, _ bAgent: FeedbackThreadAgent, bShipped: FeedbackShipped? = nil) -> FeedbackList {
            FeedbackList(
                threads: [
                    thread("fb_a", title: "Alpha task", agent: aAgent, area: "Alerts"),
                    thread("fb_b", title: "Beta task", agent: bAgent, shipped: bShipped, area: "Settings"),
                    thread("fb_c", title: "Gamma task", agent: .init(state: .idle), area: "Threads"),
                ],
                builderOnline: true
            )
        }

        let worker = ScriptedParityConnection(lists: [
            snapshot(working, working),
            snapshot(asking, working),
            snapshot(asking, spokeLast),
            snapshot(asking, asking),
            snapshot(working, spokeLast, bShipped: released),
        ])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        #expect(!model.showsNeedsYouSection && model.count(for: .needsYou) == 0)
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_a", "fb_b", "fb_c"])

        // Live Working -> Needs you (asks == true): promotes immediately without filter toggle.
        await model.refresh()
        #expect(model.showsNeedsYouSection && model.count(for: .needsYou) == 1)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_a"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_b", "fb_c"])
        #expect(!model.hasPendingListOrderChanges)

        // Live Working -> non-asking reply (asks == false): stays in Feedback (never promotes into Needs you).
        await model.refresh()
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_a"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_b", "fb_c"])
        #expect(!model.hasPendingListOrderChanges)

        // Live non-asking -> explicit question (asks == true): promotes immediately with pill/badge parity.
        await model.refresh()
        #expect(model.count(for: .needsYou) == 2)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_a", "fb_b"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_c"])
        #expect(!model.hasPendingListOrderChanges)

        // Live Needs you -> Working (fb_a) and -> Done/Released (fb_b): both demote immediately.
        await model.refresh()
        #expect(!model.showsNeedsYouSection && model.count(for: .needsYou) == 0)
        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_a", "fb_b", "fb_c"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func pillCountAndSectionBadgeStayInExactParityAcrossAskingAndNonAskingRows() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let spokeLast = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: false)
        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])

        var rows: [FeedbackThread] = [
            thread("fb_coord", title: "Coordinator", agent: asking, coordinator: true),
            thread("fb_ask_1", title: "Clarify layout option", agent: asking, area: "Alerts"),
        ]
        rows += (1...7).map { thread("fb_spoke_\($0)", title: "Follow-up \($0)", agent: spokeLast, area: "Threads") }
        rows += (1...20).map { thread("fb_work_\($0)", title: "Active build \($0)", agent: working, area: "Sync") }
        rows += (1...158).map {
            thread("fb_done_\($0)", title: "Shipped item \($0)", agent: spokeLast, shipped: released, area: "Settings")
        }

        let worker = ScriptedParityConnection(lists: [FeedbackList(threads: rows, builderOnline: true)])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        #expect(model.count(for: .all) == 186)
        #expect(model.count(for: .working) == 20)
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.count == 1)
        #expect(model.displayedRemainingFeedbackThreads.count == 185)
        #expect(model.displayedNeedsYouThreads.count + model.displayedRemainingFeedbackThreads.count == 186)
        // Red app/tab badge counts explicit open questions (including Coordinator).
        #expect(model.needsAttentionCount == 2)
    }

    @Test func parityHoldsAcrossStatusFiltersAreaFiltersCollapsedSectionsAndSearch() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let spokeLast = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: false)
        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])

        func listWith(quietHoursAgent: FeedbackThreadAgent) -> FeedbackList {
            FeedbackList(
                threads: [
                    thread("fb_alert_ask", title: "Digest grouping", agent: asking, area: "Alerts"),
                    thread("fb_alert_work", title: "Digest quiet hours", agent: quietHoursAgent, area: "Alerts"),
                    thread("fb_settings_ask", title: "Theme contrast", agent: asking, area: "Settings"),
                    thread("fb_settings_spoke", title: "Closed theme note", agent: spokeLast, area: "Settings"),
                    thread("fb_settings_ship", title: "Theme export", agent: .init(state: .idle), shipped: released, area: "Settings"),
                ],
                builderOnline: true
            )
        }

        let worker = ScriptedParityConnection(lists: [listWith(quietHoursAgent: working), listWith(quietHoursAgent: asking)])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        model.groupByArea = true
        model.toggleAreaCollapsed("alerts")
        #expect(model.isAreaEffectivelyCollapsed("alerts") && model.count(for: .needsYou) == 2)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_alert_ask", "fb_settings_ask"])
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Alerts", "Settings"])

        // Live promotion out of a collapsed Area section moves the row to Needs you and drops the empty section.
        await model.refresh()
        #expect(model.count(for: .needsYou) == 3 && model.isAreaCollapsed("alerts"))
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_alert_ask", "fb_alert_work", "fb_settings_ask"])
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Settings"])

        // Scoped search, Area filter, Needs you filter, and Shipped filter all keep truthful counts.
        model.searchQuery = "digest"
        #expect(model.count(for: .needsYou) == 2 && model.displayedNeedsYouThreads.map(\.id) == ["fb_alert_ask", "fb_alert_work"])

        model.clearSearch()
        model.areaFilter = "Settings"
        model.statusFilter = .needsYou
        #expect(model.count(for: .needsYou) == 1 && model.displayedNeedsYouThreads.map(\.id) == ["fb_settings_ask"])
        #expect(model.displayedRemainingGroupedFeedbackThreads.isEmpty)

        model.statusFilter = .shipped
        #expect(model.count(for: .needsYou) == 1 && !model.showsNeedsYouSection)
        #expect(model.displayedRemainingGroupedFeedbackThreads.flatMap(\.threads).map(\.id) == ["fb_settings_ship"])
    }

    @Test func singlePredicateAndPartitionCoverEveryStatusCombination() {
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])
        let onMain = FeedbackShipped(commits: [commit(released: false)], prs: [])
        let openPR = FeedbackShipped(
            commits: [],
            prs: [.init(number: 12, title: "Fix", url: url, state: .open, checks: .pending)]
        )
        let all = [
            thread("ask", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true)),
            thread("ask_rel", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), shipped: released),
            thread("spoke", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false)),
            thread("spoke_main", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false), shipped: onMain),
            thread("spoke_pr", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false), shipped: openPR),
            thread("work", agent: .init(state: .working, activity: "Building")),
            thread("work_ask", agent: .init(state: .working, activity: "Building", isQueued: false, asks: true)),
            thread("queued", agent: .init(state: .working, activity: nil, isQueued: true)),
            thread("idle", agent: .init(state: .idle)),
            thread("ended", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), ended: true),
            thread("issue", agent: nil),
        ]

        for item in all {
            #expect(FeedbackListPartition.needsYou(item) == item.isNeedsYou)
            #expect(FeedbackListPartition.needsYou(item) == FeedbackStatusFilter.needsYou.matches(item))
        }

        let split = FeedbackListPartition.partition(all)
        #expect(split.needsYou.map(\.id) == ["ask", "ask_rel"])
        #expect(split.remaining.map(\.id) == ["spoke", "spoke_main", "spoke_pr", "work", "work_ask", "queued", "idle", "ended", "issue"])
        #expect(Set(split.needsYou.map(\.id)).isDisjoint(with: Set(split.remaining.map(\.id))))
        #expect(split.needsYou.count + split.remaining.count == all.count)
    }

    @Test func questionPushPromotesRowIntoNeedsYouImmediatelyAndSectionLayoutKeepsAnchorStable() async {
        let initialJSON = #"{"threads": ["#
            + #"{"id": "fb_work", "title": "Working item", "createdAt": "\#(stamp)", "agent": {"state": "working", "activity": "Building"}, "area": "Alerts"},"#
            + #"{"id": "fb_anchor", "title": "Anchor item", "createdAt": "\#(stamp)", "agent": {"state": "idle"}, "area": "Settings"}"#
            + #"], "builderOnline": true}"#
        let worker = FeedbackHTTP(list: initialJSON)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()

        #expect(!model.showsNeedsYouSection && model.count(for: .needsYou) == 0)

        worker.lists(nil, status: 503)
        await model.received(FeedbackPush(chat: "fb_work", kind: .reply, asks: true))

        #expect(model.showsNeedsYouSection && model.count(for: .needsYou) == 1)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_work"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_anchor"])

        let before = FeedbackListSectionLayout(hasTopHeader: true, sections: [.init(hasHeader: true, threadIDs: ["fb_work", "fb_anchor"])])
        let after = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [.init(hasHeader: true, threadIDs: ["fb_work"]), .init(hasHeader: true, threadIDs: ["fb_anchor"])]
        )
        #expect(before.threadID(atSection: 1, item: 2, sectionItemCounts: [1, 3, 0]) == "fb_anchor")
        let relocated = after.location(forThreadID: "fb_anchor", sectionItemCounts: [1, 2, 2, 0])
        #expect(relocated?.section == 2 && relocated?.item == 1)
    }

    @Test func livePromotionWhileAlreadyOnNeedsYouFilterUpdatesSectionImmediately() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let working = FeedbackThreadAgent(state: .working, activity: "Testing")
        let initial = FeedbackList(
            threads: [thread("fb_1", agent: asking, area: "Alerts"), thread("fb_2", agent: working, area: "Settings")],
            builderOnline: true
        )
        let promoted = FeedbackList(
            threads: [thread("fb_1", agent: asking, area: "Alerts"), thread("fb_2", agent: asking, area: "Settings")],
            builderOnline: true
        )

        let worker = ScriptedParityConnection(lists: [initial, promoted])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.statusFilter = .needsYou
        #expect(model.count(for: .needsYou) == 1 && model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])

        await model.refresh()
        #expect(model.count(for: .needsYou) == 2)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.displayedRemainingFeedbackThreads.isEmpty)
        #expect(!model.hasPendingListOrderChanges)
    }
}

private actor ScriptedParityConnection: FeedbackConnection {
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
