import DurableNetworking
@testable import FeedbackKit
import Foundation
import Testing

/// The list is one DurableNetworking `Inbox` read (#40): overlapping reads share one request, and what it shows says
/// how fresh it is. The kept-file side is `FeedbackListInboxFileTests`.
@MainActor
struct FeedbackListInboxTests {
    private static let readList = FeedbackList(
        threads: [FeedbackThread(
            id: "sesn_1", title: "Bigger clock", createdAt: "2026-11-05T09:00:00Z", thread: nil, agent: nil,
            shipped: nil, ended: false, initialMessage: nil, isCoordinator: false, area: nil
        )],
        builderOnline: true
    )

    @Test func overlappingRefreshesShareOneRequest() async {
        let worker = GatedListConnection(answers: [.success(Self.readList)])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)

        let reads = (0 ..< 3).map { _ in Task { await model.refresh() } }
        await worker.waitForReads(1)
        await Task.yield()
        #expect(model.isLoadingList)
        await worker.open()
        for read in reads {
            await read.value
        }

        #expect(await worker.reads == 1, "three refreshes while one read runs send one request")
        #expect(model.list == Self.readList && !model.isLoadingList)
        guard case .fresh = model.listState else {
            Issue.record("the shared read answered: fresh, not \(model.listState)")
            return
        }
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
