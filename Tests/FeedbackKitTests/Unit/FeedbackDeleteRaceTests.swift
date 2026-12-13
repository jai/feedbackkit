@testable import FeedbackKit
import FeedbackKitTestSupport
import Testing

/// Delete and Restore (#14) against what else changes the list at the same time: another delete, a list read under
/// way, and Recently deleted read again when its first read did not happen.
@MainActor
struct FeedbackDeleteRaceTests {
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

    @Test func recentlyDeletedUnreadAtFirstIsReadWithTheListLater() async {
        let worker = FeedbackHTTP()
        let first = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await first.refresh()
        _ = await first.delete("sesn_1")
        // The screen opened on a connection without Delete, so Recently deleted was not read.
        let older = FeedbackClient(connection: FeedbackDeleteTests.OlderConnection())
        let model = FeedbackRequestsModel(client: older, defaults: nil)
        await model.readDeleted()
        model.connect(worker.client)

        await model.refresh()

        #expect(worker.requests.last == "GET /feedback?deleted=true")
        #expect(model.deletedThreads.map(\.id) == ["sesn_1"])
        await model.refresh()
        #expect(worker.requests.last == "GET /feedback", "once read, the list's reads leave it alone")
    }

    @Test func aPullReadsRecentlyDeletedAgain() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        await model.readDeleted()
        // Deleted on another device while this screen stays open.
        let other = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await other.refresh()
        _ = await other.delete("sesn_1")

        await model.pull()

        #expect(model.deletedThreads.map(\.id) == ["sesn_1"])
    }

    private static let twoRows = #"{"threads": [{"id": "sesn_1", "title": "Bigger clock", "#
        + #""createdAt": "2026-11-05T09:00:00Z"}, {"id": "sesn_2", "title": "Dark mode", "#
        + #""createdAt": "2026-11-04T09:00:00Z"}], "builderOnline": true}"#
}
