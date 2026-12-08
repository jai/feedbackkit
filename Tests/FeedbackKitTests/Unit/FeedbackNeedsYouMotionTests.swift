@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies smooth live transition gating, Reduce Motion policy, coalesced batch moves, scroll-safe gating, and
/// stable row identity across "Needs you" promotions, demotions, and 0 <-> 1 section appearances/disappearances.
@MainActor
struct FeedbackNeedsYouMotionTests {
    private let stamp = "2026-12-08T09:00:00Z"

    private func thread(
        _ id: String,
        title: String? = nil,
        agent: FeedbackThreadAgent,
        area: String? = "Alerts"
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title ?? "Item \(id)",
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: nil,
            ended: false,
            initialMessage: "Details for \(id)",
            isCoordinator: false,
            area: area
        )
    }

    @Test func firstLoadAndFilterSwitchesNeverTriggerLiveMoveAnimation() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let initial = FeedbackList(
            threads: [
                thread("fb_ask", agent: asking, area: "Alerts"),
                thread("fb_work", agent: working, area: "Settings"),
            ],
            builderOnline: true
        )
        let unrelatedUpdate = FeedbackList(
            threads: [
                thread("fb_ask", agent: asking, area: "Alerts"),
                thread("fb_work", agent: .init(state: .working, activity: "Testing"), area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = ScriptedMotionConnection(lists: [initial, unrelatedUpdate])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)

        // First load populates Needs you without triggering a live move animation.
        await model.refresh()
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_ask"])
        #expect(model.needsYouLiveTransitionRevision == 0)

        // Filter switches, area filter changes, grouping toggles, and search never animate live moves.
        model.statusFilter = .working
        model.statusFilter = .needsYou
        model.statusFilter = .all
        model.areaFilter = "Settings"
        model.areaFilter = nil
        model.groupByArea = true
        model.groupByArea = false
        model.searchQuery = "Item"
        model.clearSearch()
        #expect(model.needsYouLiveTransitionRevision == 0)

        // Background refresh that does not cross the Needs you boundary stays un-animated.
        await model.refresh()
        #expect(model.needsYouLiveTransitionRevision == 0)
    }

    @Test func livePromoteDemoteAndMultiRowBatchesCoalesceWithoutThrashing() async {
        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let idle = FeedbackThreadAgent(state: .idle)

        func snapshot(_ agents: [FeedbackThreadAgent]) -> FeedbackList {
            FeedbackList(
                threads: agents.enumerated().map { idx, agent in thread("fb_\(idx + 1)", agent: agent) },
                builderOnline: true
            )
        }

        let worker = ScriptedMotionConnection(lists: [
            snapshot([working, working, idle, idle]),
            snapshot([asking, working, idle, idle]),
            snapshot([working, asking, asking, asking]),
            snapshot([working, idle, idle, idle]),
        ])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        #expect(model.needsYouLiveTransitionRevision == 0)

        // 0 -> 1 section appearance.
        await model.refresh()
        #expect(model.showsNeedsYouSection && model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])
        #expect(model.needsYouLiveTransitionRevision == 1)

        // Four simultaneous row changes coalesce into a single revision bump (zero thrash).
        await model.refresh()
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2", "fb_3", "fb_4"])
        #expect(model.needsYouLiveTransitionRevision == 2)

        // 3 -> 0 section disappearance.
        await model.refresh()
        #expect(!model.showsNeedsYouSection && model.displayedNeedsYouThreads.isEmpty)
        #expect(model.needsYouLiveTransitionRevision == 3)
    }

    @Test func replyDemotesOnceWithoutDoubleAnimatingOnFollowUpRefresh() async {
        let asking = #"{"state": "needs_you", "activity": null, "asks": true}"#
        let working = #"{"state": "working", "activity": "Applying"}"#
        let rowAsk = #"{"id": "fb_1", "title": "Clarify export", "createdAt": "\#(stamp)", "agent": \#(asking), "area": "Alerts"}"#
        let rowWork = #"{"id": "fb_1", "title": "Clarify export", "createdAt": "\#(stamp)", "agent": \#(working), "area": "Alerts"}"#
        let chatJSON = #"{"id": "fb_1", "isWorking": true, "builderOnline": true, "#
            + #""messages": [{"id": "m1", "role": "you", "text": "ISO dates", "anchor": null}]}"#

        let worker = FeedbackHTTP(list: #"{"threads": [\#(rowAsk)], "builderOnline": true}"#, chats: [chatJSON])
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        #expect(model.needsYouLiveTransitionRevision == 0)

        worker.lists(#"{"threads": [\#(rowWork)], "builderOnline": true}"#)
        model.drafts["fb_1"] = "ISO dates"
        await model.send(.thread("fb_1"))
        #expect(!model.showsNeedsYouSection)
        #expect(model.needsYouLiveTransitionRevision == 1)

        // Follow-up list refresh confirms the same empty Needs you set and does not re-animate.
        await model.listReads.task?.value
        #expect(model.needsYouLiveTransitionRevision == 1)
    }

    @Test func scrolledDownScrollingCoveredAndReduceMotionRespectSafetyPolicy() async {
        #expect(FeedbackNeedsYouMotion.animation(reduceMotion: false) == FeedbackNeedsYouMotion.promoteDemote)
        #expect(FeedbackNeedsYouMotion.animation(reduceMotion: true) == FeedbackNeedsYouMotion.reduceMotionCrossFade)
        #expect(FeedbackNeedsYouMotion.promoteDemote != FeedbackNeedsYouMotion.reduceMotionCrossFade)

        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let lists = [
            FeedbackList(threads: [thread("fb_1", agent: working)], builderOnline: true),
            FeedbackList(threads: [thread("fb_1", agent: asking)], builderOnline: true),
            FeedbackList(threads: [thread("fb_1", agent: working)], builderOnline: true),
            FeedbackList(threads: [thread("fb_1", agent: asking)], builderOnline: true),
        ]
        let worker = ScriptedMotionConnection(lists: lists)
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        // Scrolled down: promotes immediately without fighting FeedbackListScrollStabilizer.
        model.isListScrolledDown = true
        await model.refresh()
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])
        #expect(model.needsYouLiveTransitionRevision == 0)

        // Actively scrolling: demotes immediately without mid-drag animation stutter.
        model.isListScrolledDown = false
        model.isListScrolling = true
        await model.refresh()
        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.needsYouLiveTransitionRevision == 0)

        // Covered by pushed conversation: promotes immediately without off-screen animation.
        model.isListScrolling = false
        model.isConversationPushed = true
        await model.refresh()
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])
        #expect(model.needsYouLiveTransitionRevision == 0)
    }

    @Test func rowIdentitySelectionDraftAndExpandedStateStayStableAcrossSectionMoves() async throws {
        let working = FeedbackThreadAgent(state: .working, activity: "Building")
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let idle = FeedbackThreadAgent(state: .idle)

        func pair(_ moveAgent: FeedbackThreadAgent) -> FeedbackList {
            FeedbackList(
                threads: [thread("fb_move", agent: moveAgent, area: "Alerts"), thread("fb_anchor", agent: idle, area: "Settings")],
                builderOnline: true
            )
        }

        let worker = ScriptedMotionConnection(lists: [pair(working), pair(asking), pair(working)])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        let initialRoute = FeedbackRoute.thread("fb_move")
        let initialID = model.displayedRemainingFeedbackThreads[0].id
        model.toggleExpanded(initialID)
        model.drafts[initialRoute.box] = "Unsent draft"

        // Promote into Needs you (0 -> 1 section appearance).
        await model.refresh()
        let promoted = try #require(model.displayedNeedsYouThreads.first)
        #expect(promoted.id == initialID && model.displayedFeedbackThreads.contains(where: { $0.id == initialID }))
        #expect(model.route(for: initialID, keeping: initialRoute) == initialRoute && model.isExpanded(initialID))
        #expect(model.drafts[initialRoute.box] == "Unsent draft")

        let withSection = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [.init(hasHeader: true, threadIDs: [initialID]), .init(hasHeader: true, threadIDs: ["fb_anchor"])]
        )
        #expect(withSection.location(forThreadID: initialID, sectionItemCounts: [1, 2, 2, 0])?.section == 1)
        #expect(withSection.location(forThreadID: "fb_anchor", sectionItemCounts: [1, 2, 2, 0])?.section == 2)

        // Demote back to Feedback (1 -> 0 section disappearance).
        await model.refresh()
        let demoted = try #require(model.displayedRemainingFeedbackThreads.first)
        #expect(demoted.id == initialID && model.displayedNeedsYouThreads.isEmpty)
        #expect(model.route(for: initialID, keeping: initialRoute) == initialRoute && model.isExpanded(initialID))
        #expect(model.drafts[initialRoute.box] == "Unsent draft")

        let withoutSection = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [.init(hasHeader: true, threadIDs: [initialID, "fb_anchor"])]
        )
        let movedBack = withoutSection.location(forThreadID: initialID, sectionItemCounts: [1, 3, 0])
        let anchorAfter = withoutSection.location(forThreadID: "fb_anchor", sectionItemCounts: [1, 3, 0])
        #expect(movedBack?.section == 1 && movedBack?.item == 1)
        #expect(anchorAfter?.section == 1 && anchorAfter?.item == 2)
    }
}

private actor ScriptedMotionConnection: FeedbackConnection {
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
