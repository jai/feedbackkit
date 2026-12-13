@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

@MainActor
struct FeedbackArchiveTests {
    @Test func anArchivedChatLeavesTheListOnThisDeviceOnlyAndComesBack() async throws {
        let suite = "FeedbackRequestsModelTests.archive.\(UUID())"
        let defaults = try #require(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: defaults)
        await model.refresh()
        model.archive("sesn_1")
        #expect(model.visibleThreads.isEmpty)
        #expect(model.archivedThreads.map(\.id) == ["sesn_1"])
        #expect(worker.requests == ["GET /feedback"], "archive asks nothing of the Worker")

        let again = FeedbackRequestsModel(client: worker.client, defaults: defaults)
        await again.refresh()
        #expect(again.visibleThreads.isEmpty, "kept on this device")
        again.unarchive("sesn_1")
        #expect(again.visibleThreads.map(\.id) == ["sesn_1"])
        #expect(FeedbackRequestsModel(client: worker.client, defaults: defaults).archived.isEmpty)
    }

    /// Delete and Restore (#14) leave this device's Archive alone: a restored chat that was archived stays archived.
    @Test func deleteAndRestoreKeepTheChatArchivedOnThisDevice() async throws {
        let suite = "FeedbackRequestsModelTests.archive.delete.\(UUID())"
        let defaults = try #require(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: defaults)
        await model.refresh()
        model.archive("sesn_1")

        #expect((try? await model.delete("sesn_1").get()) != nil)
        #expect(model.archivedThreads.isEmpty, "a deleted chat is in no list, the archived one included")
        #expect(defaults.stringArray(forKey: FeedbackRequestsModel.archivedKey) == ["sesn_1"])

        #expect((try? await model.restore("sesn_1").get()) != nil)
        #expect(model.visibleThreads.isEmpty)
        #expect(model.archivedThreads.map(\.id) == ["sesn_1"])
        #expect(worker.requests.filter { $0.hasPrefix("DELETE") || $0.hasSuffix("/restore") }
            == ["DELETE /feedback/sesn_1", "POST /feedback/sesn_1/restore"])
    }
}
