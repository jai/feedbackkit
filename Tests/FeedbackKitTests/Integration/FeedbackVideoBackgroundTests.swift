import AgentChatKit
import AgentChatLive
import DurableNetworking
@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// A video goes up from its file through the system's background session, and its message waits for it (#39).
@MainActor
@Suite(.serialized)
struct FeedbackVideoBackgroundTests {
    private func film() async throws -> URL { try await makeFilm() }

    private func eventually(_ condition: @MainActor () async -> Bool) async throws {
        for _ in 0 ..< 400 {
            if await condition() {
                return
            }
            try await Task.sleep(for: .milliseconds(10))
        }
        Issue.record("the condition never held")
    }

    /// A video goes up through the background session from its file, not in memory (#39), and its message waits in
    /// the outbox for it. The app is suspended and made again meanwhile; when the system says the upload is done,
    /// the message goes, once, naming the video.
    @Test func aVideoGoesUpInTheBackgroundAndItsMessageFollowsOnceAfterASuspension() async throws {
        let url = try await film()
        defer { try? FileManager.default.removeItem(at: url) }
        let folder = FileManager.default.temporaryDirectory.appending(path: "feedback-videos-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: folder) }
        var backoff = OutboxBackoff()
        backoff.base = .milliseconds(10)
        backoff.cap = .milliseconds(40)
        let place = FeedbackOutbox(file: folder.appending(path: "outbox.json"), backoff: backoff)
        let rest = DirectHTTP()
        let system = HeldUploads()
        let client = FeedbackClient(direct: FeedbackDirect(
            baseURL: URL(string: "https://worker.test")!, token: { _ in "fixture" }, http: rest, streams: rest, images: rest
        ))

        do {
            let model = FeedbackRequestsModel(client: client, defaults: nil, outbox: place, videoUploads: system)
            let route = model.compose(reusing: nil)
            model.drafts[route.box] = "Look at this"
            await model.attachments(for: route.box).add(video: url)
            await model.send(route)

            #expect(model.error == FeedbackRequestsModel.videoGoingUp, "\(model.error ?? "no words")")
            #expect(model.isSending(route.box) && model.draft(for: route.box).isEmpty)
        }
        #expect(system.held.count == 1, "the system holds the upload while the app is away")
        let put = try #require(system.held.first?.value)
        #expect(put.request.httpMethod == "PUT" && put.request.httpBody == nil, "the bytes go from the file")
        #expect(FileManager.default.fileExists(atPath: put.file.path))
        #expect(await rest.requests("POST", "/v2/feedback").isEmpty, "the message waits for its video")

        let again = FeedbackRequestsModel(client: client, defaults: nil, outbox: place, videoUploads: system)
        await system.completeAll(status: 200)
        for _ in 0 ..< 400 where await !again.outbox.isEmpty {
            try await Task.sleep(for: .milliseconds(10))
        }

        let messages = await rest.requests("POST", "/v2/feedback")
        try #require(messages.count == 1, "the message went once")
        let sent = try JSONValue.decode(#require(messages[0].httpBody))
        #expect(sent["videos"]?.array?.first?["uri"]?.string == "/v2/feedback/uploads/up_1")
        #expect(await rest.requests("PUT", "/v2/feedback/uploads/up_1").isEmpty, "no upload from memory")
        #expect(!FileManager.default.fileExists(atPath: put.file.path), "the uploaded file is gone")
        #expect(again.error == nil)
    }

    /// A video sent with no network waits in the outbox like any message (#61): nothing is asked of the Worker at
    /// send time. When the network is back, the upload ticket, the upload and the message each go once.
    @Test func aVideoSentOfflineWaitsAndItsTicketUploadAndMessageEachGoOnceWhenTheNetworkIsBack() async throws {
        let url = try await film()
        defer { try? FileManager.default.removeItem(at: url) }
        let folder = FileManager.default.temporaryDirectory.appending(path: "feedback-videos-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: folder) }
        var backoff = OutboxBackoff()
        backoff.base = .milliseconds(10)
        backoff.cap = .milliseconds(40)
        let place = FeedbackOutbox(file: folder.appending(path: "outbox.json"), backoff: backoff)
        let rest = DirectHTTP(fails: true)
        let system = HeldUploads()
        let model = FeedbackRequestsModel(client: FeedbackClient(direct: FeedbackDirect(
            baseURL: URL(string: "https://worker.test")!, token: { _ in "fixture" }, http: rest, streams: rest, images: rest
        )), defaults: nil, outbox: place, videoUploads: system)
        let route = model.compose(reusing: nil)
        model.drafts[route.box] = "Offline video"
        await model.attachments(for: route.box).add(video: url)

        await model.send(route)

        #expect(model.error == FeedbackRequestsModel.waitingToSend, "\(model.error ?? "no words")")
        #expect(model.isSending(route.box) && model.draft(for: route.box).isEmpty, "on its way, not back in the box")
        #expect(model.attachments(for: route.box).isEmpty, "the video is on its way with its message")
        #expect(await model.outbox.snapshot.count == 1, "the message is saved in the outbox")
        #expect(system.handOffs == 0, "nothing goes up without a ticket")

        await rest.setFails(false)
        try await eventually { system.handOffs == 1 }
        await system.completeAll(status: 200)
        try await eventually { await model.outbox.isEmpty }

        #expect(await rest.tickets == 1, "one ticket")
        #expect(system.handOffs == 1, "one upload")
        let messages = await rest.requests("POST", "/v2/feedback")
        try #require(messages.count == 1, "the message went once")
        let sent = try JSONValue.decode(#require(messages[0].httpBody))
        #expect(sent["videos"]?.array?.first?["uri"]?.string == "/v2/feedback/uploads/up_1", "it names the ticket's uri")
        try await eventually { !model.isSending(route.box) }
        #expect(model.error == nil)
    }
}

/// The system's background session as a test holds it: uploads wait, across models, until the test completes them.
final class HeldUploads: FeedbackVideoUploads, @unchecked Sendable {
    private let lock = NSLock()
    private var uploads: [String: (request: URLRequest, file: URL)] = [:]
    private var answered: FeedbackVideoUploads.Answered?

    private var count = 0

    var held: [String: (request: URLRequest, file: URL)] { lock.withLock { uploads } }
    /// How many uploads were started.
    var handOffs: Int { lock.withLock { count } }

    func handOff(id: String, request: URLRequest, fromFile file: URL) async -> Bool {
        lock.withLock {
            guard uploads[id] == nil else { return false }
            uploads[id] = (request, file)
            count += 1
            return true
        }
    }

    func ids() async -> Set<String> { lock.withLock { Set(uploads.keys) } }

    func cancel(id: String) async { _ = lock.withLock { uploads.removeValue(forKey: id) } }

    func answer(with answered: @escaping FeedbackVideoUploads.Answered) {
        lock.withLock { self.answered = answered }
    }

    func completeAll(status: Int) async {
        let (done, answered) = lock.withLock {
            defer { uploads = [:] }
            return (uploads, self.answered)
        }
        for (id, upload) in done {
            let response = HTTPURLResponse(url: upload.request.url!, statusCode: status, httpVersion: nil, headerFields: nil)
            await answered?(id, Data(), response)
        }
    }
}
