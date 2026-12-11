import AgentChatKit
@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import SwiftUI
import Synchronization
import Testing

/// Verifies the unread non-asking reply cue (`FeedbackUnreadPolicy`, `FeedbackUnreadStore`, `FeedbackRequestsModel`)
/// and macOS sidebar alignment geometry tokens (`FeedbackCardMetrics`).
@MainActor
struct FeedbackUnreadTests {
    private let stamp = "2026-12-09T07:00:00Z"

    private func thread(
        _ id: String,
        title: String = "Closed: keeping existing sort rule",
        agent: FeedbackThreadAgent? = .init(state: .idle),
        shipped: FeedbackShipped? = nil,
        ended: Bool = false,
        lastAgentAt: String? = nil,
        lastSentAt: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: shipped,
            ended: ended,
            initialMessage: "Check sort rule",
            isCoordinator: false,
            area: "Threads",
            lastAgentAt: lastAgentAt,
            lastSentAt: lastSentAt
        )
    }

    @Test func unreadPolicyMarksUnreadOnlyForFreshNonAskingIdleOrShippedReplies() throws {
        let replyTime = "2026-12-09T07:33:54.000Z"
        let earlierUser = "2026-12-09T07:33:02.792Z"
        let laterUser = "2026-12-09T07:35:00Z"
        let beforeReply = try #require(FeedbackUnreadPolicy.parseISO8601("2026-12-09T07:30:00Z"))
        let atReply = try #require(FeedbackUnreadPolicy.parseISO8601(replyTime))

        let nonAskingIdle = thread("t1", agent: .init(state: .idle), lastAgentAt: replyTime, lastSentAt: earlierUser)
        #expect(FeedbackUnreadPolicy.isUnread(thread: nonAskingIdle, readAt: nil, baselineAt: nil))
        #expect(FeedbackUnreadPolicy.isUnread(thread: nonAskingIdle, readAt: beforeReply, baselineAt: beforeReply))
        #expect(!FeedbackUnreadPolicy.isUnread(thread: nonAskingIdle, readAt: atReply, baselineAt: nil))
        #expect(!FeedbackUnreadPolicy.isUnread(thread: nonAskingIdle, readAt: nil, baselineAt: atReply))

        let staleNeedsYouNoAsk = thread(
            "t2",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false),
            lastAgentAt: replyTime,
            lastSentAt: earlierUser
        )
        #expect(FeedbackStatus(agent: staleNeedsYouNoAsk.agent, shipped: nil) == .idle)
        #expect(!FeedbackListPartition.needsYou(staleNeedsYouNoAsk))
        #expect(FeedbackUnreadPolicy.isUnread(thread: staleNeedsYouNoAsk, readAt: nil, baselineAt: beforeReply))

        let answeredElsewhere = thread("t3", agent: .init(state: .idle), lastAgentAt: replyTime, lastSentAt: laterUser)
        #expect(!FeedbackUnreadPolicy.isUnread(thread: answeredElsewhere, readAt: nil, baselineAt: nil))

        let asking = thread(
            "t4",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            lastAgentAt: replyTime
        )
        #expect(!FeedbackUnreadPolicy.isUnread(thread: asking, readAt: nil, baselineAt: nil))

        let working = thread("t5", agent: .init(state: .working, activity: "Building"), lastAgentAt: replyTime)
        #expect(!FeedbackUnreadPolicy.isUnread(thread: working, readAt: nil, baselineAt: nil))

        let ended = thread("t6", agent: .init(state: .idle), ended: true, lastAgentAt: replyTime)
        #expect(!FeedbackUnreadPolicy.isUnread(thread: ended, readAt: nil, baselineAt: nil))

        let noAgentReply = thread("t7", agent: .init(state: .idle), lastAgentAt: nil, lastSentAt: earlierUser)
        #expect(!FeedbackUnreadPolicy.isUnread(thread: noAgentReply, readAt: nil, baselineAt: nil))
    }

    private func unreadLifecycleLists() -> [FeedbackList] {
        let old = thread("fb_old", title: "Old reply", lastAgentAt: "2026-12-09T07:00:00Z", lastSentAt: "2026-12-09T06:50:00Z")
        let initial = FeedbackList(
            threads: [
                old,
                thread("fb_target", title: "Target", agent: .init(state: .working, activity: "Checking"), lastSentAt: "2026-12-09T07:33:02Z"),
            ],
            builderOnline: true
        )
        let afterReply = FeedbackList(
            threads: [
                old,
                thread("fb_target", agent: .init(state: .idle), lastAgentAt: "2026-12-09T07:33:54.000Z", lastSentAt: "2026-12-09T07:33:02.792Z"),
            ],
            builderOnline: true
        )
        let afterFollowUp = FeedbackList(
            threads: [
                old,
                thread("fb_target", agent: .init(state: .idle), lastAgentAt: "2026-12-09T08:15:00.000Z", lastSentAt: "2026-12-09T08:10:00.000Z"),
            ],
            builderOnline: true
        )
        return [initial, afterReply, afterFollowUp]
    }

    @Test func persistedUnreadStoreSeedsBaselineOnceAndLightsUpSubsequentNonAskingReplies() async throws {
        let storage = Mutex(FeedbackUnreadState())
        let store = FeedbackUnreadStore(
            load: { storage.withLock { $0 } },
            save: { next in storage.withLock { $0 = next } },
            seedsBaselineOnFirstLoad: true
        )
        let lists = unreadLifecycleLists()
        let fixedNow = try #require(FeedbackUnreadPolicy.parseISO8601("2026-12-09T07:34:00Z"))
        let worker = ScriptedUnreadConnection(lists: lists)
        let model = FeedbackRequestsModel(
            client: FeedbackClient(connection: worker), defaults: nil, unreadStore: store, now: { fixedNow }
        )

        await model.refresh()
        #expect(!model.isUnread(lists[0].threads[0]), "initial persisted load seeds baseline without flooding history")
        #expect(!model.isUnread(lists[0].threads[1]))

        await model.refresh()
        let closed = try #require(model.list.threads.first { $0.id == "fb_target" })
        #expect(!FeedbackListPartition.needsYou(closed) && model.count(for: .needsYou) == 0)
        #expect(model.isUnread(closed) && !model.isUnread(model.list.threads[0]))

        model.markRead("fb_target")
        #expect(!model.isUnread(closed), "opening the thread clears the unread cue")

        let relaunched = FeedbackRequestsModel(
            client: FeedbackClient(connection: worker), defaults: nil, unreadStore: store, now: { fixedNow }
        )
        relaunched.list = lists[1]
        #expect(!relaunched.isUnread(closed), "read watermark persists across launches")

        await relaunched.refresh()
        let updated = try #require(relaunched.list.threads.first { $0.id == "fb_target" })
        #expect(relaunched.isUnread(updated), "a newer non-asking reply lights up unread again")
    }

    @Test func listReadPrunesReadWatermarksToLiveThreads() async throws {
        let gone = try #require(FeedbackUnreadPolicy.parseISO8601("2026-12-01T00:00:00Z"))
        let kept = try #require(FeedbackUnreadPolicy.parseISO8601("2026-12-09T07:00:00Z"))
        let storage = Mutex(FeedbackUnreadState(
            readAtByThread: ["fb_live": kept, "fb_deleted": gone, "fb_older": gone],
            baselineAt: gone
        ))
        let store = FeedbackUnreadStore(
            load: { storage.withLock { $0 } },
            save: { next in storage.withLock { $0 = next } },
            seedsBaselineOnFirstLoad: true
        )
        let live = FeedbackList(
            threads: [
                thread("fb_live", lastAgentAt: "2026-12-09T07:00:00Z"),
                thread("fb_new", lastAgentAt: "2026-12-09T08:00:00Z"),
            ],
            builderOnline: true
        )
        let worker = ScriptedUnreadConnection(lists: [live])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil, unreadStore: store)

        await model.refresh()

        #expect(Set(model.unreadState.readAtByThread.keys) == ["fb_live"], "only live thread ids remain")
        #expect(storage.withLock { Set($0.readAtByThread.keys) } == ["fb_live"], "the pruned map is saved")
        #expect(storage.withLock { $0.baselineAt } == gone, "the upgrade baseline is kept")
    }

    @Test func macOSSidebarCardMetricsAlignRailsAndWaitingBarGapWithoutDisturbingIOSInsets() {
        #expect(FeedbackCardMetrics.macRowHorizontalInset == ChatSpace.md)
        #expect(FeedbackCardMetrics.macRowInsets.leading == ChatSpace.md)
        #expect(FeedbackCardMetrics.macRowInsets.trailing == ChatSpace.md)
        #expect(FeedbackCardMetrics.macWaitingContentLeadingPadding == FeedbackCardMetrics.accentBarWidth + ChatSpace.sm)

        #expect(!FeedbackCardMetrics.macSegmentDrawsAccentBar(tone: .waiting, position: .top))
        #expect(FeedbackCardMetrics.macSegmentLeadingPadding(tone: .waiting, position: .top) == 0)

        for position in [FeedbackCardPosition.middle, .bottom, .only] {
            #expect(FeedbackCardMetrics.macSegmentDrawsAccentBar(tone: .waiting, position: position))
            #expect(
                FeedbackCardMetrics.macSegmentLeadingPadding(tone: .waiting, position: position)
                    == FeedbackCardMetrics.accentBarWidth + ChatSpace.sm
            )
            #expect(!FeedbackCardMetrics.macSegmentDrawsAccentBar(tone: .item, position: position))
            #expect(FeedbackCardMetrics.macSegmentLeadingPadding(tone: .item, position: position) == 0)
        }

        // iOS card insets stay unchanged.
        #expect(FeedbackCardMetrics.rowInsets == EdgeInsets(top: 11, leading: 14, bottom: 11, trailing: 14))
        #expect(FeedbackCardMetrics.headerInsets == EdgeInsets(top: 11, leading: 14, bottom: 10, trailing: 14))
    }
}

private actor ScriptedUnreadConnection: FeedbackConnection {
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
