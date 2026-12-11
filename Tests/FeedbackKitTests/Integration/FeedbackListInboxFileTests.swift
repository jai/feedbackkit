import DurableNetworking
@testable import FeedbackKit
import Foundation
import Testing

/// The list's inbox on a kept file (#40): a launch with no network opens on the kept list as `cached`, a failed read
/// holds it, and the next read makes it `fresh` and is kept for the launch after.
@MainActor
struct FeedbackListInboxFileTests {
    private static let keptList = FeedbackList(
        threads: [FeedbackThread(
            id: "sesn_0", title: "Kept from before", createdAt: "2026-11-04T09:00:00Z", thread: nil, agent: nil,
            shipped: nil, ended: false, initialMessage: nil, isCoordinator: false, area: nil
        )],
        builderOnline: false
    )
    private static let readList = FeedbackList(
        threads: [FeedbackThread(
            id: "sesn_1", title: "Bigger clock", createdAt: "2026-11-05T09:00:00Z", thread: nil, agent: nil,
            shipped: nil, ended: false, initialMessage: nil, isCoordinator: false, area: nil
        )],
        builderOnline: true
    )

    private static func keep() -> (FeedbackKeep, URL) {
        let folder = FileManager.default.temporaryDirectory.appending(path: "feedback-inbox-\(UUID().uuidString)")
        return (FeedbackKeep(file: folder.appending(path: "list.json")), folder)
    }

    @Test func aLaunchOfflineShowsTheKeptListAsCachedThenAReadMakesItFresh() async throws {
        let (keep, folder) = Self.keep()
        defer { try? FileManager.default.removeItem(at: folder) }
        keep.keep(Self.keptList)
        let worker = GatedListConnection(answers: [.failure(URLError(.notConnectedToInternet)), .success(Self.readList)])

        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil, keep: keep)

        guard case .cached(let kept, _) = model.listState else {
            Issue.record("a launch opens on the kept list as cached, not \(model.listState)")
            return
        }
        #expect(kept == Self.keptList && model.list == Self.keptList)

        await worker.open()
        await model.refresh()
        guard case .stale(let held, _, .failed) = model.listState else {
            Issue.record("an offline read keeps the kept list, not \(model.listState)")
            return
        }
        #expect(held == Self.keptList && model.list == Self.keptList && model.listError != nil)

        await model.refresh()
        guard case .fresh(let read, _) = model.listState else {
            Issue.record("the read answered: the list is fresh, not \(model.listState)")
            return
        }
        #expect(read == Self.readList && model.list == Self.readList && model.listError == nil)
        let relaunched = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil, keep: keep)
        #expect(relaunched.list == Self.readList, "the answer is kept for the next launch")
    }
}

/// Answers `/feedback` reads in turn once opened; until then each read waits.
private actor GatedListConnection: FeedbackConnection {
    private var answers: [Result<FeedbackList, any Error>]
    private(set) var reads = 0
    private var isOpen = false
    private var waiting: [CheckedContinuation<Void, Never>] = []

    init(answers: [Result<FeedbackList, any Error>]) {
        self.answers = answers
    }

    func open() {
        isOpen = true
        waiting.forEach { $0.resume() }
        waiting = []
    }

    func waitForReads(_ count: Int) async {
        while reads < count {
            await Task.yield()
        }
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        reads += 1
        if !isOpen {
            await withCheckedContinuation { waiting.append($0) }
        }
        let answer = answers.count > 1 ? answers.removeFirst() : answers[0]
        guard let list = try answer.get() as? Answer else {
            throw URLError(.cannotDecodeContentData)
        }
        return list
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        throw URLError(.unsupportedURL)
    }
}
