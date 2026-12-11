@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Synchronization
import Testing

/// Unsent words outlive the launch (#38): a chat's and the Coordinator's come back with the next model; a new
/// request's, whose conversation does not outlive the launch, do not.
@MainActor
struct FeedbackDraftStoreTests {
    @Test func aChatsAndTheCoordinatorsDraftsComeBackAtTheNextLaunch() {
        let kept = Mutex<[String: String]>([:])
        let store = FeedbackDraftStore(load: { kept.withLock { $0 } }, save: { next in kept.withLock { $0 = next } })
        let worker = FeedbackHTTP()
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil, draftStore: store)
        let fresh = model.compose(reusing: nil)

        model.drafts[FeedbackRoute.thread("sesn_1").box] = "Bigger clock"
        model.drafts[FeedbackRoute.coordinator.box] = "Status?"
        model.drafts[fresh.box] = "A new idea"

        let relaunched = FeedbackRequestsModel(client: worker.client, defaults: nil, draftStore: store)
        #expect(relaunched.draft(for: "sesn_1") == "Bigger clock")
        #expect(relaunched.draft(for: FeedbackRoute.coordinator.box) == "Status?")
        #expect(relaunched.drafts.count == 2, "a new request's draft is not kept")

        relaunched.drafts["sesn_1"] = nil
        #expect(kept.withLock { $0 } == [FeedbackRoute.coordinator.box: "Status?"], "a draft sent or cleared goes")
    }
}
