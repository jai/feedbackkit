@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Delete and Restore (#14, docs/api.md): a chat's sender, or an app owner, deletes it on the Worker. It leaves the list
/// at once and stays in Recently deleted, where Restore brings it back, for 30 days.
@MainActor
struct FeedbackDeleteTests {
    /// A host's connection from before Delete: it reads and sends, and has no DELETE.
    private struct OlderConnection: FeedbackConnection {
        func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
            throw URLError(.notConnectedToInternet)
        }

        func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
            _ path: String, _ body: Body, as type: Answer.Type
        ) async throws -> Answer {
            throw URLError(.notConnectedToInternet)
        }
    }

    @Test func deleteLeavesTheListAndRecentlyDeletedListsIt() async throws {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        #expect(model.canDelete(try #require(model.list.threads.first)))

        let result = await model.delete("sesn_1")

        #expect((try? result.get()) != nil)
        #expect(worker.requests.contains("DELETE /feedback/sesn_1"))
        #expect(model.visibleThreads.isEmpty)
        #expect(model.deletedThreads.map(\.id) == ["sesn_1"])
        #expect(model.deletedThreads.first?.title == "Bigger clock")
        await model.refresh(applyingOrder: true)
        #expect(model.visibleThreads.isEmpty, "the Worker's next list leaves it out too")
    }

    @Test func restoreBringsTheChatBack() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        _ = await model.delete("sesn_1")

        let result = await model.restore("sesn_1")

        #expect((try? result.get()) != nil)
        #expect(worker.requests.contains("POST /feedback/sesn_1/restore"))
        #expect(model.visibleThreads.map(\.id) == ["sesn_1"])
        #expect(model.deletedThreads.isEmpty)
    }

    @Test func recentlyDeletedIsReadFromTheWorker() async {
        let worker = FeedbackHTTP()
        let first = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await first.refresh()
        _ = await first.delete("sesn_1")

        let another = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await another.readDeleted()

        #expect(worker.requests.contains("GET /feedback?deleted=true"))
        #expect(another.deletedThreads.map(\.id) == ["sesn_1"])
        #expect(another.deletedThreads.first?.daysLeft(now: Self.date("2026-12-13T09:00:00Z")) == 29)
    }

    @Test func someoneNeitherSenderNorOwnerIsRefusedAndTheChatStays() async {
        let worker = FeedbackHTTP()
        worker.refuses(delete: 403)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()

        let result = await model.delete("sesn_1")

        guard case .failure(let error) = result else {
            Issue.record("a refused delete succeeded")
            return
        }
        #expect(error.message == "Only the chat’s sender or an app owner can do that.")
        #expect(model.visibleThreads.map(\.id) == ["sesn_1"])
        #expect(model.deletedThreads.isEmpty)
    }

    @Test func aRestoreAfterTheUndoPeriodSaysSoAndLeavesRecentlyDeleted() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        _ = await model.delete("sesn_1")
        worker.refuses(restore: 410)

        let result = await model.restore("sesn_1")

        guard case .failure(let error) = result else {
            Issue.record("an expired restore succeeded")
            return
        }
        #expect(error.message == "It can’t be restored: its 30 days have passed.")
        #expect(model.deletedThreads.isEmpty)
        #expect(model.visibleThreads.isEmpty)
    }

    @Test func aListReadFromBeforeTheDeleteDoesNotBringTheChatBack() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        _ = await model.delete("sesn_1")
        let stale = FeedbackList(threads: [Self.row("sesn_1")],
                                 builderOnline: true)

        #expect(model.withLocalDeletions(stale).threads.isEmpty)
        #expect(model.withLocalDeletions(FeedbackList(threads: [], builderOnline: true)).threads.isEmpty)
        #expect(model.withLocalDeletions(stale).threads.map(\.id) == ["sesn_1"],
                "once a read leaves it out, a later one that has it (restored elsewhere) shows it")
    }

    @Test func aListReadFromBeforeTheRestoreDoesNotTakeTheChatAway() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        _ = await model.delete("sesn_1")
        // The list read right after Restore was begun before the Worker had it.
        let row = #"{"threads": [{"id": "sesn_1", "title": "Bigger clock", "createdAt": "2026-11-05T09:00:00Z"}], "#
            + #""builderOnline": true}"#
        worker.lists(#"{"threads": [], "builderOnline": true}"#)
        _ = await model.restore("sesn_1")
        #expect(model.visibleThreads.map(\.id) == ["sesn_1"])

        worker.lists(row)
        await model.refresh(applyingOrder: true)
        #expect(model.restoredMask.isEmpty, "a read that lists it ends the hold")
        #expect(model.withLocalDeletions(FeedbackList(threads: [], builderOnline: true)).threads.isEmpty,
                "after that, a read without it (deleted elsewhere) leaves it out")
    }

    @Test func deletingAChatTheWorkerNoLongerHasPromisesNoRestore() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        worker.lists(#"{"threads": [], "builderOnline": true}"#)

        let result = await model.delete("sesn_1")

        guard case .failure(let error) = result else {
            Issue.record("a delete the Worker answered 404 succeeded")
            return
        }
        #expect(error.message == "This chat is no longer on FeedbackKit.")
        #expect(model.deletedThreads.isEmpty)
        #expect(model.deletedMask.isEmpty)
        #expect(model.visibleThreads.isEmpty, "the list was read again")
    }

    @Test func restoringAChatRestoredOnAnotherDeviceLeavesRecentlyDeleted() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        _ = await model.delete("sesn_1")
        let other = FeedbackRequestsModel(client: worker.client, defaults: nil)
        #expect((try? await other.restore("sesn_1").get()) != nil)

        let result = await model.restore("sesn_1")

        #expect((try? result.get()) != nil)
        #expect(model.deletedThreads.isEmpty)
        #expect(model.restoredMask.isEmpty, "the Worker's list, not this device, shows it")
        #expect(model.visibleThreads.map(\.id) == ["sesn_1"])
    }

    @Test func twoDeletesAtOnceBothLeaveTheList() async {
        let worker = FeedbackHTTP(list: Self.twoRows)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()

        async let first = model.delete("sesn_1")
        async let second = model.delete("sesn_2")
        _ = await (first, second)

        #expect(model.visibleThreads.isEmpty, "neither delete puts back the chat the other took away")
        #expect(Set(model.deletedThreads.map(\.id)) == ["sesn_1", "sesn_2"])
    }

    @Test func aDeleteDuringAListReadIsNotUndoneByIt() async {
        for _ in 0 ..< 10 {
            let worker = FeedbackHTTP(list: Self.twoRows)
            let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
            await model.refresh()

            async let read: Void = model.refresh(applyingOrder: false)
            async let deleted = model.delete("sesn_1")
            _ = await (read, deleted)

            #expect(model.visibleThreads.map(\.id) == ["sesn_2"])
        }
    }

    @Test func aRestoreWithNoRowHeldHereReadsAgainUntilTheListHasIt() async {
        let worker = FeedbackHTTP()
        let first = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await first.refresh()
        _ = await first.delete("sesn_1")
        // Another launch: Recently deleted comes from the Worker, and this device holds no row to put back.
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        await model.readDeleted()
        // The read that the restore's own read joins was begun before the Worker had the restore.
        worker.lists(#"{"threads": [], "builderOnline": true}"#)
        let reads = worker.requests.filter { $0 == "GET /feedback" }.count

        _ = await model.restore("sesn_1")

        #expect(worker.requests.filter { $0 == "GET /feedback" }.count == reads + 2,
                "a read without the restored chat is followed by one more")
    }

    @Test func theCoordinatorAndAConnectionWithoutDeleteOfferNoDelete() async throws {
        let older = FeedbackRequestsModel(client: FeedbackClient(connection: OlderConnection()), defaults: nil)
        let row = Self.row("sesn_1")
        #expect(!older.canDelete(row))
        await #expect(throws: FeedbackRefusal.self) {
            try await FeedbackClient(connection: OlderConnection()).delete("sesn_1")
        }

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        let coordinator = Self.row("c1", isCoordinator: true)
        #expect(!model.canDelete(coordinator))
    }

    @Test func samplesDeleteAndRestoreOnTheDeviceOnly() async throws {
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: OlderConnection(), samples: Self.samples),
                                          defaults: nil)
        await model.refresh()
        let first = try #require(model.visibleThreads.first)
        #expect(model.canDelete(first))

        #expect((try? await model.delete(first.id).get()) != nil)
        #expect(!model.visibleThreads.contains { $0.id == first.id })
        #expect(model.deletedThreads.map(\.id) == [first.id])

        #expect((try? await model.restore(first.id).get()) != nil)
        #expect(model.visibleThreads.contains { $0.id == first.id })
        #expect(model.deletedThreads.isEmpty)
    }

    @Test func theDeletedListPathKeepsItsQuery() async throws {
        let seen = Seen()
        let connection = URLFeedbackConnection(baseURL: { URL(string: "https://worker.example.com/api")! },
                                               bearer: { "token" }, exchange: { request in
                                                   await seen.add(request.url!)
                                                   let response = HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: nil)!
                                                   return (Data(#"{"threads": []}"#.utf8), response)
                                               })
        _ = try await FeedbackClient(connection: connection).deleted()
        #expect(await seen.urls.map(\.absoluteString) == ["https://worker.example.com/api/feedback?deleted=true"])
    }

    @Test func theDirectPathDeletesRestoresAndListsUnderV2() async throws {
        let rest = DirectHTTP(list: #"{"threads":[{"id":"chat-1","title":"Bigger clock","sender":"sam","#
            + #""createdAt":"2026-11-05T09:00:00.000Z","deletedAt":"2026-12-12T09:00:00.000Z"}]}"#)
        let client = FeedbackClient(direct: FeedbackDirect(
            baseURL: URL(string: "https://worker.test")!, token: { _ in "token" }, http: rest, streams: rest, images: rest
        ))
        try await client.delete("chat-1")
        try await client.restore("chat-1")
        let deleted = try await client.deleted()

        #expect(await rest.requests("DELETE", "/v2/feedback/chat-1").count == 1)
        #expect(await rest.requests("POST", "/v2/feedback/chat-1/restore").count == 1)
        #expect(await rest.requests.last?.url?.query() == "deleted=true")
        #expect(deleted.map(\.sender) == ["sam"], "the Worker's timestamps carry milliseconds")
        #expect(deleted.first?.daysLeft(now: Self.date("2027-01-11T08:00:00Z")) == 1)
        #expect(deleted.first?.daysLeft(now: Self.date("2027-01-11T10:00:00Z")) == 0)
    }

    private actor Seen {
        var urls: [URL] = []
        func add(_ url: URL) { urls.append(url) }
    }

    private static let twoRows = #"{"threads": [{"id": "sesn_1", "title": "Bigger clock", "#
        + #""createdAt": "2026-11-05T09:00:00Z"}, {"id": "sesn_2", "title": "Dark mode", "#
        + #""createdAt": "2026-11-04T09:00:00Z"}], "builderOnline": true}"#

    private static func row(_ id: String, isCoordinator: Bool = false) -> FeedbackThread {
        FeedbackThread(id: id, title: "Bigger clock", createdAt: "2026-11-05T09:00:00Z", isCoordinator: isCoordinator,
                       lastAgentAt: nil, lastSentAt: nil)
    }

    private static let samples = FeedbackSamples(
        list: FeedbackList(threads: [row("sesn_1"), row("sesn_2")], builderOnline: true),
        chat: { FeedbackChat(
            id: $0, messages: [], isWorking: false, activity: nil, problem: nil, costCents: 0, builderOnline: true
        ) },
        answer: "ok"
    )

    private static func date(_ iso: String) -> Date {
        ISO8601DateFormatter().date(from: iso)!
    }
}
