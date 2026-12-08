@testable import FeedbackKit
import Foundation
import Testing

/// Property-style verification: for arbitrary lists of chats and sequences of live status transitions,
/// the "Needs you" pill count, section badge, and single predicate agree and every chat appears in exactly one partition.
@MainActor
struct FeedbackNeedsYouPropertyTests {
    private let url = URL(string: "https://github.com/acme/notes")!
    private let stamp = "2026-12-08T09:00:00Z"
    private let areas: [String?] = ["Alerts", "Settings", "Sync", "Threads", nil]

    private struct ThreadState {
        let agent: FeedbackThreadAgent?
        let shipped: FeedbackShipped?
        let ended: Bool
    }

    private func commit(released: Bool) -> FeedbackShipped.Commit {
        .init(
            sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
            title: "fix: sample update",
            url: url,
            checks: .success,
            release: released ? .init(tag: "v1.7.0", name: "v1.7.0", url: url) : nil
        )
    }

    private func randomState(using rng: inout SeededGenerator) -> ThreadState {
        let released = FeedbackShipped(commits: [commit(released: true)], prs: [])
        let onMain = FeedbackShipped(commits: [commit(released: false)], prs: [])
        switch rng.nextInt(upperBound: 9) {
        case 0: return ThreadState(agent: .init(state: .working, activity: nil, isQueued: true), shipped: nil, ended: false)
        case 1: return ThreadState(agent: .init(state: .working, activity: "Building"), shipped: nil, ended: false)
        case 2: return ThreadState(agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), shipped: nil, ended: false)
        case 3: return ThreadState(agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), shipped: released, ended: false)
        case 4: return ThreadState(agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false), shipped: nil, ended: false)
        case 5: return ThreadState(agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: false), shipped: onMain, ended: false)
        case 6: return ThreadState(agent: .init(state: .idle), shipped: released, ended: false)
        case 7: return ThreadState(agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true), shipped: nil, ended: true)
        default: return ThreadState(agent: .init(state: .idle), shipped: nil, ended: false)
        }
    }

    private func makeThread(
        _ id: String, title: String, state: ThreadState, coordinator: Bool = false, area: String?
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: stamp,
            thread: nil,
            agent: state.agent,
            shipped: state.shipped,
            ended: state.ended,
            initialMessage: "Details for \(id)",
            isCoordinator: coordinator,
            area: area
        )
    }

    private func applyViewMode(for step: Int, on model: FeedbackRequestsModel) {
        switch step {
        case 5:
            model.groupByArea = true
            model.toggleAreaCollapsed("alerts")
        case 9:
            model.searchQuery = "sync"
        case 12:
            model.clearSearch()
            model.statusFilter = .needsYou
        case 14:
            model.statusFilter = .working
        case 15:
            model.statusFilter = .shipped
        case 16:
            model.statusFilter = .all
            model.groupByArea = false
        default:
            break
        }
    }

    private func assertInvariants(on model: FeedbackRequestsModel, trial: Int, step: Int) {
        let pillCount = model.count(for: .needsYou)
        let needsYouIDs = model.displayedNeedsYouThreads.map(\.id)
        let expectedNeedsYou = model.filteredFeedbackThreads.filter(FeedbackListPartition.needsYou)

        if model.statusFilter == .all || model.statusFilter == .needsYou {
            #expect(pillCount == needsYouIDs.count, "trial \(trial) step \(step): pill \(pillCount) != section \(needsYouIDs.count)")
            #expect(needsYouIDs.count == expectedNeedsYou.count)
            #expect(Set(needsYouIDs) == Set(expectedNeedsYou.map(\.id)))
        } else {
            #expect(!model.showsNeedsYouSection && needsYouIDs.isEmpty)
            let scopedCount = model.feedbackThreads.count { thread in
                FeedbackListPartition.needsYou(thread) && FeedbackSearch.matches(thread, query: model.searchQuery)
            }
            #expect(pillCount == scopedCount)
        }

        let remainingFlatIDs = model.displayedRemainingFeedbackThreads.map(\.id)
        let flatDisplayedIDs = model.displayedFeedbackThreads.map(\.id)
        #expect(Set(needsYouIDs).isDisjoint(with: Set(remainingFlatIDs)))
        #expect(needsYouIDs.count + remainingFlatIDs.count == flatDisplayedIDs.count)
        #expect(Set(needsYouIDs).union(remainingFlatIDs) == Set(flatDisplayedIDs))

        let remainingGroupedIDs = model.displayedRemainingGroupedFeedbackThreads.flatMap { $0.threads.map(\.id) }
        #expect(Set(needsYouIDs).isDisjoint(with: Set(remainingGroupedIDs)))
        #expect(Set(remainingGroupedIDs).count == remainingGroupedIDs.count)
        #expect(Set(needsYouIDs).union(remainingGroupedIDs) == Set(flatDisplayedIDs))
    }

    @Test func pillSectionParityAndExactSinglePartitionAcrossRandomStatusSequences() async {
        var rng = SeededGenerator(state: 0x5EED_CAFE_1234_5678)
        let coordState = ThreadState(
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            shipped: nil,
            ended: false
        )

        for trial in 0..<8 {
            let count = 6 + rng.nextInt(upperBound: 10)
            var currentThreads = [makeThread("fb_coord", title: "Coordinator", state: coordState, coordinator: true, area: nil)]
            for index in 0..<count {
                let title = index.isMultiple(of: 2) ? "Sync note \(index)" : "Alert view \(index)"
                currentThreads.append(
                    makeThread("fb_\(trial)_\(index)", title: title, state: randomState(using: &rng), area: areas[rng.nextInt(upperBound: areas.count)])
                )
            }

            let connection = MutablePropertyConnection(list: FeedbackList(threads: currentThreads, builderOnline: true))
            let model = FeedbackRequestsModel(client: FeedbackClient(connection: connection), defaults: nil)
            await model.refresh()

            for step in 0..<18 {
                let mutations = 1 + rng.nextInt(upperBound: 3)
                for _ in 0..<mutations {
                    let target = 1 + rng.nextInt(upperBound: count)
                    let existing = currentThreads[target]
                    let area = rng.nextInt(upperBound: 4) == 0 ? areas[rng.nextInt(upperBound: areas.count)] : existing.area
                    currentThreads[target] = makeThread(existing.id, title: existing.title, state: randomState(using: &rng), area: area)
                }
                applyViewMode(for: step, on: model)
                await connection.set(FeedbackList(threads: currentThreads, builderOnline: true))
                await model.refresh()
                assertInvariants(on: model, trial: trial, step: step)
            }
        }
    }
}

private struct SeededGenerator {
    var state: UInt64

    mutating func next() -> UInt64 {
        state = state &* 6_364_136_223_846_793_005 &+ 1_442_695_040_888_963_407
        return state
    }

    mutating func nextInt(upperBound: Int) -> Int {
        Int(next() % UInt64(upperBound))
    }
}

private actor MutablePropertyConnection: FeedbackConnection {
    private var current: FeedbackList

    init(list: FeedbackList) {
        current = list
    }

    func set(_ list: FeedbackList) {
        current = list
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        guard let answer = current as? Answer else {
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
