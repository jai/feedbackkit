@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Status filter bar matching, live counts, and pinned Coordinator chat routing and wire behavior.
@MainActor
struct FeedbackStatusFilterTests {
    private let url = URL(string: "https://github.com/acme/notes")!
    private let stamp = "2026-12-02T00:00:00Z"

    private func commit(released: Bool = false, checks: FeedbackShipped.Checks? = .success) -> FeedbackShipped.Commit {
        .init(
            sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", title: "fix: notes", url: url, checks: checks,
            release: released ? .init(tag: "v1.2.0", name: "v1.2.0", url: url) : nil
        )
    }

    private func thread(
        _ id: String,
        agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil,
        ended: Bool = false,
        coordinator: Bool = false
    ) -> FeedbackThread {
        FeedbackThread(
            id: id, title: id, createdAt: stamp, thread: nil, agent: agent,
            shipped: shipped, ended: ended, initialMessage: nil, isCoordinator: coordinator
        )
    }

    @Test func filterBucketsMatchEveryFeedbackStatus() {
        let queued = thread("queued", agent: .init(state: .working, activity: nil, isQueued: true))
        let building = thread("building", agent: .init(state: .working, activity: "Testing"))
        let asks = thread(
            "asks", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            shipped: .init(commits: [commit(released: true)], prs: [])
        )
        let needsReply = thread("needs", agent: .init(state: .needsYou))
        let onMain = thread("main", agent: .init(state: .idle), shipped: .init(commits: [commit()], prs: []))
        let released = thread(
            "released", agent: .init(state: .idle),
            shipped: .init(commits: [commit(released: true)], prs: []), ended: true
        )
        let prOpen = thread(
            "pr", agent: .init(state: .needsYou),
            shipped: .init(commits: [], prs: [.init(number: 5, title: "Fix", url: url, state: .open, checks: .pending)])
        )
        let idle = thread("idle", agent: .init(state: .idle))
        let endedPlain = thread("ended", agent: .init(state: .needsYou), ended: true)

        #expect(FeedbackStatusFilter.working.matches(queued))
        #expect(FeedbackStatusFilter.working.matches(building))
        #expect(!FeedbackStatusFilter.working.matches(asks))

        #expect(FeedbackStatusFilter.needsYou.matches(asks))
        #expect(!FeedbackStatusFilter.needsYou.matches(needsReply), "non-asking replies do not match Needs you")
        #expect(!FeedbackStatusFilter.needsYou.matches(onMain))
        #expect(!FeedbackStatusFilter.needsYou.matches(endedPlain))

        #expect(FeedbackStatusFilter.shipped.matches(onMain))
        #expect(FeedbackStatusFilter.shipped.matches(released))
        #expect(FeedbackStatusFilter.shipped.matches(prOpen))
        #expect(!FeedbackStatusFilter.shipped.matches(asks), "an open question moves the row out of shipped into needsYou")
        #expect(!FeedbackStatusFilter.shipped.matches(idle))

        for item in [queued, building, asks, needsReply, onMain, released, prOpen, idle, endedPlain] {
            #expect(FeedbackStatusFilter.all.matches(item))
        }
    }

    @Test func modelFiltersFeedbackThreadsSeparatelyFromPinnedCoordinatorAndComputesLiveCounts() {
        let coord = thread(
            "fb_coord", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), coordinator: true
        )
        let waiting = thread("fb_wait", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true))
        let active = thread("fb_work", agent: .init(state: .working, activity: "Building"))
        let shipped = thread("fb_ship", agent: .init(state: .idle), shipped: .init(commits: [commit(released: true)], prs: []))
        let idle = thread("fb_idle", agent: .init(state: .idle))

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(threads: [coord, waiting, active, shipped, idle], builderOnline: true)

        #expect(model.coordinatorThread?.id == "fb_coord")
        #expect(model.feedbackThreads.map(\.id) == ["fb_wait", "fb_work", "fb_ship", "fb_idle"])
        #expect(model.count(for: .all) == 4)
        #expect(model.count(for: .needsYou) == 1)
        #expect(model.count(for: .working) == 1)
        #expect(model.count(for: .shipped) == 1)
        #expect(model.needsAttentionCount == 2, "tab attention count includes both coordinator and individual questions")

        model.statusFilter = .needsYou
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_wait"])
        model.statusFilter = .working
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_work"])
        model.statusFilter = .shipped
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_ship"])
    }

    @Test func coordinatorFlagDecodesAndEncodesBackwardsCompatibly() throws {
        let withFlag = #"{"id":"fb_1","title":"Coordinator","createdAt":"2026-12-02T00:00:00Z","coordinator":true}"#
        let decoded = try JSONDecoder().decode(FeedbackThread.self, from: Data(withFlag.utf8))
        #expect(decoded.isCoordinator)
        let reencoded = try String(decoding: JSONEncoder().encode(decoded), as: UTF8.self)
        #expect(reencoded.contains(#""coordinator":true"#))

        let legacy = #"{"id":"fb_2","title":"Regular","createdAt":"2026-12-02T00:00:00Z"}"#
        let legacyDecoded = try JSONDecoder().decode(FeedbackThread.self, from: Data(legacy.utf8))
        #expect(!legacyDecoded.isCoordinator)
        let legacyReencoded = try String(decoding: JSONEncoder().encode(legacyDecoded), as: UTF8.self)
        #expect(!legacyReencoded.contains("coordinator"))
    }

    @Test func startingCoordinatorSendsCoordinatorFlagAndKeepsRoutePersistent() async throws {
        let transport = DirectHTTP(
            list: #"{"threads":[{"id":"fb_coord1","title":"Coordinator","createdAt":"2026-12-02T00:00:00Z","coordinator":true}],"builderOnline":true}"#,
            chat: #"{"id":"fb_coord1","messages":[{"id":"m1","role":"you","text":"Status?"}],"isWorking":true,"builderOnline":true}"#
        )
        let direct = FeedbackDirect(
            baseURL: URL(string: "https://worker.example.com")!,
            token: { _ in "tok" },
            http: transport,
            streams: transport,
            images: transport
        )
        let model = FeedbackRequestsModel(client: FeedbackClient(direct: direct), defaults: nil)

        #expect(model.title(for: .coordinator) == "Coordinator")
        model.drafts[FeedbackRoute.coordinator.box] = "Status?"
        await model.send(.coordinator)

        #expect(model.thread(for: .coordinator) == "fb_coord1")
        #expect(model.coordinatorThread?.id == "fb_coord1")
        #expect(model.route(for: nil, keeping: .coordinator) == .coordinator)
        #expect(model.route(for: "fb_coord1", keeping: .thread("other")) == .coordinator)

        let post = try #require(await transport.requests("POST", "/v2/feedback").first)
        let body = try #require(post.httpBody)
        let json = try #require(JSONSerialization.jsonObject(with: body) as? [String: Any])
        #expect(json["coordinator"] as? Bool == true)

        model.drafts[FeedbackRoute.coordinator.box] = "Follow up"
        await model.send(.coordinator)
        let reply = try #require(await transport.requests("POST", "/v2/feedback/fb_coord1").first)
        let replyBody = try #require(reply.httpBody)
        let replyJSON = try #require(JSONSerialization.jsonObject(with: replyBody) as? [String: Any])
        #expect(replyJSON["coordinator"] == nil, "replies to an existing coordinator chat omit the creation flag")
    }

    @Test func answeredAndAskedPreserveCoordinatorFlag() {
        let coord = thread("fb_coord", agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), coordinator: true)
        #expect(coord.answered().isCoordinator)
        #expect(coord.answered().asked().isCoordinator)
    }
}
