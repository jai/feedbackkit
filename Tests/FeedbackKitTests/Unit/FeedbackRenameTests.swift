@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Rename… (docs/worker.md#titles): the sender's own name for a chat, sent as `PATCH /feedback/{id} {title}` and shown
/// on its row once the Worker keeps it. No agent's title replaces it there.
@MainActor
struct FeedbackRenameTests {
    /// A host's connection from before Rename: it reads and sends, and has no PATCH.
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

    @Test func renameSendsThePatchAndTheRowShowsTheNewName() async throws {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let result = await model.rename("sesn_1", to: "  Sync   button ")
        #expect((try? result.get()) != nil)
        #expect(worker.requests.contains("PATCH /feedback/sesn_1"))
        #expect(model.list.threads.first?.title == "Sync button")
    }

    @Test func theSameNameOrNoWordOrTooLongSendsNothing() async {
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        #expect((try? await model.rename("sesn_1", to: "Bigger clock").get()) != nil)
        for bad in ["   ", String(repeating: "x", count: FeedbackClient.titleLimit + 1)] {
            if case .success = await model.rename("sesn_1", to: bad) {
                Issue.record("\(bad.count) characters were taken")
            }
        }
        if case .success = await model.rename("nope", to: "Name") {
            Issue.record("a chat not on the list was renamed")
        }
        #expect(!worker.requests.contains { $0.hasPrefix("PATCH") })
        #expect(model.list.threads.first?.title == "Bigger clock")
    }

    @Test func aConnectionWithoutPatchRefusesAndTheNameStays() async {
        await #expect(throws: FeedbackRefusal.self) {
            try await FeedbackClient(connection: OlderConnection()).rename("sesn_1", to: "Name")
        }
    }

    @Test func theNameIsOneLineOfAtMost140Characters() {
        #expect(FeedbackClient.renameTitle("a\n b\tc") == "a b c")
        #expect(FeedbackClient.renameTitle(String(repeating: "x", count: 140))?.count == 140)
        #expect(FeedbackClient.renameTitle(String(repeating: "x", count: 141)) == nil)
        #expect(FeedbackClient.renameTitle(" \n ") == nil)
    }
}
