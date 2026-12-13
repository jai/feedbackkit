@testable import FeedbackKit
import Foundation
import Testing

/// Delete (#14) and the list kept on file for the next launch: a list read begun before a delete and answered after it
/// is written with the deleted chat left out, so a launch without network does not show it again.
@MainActor
struct FeedbackDeleteKeepTests {
    /// A Worker whose list still has every chat: the reads begun before it took the delete.
    private struct StaleList: FeedbackConnection {
        let list: FeedbackList

        func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
            let answer: any Encodable = path.contains("deleted=true") ? ["threads": [String]()] : list
            return try JSONDecoder().decode(Answer.self, from: JSONEncoder().encode(answer))
        }

        func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
            _ path: String, _ body: Body, as type: Answer.Type
        ) async throws -> Answer {
            throw URLError(.notConnectedToInternet)
        }

        func remove(_ path: String) async throws {}

        var removes: Bool { true }
    }

    private static let list = FeedbackList(
        threads: ["sesn_1", "sesn_2"].map {
            FeedbackThread(
                id: $0, title: "Chat \($0)", createdAt: "2026-11-05T09:00:00Z", thread: nil, agent: nil,
                shipped: nil, ended: false, initialMessage: nil, isCoordinator: false, area: nil
            )
        },
        builderOnline: true
    )

    @Test func aListReadFromBeforeTheDeleteIsKeptWithoutTheChat() async throws {
        let folder = FileManager.default.temporaryDirectory.appending(path: "feedback-delete-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: folder) }
        let keep = FeedbackKeep(file: folder.appending(path: "list.json"))
        let client = FeedbackClient(connection: StaleList(list: Self.list))
        let model = FeedbackRequestsModel(client: client, defaults: nil, keep: keep)
        await model.refresh()
        #expect((try? await model.delete("sesn_1").get()) != nil)

        await model.refresh()
        await model.keeping?.value

        #expect(model.list.threads.map(\.id) == ["sesn_2"])
        let relaunched = FeedbackRequestsModel(client: client, defaults: nil, keep: keep)
        #expect(relaunched.list.threads.map(\.id) == ["sesn_2"], "the next launch opens without the deleted chat")
    }
}
