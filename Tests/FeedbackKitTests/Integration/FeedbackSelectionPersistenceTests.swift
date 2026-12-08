@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies `UserDefaults`-backed per-app scoping and relaunch persistence for the last selected feedback chat.
@MainActor
struct FeedbackSelectionPersistenceTests {
    @Test func persistedSelectionIsScopedPerAppKeyInSharedUserDefaults() throws {
        let suiteName = "feedbackkit.selection.test.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let firstApp = FeedbackRequestsModel(
            client: FeedbackHTTP().client, defaults: defaults, appKey: "com.example.app-alpha"
        )
        let secondApp = FeedbackRequestsModel(
            client: FeedbackHTTP().client, defaults: defaults, appKey: "com.example.app-beta"
        )

        #expect(firstApp.savedSelectedChatID == nil)
        #expect(secondApp.savedSelectedChatID == nil)

        firstApp.persistSelectedChatID("chat_alpha_1")
        secondApp.persistSelectedChatID("chat_beta_2")

        // Relaunched models with the same per-app scopes restore only their own selection.
        let relaunchedFirst = FeedbackRequestsModel(
            client: FeedbackHTTP().client, defaults: defaults, appKey: "com.example.app-alpha"
        )
        let relaunchedSecond = FeedbackRequestsModel(
            client: FeedbackHTTP().client, defaults: defaults, appKey: "com.example.app-beta"
        )
        #expect(relaunchedFirst.savedSelectedChatID == "chat_alpha_1")
        #expect(relaunchedSecond.savedSelectedChatID == "chat_beta_2")

        relaunchedFirst.clearSavedSelection()
        #expect(relaunchedFirst.savedSelectedChatID == nil)
        #expect(relaunchedSecond.savedSelectedChatID == "chat_beta_2")
    }
}
