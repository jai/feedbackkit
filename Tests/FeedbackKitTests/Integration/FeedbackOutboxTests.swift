import AgentChatLive
import DurableNetworking
@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// A send is saved before it goes (#38): with no network it waits in the outbox on disk, a model made again from that
/// file still holds it, and it lands once when the network is back.
@MainActor
struct FeedbackOutboxTests {
    private static let quick: OutboxBackoff = {
        var backoff = OutboxBackoff()
        backoff.base = .milliseconds(10)
        backoff.cap = .milliseconds(40)
        backoff.floor = .milliseconds(5)
        return backoff
    }()

    @Test func aSendMadeOfflineSurvivesTheModelAndLandsOnceWhenTheNetworkIsBack() async throws {
        let folder = FileManager.default.temporaryDirectory.appending(path: "feedback-outbox-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: folder) }
        let place = FeedbackOutbox(file: folder.appending(path: "outbox.json"), backoff: Self.quick)
        let worker = SwitchedWorker()
        let route = FeedbackRoute.thread("sesn_1")

        do {
            let model = FeedbackRequestsModel(client: worker.client, defaults: nil, outbox: place)
            model.drafts[route.box] = "Bigger clock"
            await model.send(route)

            #expect(model.error == FeedbackRequestsModel.waitingToSend, "it says the message waits to go")
            #expect(model.pending[route.box]?.text == "Bigger clock" && model.isSending(route.box))
            #expect(model.draft(for: route.box).isEmpty, "the words are on their way, not back in the box")
            #expect(await model.outbox.snapshot.map(\.lane) == [route.box])
        }

        let again = FeedbackRequestsModel(client: worker.client, defaults: nil, outbox: place)
        try await eventually { again.pending[route.box]?.text == "Bigger clock" }
        #expect(await again.outbox.snapshot.count == 1, "the queued send is read back from the file")

        await worker.connect()
        try await eventually { await again.outbox.isEmpty }
        try await eventually { again.pending[route.box] == nil && !again.isSending(route.box) }

        #expect(await worker.accepted == ["Bigger clock"], "sent once")
        #expect(again.error == nil)
    }

    /// A lost connection is no refusal: the message stays queued, not back in the box, and goes again with the
    /// same body, so its `client_ref` makes it land once.
    @Test func aSendThatFailedGoesAgainByItselfWithTheSameIdempotencyKey() async throws {
        let rest = DirectHTTP(fails: true)
        let model = FeedbackRequestsModel(client: FeedbackClient(direct: FeedbackDirect(
            baseURL: URL(string: "https://worker.test")!, token: { _ in "fixture" }, http: rest, streams: rest, images: rest
        )), defaults: nil)
        let route = model.compose(reusing: nil)
        model.drafts[route.box] = "One message"

        await model.send(route)

        #expect(model.draft(for: route.box).isEmpty && model.isSending(route.box))
        #expect(model.error == "A network error interrupted the feedback request. Feedback is queued and will retry automatically.")
        await rest.setFails(false)
        await model.outbox.kick()
        try await eventually { model.pending[route.box] == nil && !model.isSending(route.box) }
        let requests = await rest.requests("POST", "/v2/feedback")
        let bodies = try requests.map { try JSONValue.decode(#require($0.httpBody)) }
        #expect(requests.count >= 2)
        #expect(Set(bodies).count == 1, "every try carries the same message and client_ref")
        #expect(model.error == nil, "the retry succeeded, so the failure explanation clears")
    }

    private func eventually(_ condition: @MainActor () async -> Bool) async throws {
        for _ in 0 ..< 400 {
            if await condition() {
                return
            }
            try await Task.sleep(for: .milliseconds(10))
        }
        Issue.record("the condition never held")
    }
}

/// The Worker behind a switch: every request fails as if offline until `connect`, then each send is accepted.
private actor SwitchedWorker: FeedbackConnection {
    private var isOnline = false
    private(set) var accepted: [String] = []

    nonisolated var client: FeedbackClient { FeedbackClient(connection: self) }

    func connect() {
        isOnline = true
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        throw URLError(.notConnectedToInternet)
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        guard isOnline else {
            throw URLError(.notConnectedToInternet)
        }
        let sent = try JSONDecoder().decode([String: JSONValue].self, from: JSONEncoder().encode(body))
        let text = sent["text"]?.string ?? ""
        accepted.append(text)
        let chat = #"{"id": "sesn_1", "isWorking": true, "builderOnline": true, "messages": ["#
            + #"{"id": "e1", "role": "you", "text": "\#(text)", "anchor": null}]}"#
        return try JSONDecoder().decode(type, from: Data(chat.utf8))
    }
}
