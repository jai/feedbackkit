@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies that pinned rows immediately leave "Needs you" (and any contradicted Area/filter/search section) when their
/// live state stops matching, without duplicating or losing rows, while preserving scroll-pinned stability for unrelated
/// background churn and the floating "N new" apply pill.
@MainActor
struct FeedbackNeedsYouTransitionTests {
    private let url = URL(string: "https://github.com/acme/notes")!
    private let stamp = "2026-12-07T09:00:00Z"

    private func commit(released: Bool = false) -> FeedbackShipped.Commit {
        .init(
            sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", title: "fix: sample change", url: url, checks: .success,
            release: released ? .init(tag: "v1.6.0", name: "v1.6.0", url: url) : nil
        )
    }

    private func thread(
        _ id: String, title: String? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil, ended: Bool = false, area: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id, title: title ?? "Thread \(id)", createdAt: stamp, thread: nil, agent: agent, shipped: shipped,
            ended: ended, initialMessage: "Request for \(id)", isCoordinator: false, area: area
        )
    }

    private func jsonRow(_ id: String, title: String, agent: String, area: String) -> String {
        #"{"id": "\#(id)", "title": "\#(title)", "createdAt": "\#(stamp)", "agent": \#(agent), "area": "\#(area)"}"#
    }

    @Test func userReplyClearsAsksAndMovesRowOutOfNeedsYouIntoSortedPlaceImmediately() async {
        let working = #"{"state": "working", "activity": "Building"}"#
        let asking = #"{"state": "needs_you", "activity": null, "asks": true}"#
        let idle = #"{"state": "idle"}"#
        let applying = #"{"state": "working", "activity": "Applying fix"}"#
        let listJSON = #"{"threads": ["#
            + [
                jsonRow("fb_1", title: "First working", agent: working, area: "Settings"),
                jsonRow("fb_ask", title: "Clarify digest order", agent: asking, area: "Alerts"),
                jsonRow("fb_3", title: "Third idle", agent: idle, area: "Threads"),
            ].joined(separator: ",")
            + #"], "builderOnline": true}"#
        let afterReplyListJSON = #"{"threads": ["#
            + [
                jsonRow("fb_1", title: "First working", agent: working, area: "Settings"),
                jsonRow("fb_ask", title: "Clarify digest order", agent: applying, area: "Alerts"),
                jsonRow("fb_3", title: "Third idle", agent: idle, area: "Threads"),
            ].joined(separator: ",")
            + #"], "builderOnline": true}"#
        let chatJSON = #"{"id": "fb_ask", "isWorking": true, "builderOnline": true, "#
            + #""messages": [{"id": "m1", "role": "you", "text": "Group by folder", "anchor": null}]}"#

        let worker = FeedbackHTTP(list: listJSON, chats: [chatJSON])
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()

        #expect(model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_ask"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1", "fb_3"])

        // User opens the Needs-you chat and sends a reply.
        model.isConversationPushed = true
        worker.lists(afterReplyListJSON)
        model.drafts["fb_ask"] = "Group by folder"
        await model.send(.thread("fb_ask"))

        // Immediately after send (even before the background refresh returns): fb_ask leaves Needs you and appears at
        // its sorted place between fb_1 and fb_3 with zero duplication and no Needs you header.
        #expect(!model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1", "fb_ask", "fb_3"])
        #expect(FeedbackStatus(agent: model.displayedRemainingFeedbackThreads[1].agent, shipped: nil) == .queued)
        #expect(!model.hasPendingListOrderChanges)

        // Background list refresh lands with Building status: fb_ask stays out of Needs you with Building badge.
        await model.listReads.task?.value
        model.isConversationPushed = false
        #expect(!model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_1", "fb_ask", "fb_3"])
        #expect(FeedbackStatus(agent: model.displayedRemainingFeedbackThreads[1].agent, shipped: nil) == .building(activity: "Applying fix"))
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func nonReplyTransitionsRemovePinnedRowsFromNeedsYouWhileKeepingUnrelatedChurnPinned() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])
        let initial = FeedbackList(
            threads: [
                thread("fb_keep_ask", agent: asking, area: "Alerts"),
                thread("fb_ship", agent: asking, area: "Settings"),
                thread("fb_end", agent: asking, area: "Sync"),
                thread("fb_spoke", agent: asking, area: "Threads"),
                thread("fb_other", agent: .init(state: .working, activity: "Testing"), area: "Settings"),
            ],
            builderOnline: true
        )
        let updated = FeedbackList(
            threads: [
                thread("fb_new", agent: .init(state: .working, activity: nil, isQueued: true), area: "Alerts"),
                thread("fb_other", agent: asking, area: "Settings"),
                thread("fb_keep_ask", agent: asking, area: "Alerts"),
                thread("fb_ship", agent: .init(state: .idle), shipped: released, area: "Settings"),
                thread("fb_end", agent: asking, ended: true, area: "Sync"),
                thread("fb_spoke", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false), area: "Threads"),
            ],
            builderOnline: true
        )

        let worker = ScriptedTransitionConnection(lists: [initial, updated])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_keep_ask", "fb_ship", "fb_end", "fb_spoke"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_other"])

        model.isListScrolledDown = true
        await model.refresh()

        // Only fb_keep_ask still needs the user; shipped, ended, and asks==false rows leave Needs you immediately and
        // appear at their sorted places in remaining rows with zero duplication or loss.
        #expect(model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_keep_ask"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_ship", "fb_end", "fb_spoke", "fb_other"])

        // Unrelated background churn stays pinned: fb_other (newly asking) stays at the end until applied, and fb_new
        // waits behind the floating "1 new" pill.
        #expect(model.hasPendingListOrderChanges)
        #expect(model.pendingNewThreadCount == 1)
        #expect(model.pendingListUpdateLabel == "1 new")

        let topIDs = Set(model.displayedNeedsYouThreads.map(\.id))
        let lowerIDs = Set(model.displayedRemainingFeedbackThreads.map(\.id))
        #expect(topIDs.isDisjoint(with: lowerIDs))

        model.applyPendingListOrder()
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_other", "fb_keep_ask"])
        #expect(model.displayedRemainingFeedbackThreads.map(\.id) == ["fb_new", "fb_ship", "fb_end", "fb_spoke"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func areaGroupChangesRelocatePinnedRowsAndRespectCollapsedSectionsAndAreaFilter() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let initial = FeedbackList(
            threads: [
                thread("fb_alert_ask", agent: asking, area: "Alerts"),
                thread("fb_retag", agent: .init(state: .working, activity: "Building"), area: nil),
                thread("fb_set", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )
        // fb_alert_ask stops needing user (Building); fb_retag gets classified from Other -> Settings; fb_new arrives.
        let updated = FeedbackList(
            threads: [
                thread("fb_new", agent: .init(state: .idle), area: "Threads"),
                thread("fb_alert_ask", agent: .init(state: .working, activity: "Applying"), area: "Alerts"),
                thread("fb_retag", agent: .init(state: .working, activity: "Building"), area: "Settings"),
                thread("fb_set", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = ScriptedTransitionConnection(lists: [initial, updated])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.groupByArea = true
        model.toggleAreaCollapsed("alerts")
        model.toggleAreaCollapsed("settings")

        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_alert_ask"])
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Settings", "Other"])
        #expect(model.isAreaEffectivelyCollapsed("alerts"))
        #expect(model.isAreaEffectivelyCollapsed("settings"))

        await model.refresh()

        // fb_alert_ask leaves Needs you and surfaces its Alerts section (preserving collapsed state & live activeCount);
        // fb_retag leaves Other (now empty, dropped) and moves into Settings without duplicating or losing any row;
        // fb_new stays behind the "1 new" pill.
        #expect(!model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.isEmpty)
        let groups = model.displayedRemainingGroupedFeedbackThreads
        #expect(groups.map(\.title) == ["Alerts", "Settings"])
        #expect(groups[0].threads.map(\.id) == ["fb_alert_ask"])
        #expect(groups[0].activeCount == 1)
        #expect(groups[1].threads.map(\.id) == ["fb_retag", "fb_set"])
        #expect(groups[1].activeCount == 1)
        #expect(model.isAreaEffectivelyCollapsed("alerts"))
        #expect(model.isAreaEffectivelyCollapsed("settings"))
        #expect(model.pendingNewThreadCount == 1)
        #expect(model.pendingListUpdateLabel == "1 new")
    }

    @Test func areaFilterDropsPinnedRowWhenItsLiveAreaMovesElsewhere() async {
        let initial = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Alerts"),
                thread("fb_2", agent: .init(state: .idle), area: "Alerts"),
            ],
            builderOnline: true
        )
        let moved = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Settings"),
                thread("fb_2", agent: .init(state: .idle), area: "Alerts"),
            ],
            builderOnline: true
        )

        let worker = ScriptedTransitionConnection(lists: [initial, moved])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.areaFilter = "Alerts"
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])

        await model.refresh()
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_2"])
        #expect(!model.hasPendingListOrderChanges)
    }
}

extension FeedbackNeedsYouTransitionTests {
    @Test func searchActiveStateLeavesNeedsYouRevealsCollapsedAreaAndRestoresCollapseOnClear() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let initial = FeedbackList(
            threads: [
                thread("fb_digest", title: "Digest summary cadence", agent: asking, area: "Alerts"),
                thread("fb_other", title: "Settings dark mode", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )
        let building = FeedbackList(
            threads: [
                thread("fb_digest", title: "Digest summary cadence", agent: .init(state: .working, activity: "Building"), area: "Alerts"),
                thread("fb_other", title: "Settings dark mode", agent: .init(state: .idle), area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = ScriptedTransitionConnection(lists: [initial, building])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.groupByArea = true
        model.toggleAreaCollapsed("alerts")
        model.searchQuery = "digest"

        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_digest"])
        #expect(model.displayedRemainingGroupedFeedbackThreads.isEmpty)
        #expect(!model.isAreaEffectivelyCollapsed("alerts"), "active search expands collapsed area sections")

        await model.refresh()

        // fb_digest leaves Needs you and appears immediately in Alerts (effectively expanded while search is active).
        #expect(!model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Alerts"])
        #expect(model.displayedRemainingGroupedFeedbackThreads[0].threads.map(\.id) == ["fb_digest"])
        #expect(!model.isAreaEffectivelyCollapsed("alerts"))

        // Clearing search restores the user's collapsed preference while keeping fb_digest out of Needs you.
        model.clearSearch()
        #expect(!model.showsNeedsYouSection)
        #expect(model.isAreaCollapsed("alerts"))
        #expect(model.isAreaEffectivelyCollapsed("alerts"))
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Alerts", "Settings"])
    }

    @Test func needsYouFilterAndSearchRemoveAnsweredRowWithoutLeakingIntoLowerSection() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let initial = FeedbackList(
            threads: [
                thread("fb_digest", title: "Digest summary cadence", agent: asking, area: "Alerts"),
                thread("fb_other_ask", title: "Shortcut hints", agent: asking, area: "Settings"),
            ],
            builderOnline: true
        )
        let updated = FeedbackList(
            threads: [
                thread("fb_digest", title: "Digest summary cadence", agent: .init(state: .working, activity: "Building"), area: "Alerts"),
                thread("fb_other_ask", title: "Shortcut hints", agent: asking, area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = ScriptedTransitionConnection(lists: [initial, updated])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.statusFilter = .needsYou
        model.searchQuery = "digest"

        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_digest"])
        #expect(model.displayedRemainingFeedbackThreads.isEmpty)

        await model.refresh()

        // Neither Needs you nor remaining rows show the Building thread under the Needs you filter + search.
        #expect(!model.showsNeedsYouSection)
        #expect(model.displayedNeedsYouThreads.isEmpty)
        #expect(model.displayedFeedbackThreads.isEmpty)
        #expect(model.displayedRemainingFeedbackThreads.isEmpty)
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func allPinnedNeedsYouRowsLeavingRevealsNewlyAskingRowUnderNeedsYouFilter() async {
        let asking = FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        let initial = FeedbackList(
            threads: [
                thread("fb_1", agent: asking, area: "Alerts"),
                thread("fb_2", agent: .init(state: .working, activity: "Building"), area: "Settings"),
            ],
            builderOnline: true
        )
        let swapped = FeedbackList(
            threads: [
                thread("fb_1", agent: .init(state: .working, activity: "Building"), area: "Alerts"),
                thread("fb_2", agent: asking, area: "Settings"),
            ],
            builderOnline: true
        )

        let worker = ScriptedTransitionConnection(lists: [initial, swapped])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()
        model.statusFilter = .needsYou
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_1"])

        await model.refresh()

        // Zero pinned rows survived under .needsYou, so both Needs you and displayedFeedbackThreads sync cleanly to fb_2.
        #expect(model.displayedNeedsYouThreads.map(\.id) == ["fb_2"])
        #expect(model.displayedRemainingFeedbackThreads.isEmpty)
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_2"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func sectionLayoutTracksThreadIdentityAcrossNeedsYouDisappearance() {
        let beforeFlat = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(hasHeader: true, threadIDs: ["fb_ask"]),
                .init(hasHeader: true, threadIDs: ["fb_1", "fb_2", "fb_anchor"]),
            ]
        )
        let beforeCounts = [1, 2, 4, 0]
        #expect(beforeFlat.threadID(atSection: 2, item: 3, sectionItemCounts: beforeCounts) == "fb_anchor")
        #expect(beforeFlat.threadID(atSection: 2, item: 0, sectionItemCounts: beforeCounts) == nil)

        let afterFlat = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(hasHeader: true, threadIDs: ["fb_1", "fb_ask", "fb_2", "fb_anchor"]),
            ]
        )
        // Before UICollectionView applies the new sections, mismatch returns nil so stabilization waits safely.
        #expect(afterFlat.location(forThreadID: "fb_anchor", sectionItemCounts: beforeCounts) == nil)

        let afterCounts = [1, 5, 0]
        let relocated = afterFlat.location(forThreadID: "fb_anchor", sectionItemCounts: afterCounts)
        #expect(relocated?.section == 1)
        #expect(relocated?.item == 4)
    }
}

private actor ScriptedTransitionConnection: FeedbackConnection {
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
