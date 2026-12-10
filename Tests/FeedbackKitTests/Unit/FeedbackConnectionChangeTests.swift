@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// A host's direct connection can come after launch, while the person writes or sends: the model changes its
/// connection and keeps everything the person has in it.
@MainActor
struct FeedbackConnectionChangeTests {
    private static let otherList = #"{"threads": [{"id": "sesn_2", "title": "Smaller clock", "#
        + #""createdAt": "2026-11-06T09:00:00Z"}], "builderOnline": true}"#

    @Test func unsentWordsAndPicturesStay() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        let draft = model.compose(reusing: nil)
        model.drafts[draft.box] = "Bigger clock"
        model.drafts[FeedbackRoute.thread("sesn_1").box] = "And red"
        let attachments = model.attachments(for: draft.box)
        let before = model.connection

        model.connect(FeedbackHTTP().client)

        #expect(model.connection != before, "what reads through the model starts again")
        #expect(model.draft(for: draft.box) == "Bigger clock")
        #expect(model.draft(for: FeedbackRoute.thread("sesn_1").box) == "And red")
        #expect(model.attachments(for: draft.box) === attachments)
        #expect(model.compose(reusing: draft) == draft, "the same new conversation, still unsent")
    }

    @Test func aMessageOnItsWayArrivesAndItsNewChatStaysTheSameConversation() async {
        let gate = Gate()
        let old = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: old.client(holding: gate), defaults: nil)
        let draft = model.compose(reusing: nil)
        model.drafts[draft.box] = "Bigger clock"
        let sending = Task { await model.send(draft) }
        await gate.isReached()
        #expect(model.isSending(draft.box))

        let new = FeedbackHTTP(list: Self.otherList)
        model.connect(new.client)
        #expect(model.isSending(draft.box), "still on its way")
        gate.open()
        await sending.value

        #expect(model.thread(for: draft) == "sesn_1", "the conversation goes on as the chat it became")
        #expect(model.error == nil)
        #expect(old.requests == ["POST /feedback"])
        #expect(new.requests == ["GET /feedback"], "and the list is read through the new connection")
    }

    @Test func aReadUnderWayOnTheOldConnectionDoesNotAnswerForTheNewOne() async {
        let gate = Gate()
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client(holding: gate), defaults: nil)
        let reading = Task { await model.refresh() }
        await gate.isReached()

        model.connect(FeedbackHTTP(list: Self.otherList).client)
        await model.refresh()
        #expect(model.list.threads.map(\.id) == ["sesn_2"])
        gate.open()
        await reading.value
        #expect(model.list.threads.map(\.id) == ["sesn_2"], "the old answer comes too late to count")
        #expect(model.listError == nil)
    }
}

/// Holds a request until the test lets it through.
private final class Gate: @unchecked Sendable {
    private let reached = AsyncStream<Void>.makeStream()
    private let opened = AsyncStream<Void>.makeStream()

    func isReached() async {
        for await _ in reached.stream { return }
    }

    func open() {
        opened.continuation.finish()
    }

    func wait() async {
        reached.continuation.yield()
        // Not the asking task's cancellation: an answer can come after it.
        await Task.detached { [opened] in for await _ in opened.stream {} }.value
    }
}

private extension FeedbackHTTP {
    func client(holding gate: Gate) -> FeedbackClient {
        FeedbackClient(connection: URLFeedbackConnection(
            baseURL: { URL(string: "https://worker.example.com")! }, bearer: { "token" },
            exchange: { request in
                await gate.wait()
                return self.answer(request)
            }
        ))
    }
}
