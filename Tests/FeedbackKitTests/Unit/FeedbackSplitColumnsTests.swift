@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import SwiftUI
import Testing

/// Verifies `FeedbackSelection`, `FeedbackListColumn`, and `FeedbackDetailColumn` behavior for hosts embedding
/// Feedback inside a multi-column split view without nested sidebars or duplicate search fields.
@MainActor
struct FeedbackSplitColumnsTests {
    @Test func selectionFactoriesAndDraftReuse() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)

        let firstDraft = model.composeFeedback(reusing: nil)
        #expect(firstDraft.isNewDraft)
        #expect(!firstDraft.isCoordinator)
        #expect(firstDraft.threadID(in: model) == nil)

        // Calling compose again while the current draft is still unsent reuses the same draft selection.
        let reusedDraft = model.composeFeedback(reusing: firstDraft)
        #expect(reusedDraft == firstDraft)

        // Composing while viewing an existing thread or the Coordinator starts a fresh draft.
        let existing = FeedbackSelection.thread("fb_existing")
        #expect(!existing.isNewDraft)
        #expect(existing.threadID(in: model) == "fb_existing")
        let freshDraft = model.composeFeedback(reusing: existing)
        #expect(freshDraft.isNewDraft)
        #expect(freshDraft != firstDraft)

        #expect(FeedbackSelection.coordinator.isCoordinator)
        #expect(!FeedbackSelection.coordinator.isNewDraft)
    }

    @Test func openRequestResolvesSelectionAcrossThreadsAndCoordinator() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [
                FeedbackThread(
                    id: "fb_coord",
                    title: "Coordinator",
                    createdAt: "2026-12-07T09:00:00Z",
                    thread: nil,
                    agent: nil,
                    shipped: nil,
                    ended: false,
                    initialMessage: nil,
                    isCoordinator: true,
                    area: nil
                ),
                FeedbackThread(
                    id: "fb_item",
                    title: "Improve keyboard navigation",
                    createdAt: "2026-12-07T09:05:00Z",
                    thread: nil,
                    agent: nil,
                    shipped: nil,
                    ended: false,
                    initialMessage: "Add arrows to step through items.",
                    isCoordinator: false,
                    area: "Navigation"
                ),
            ],
            builderOnline: true
        )

        let itemRequest = FeedbackOpenRequest(chat: "fb_item")
        #expect(model.selection(for: itemRequest, keeping: nil) == .thread("fb_item"))

        let coordRequest = FeedbackOpenRequest(chat: "fb_coord")
        #expect(model.selection(for: coordRequest, keeping: nil) == .coordinator)
    }

    @Test func splitColumnModifiersComposeCleanly() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        var selection: FeedbackSelection? = .thread("fb_item")
        var hostQuery = "navigation"

        let selectionBinding = Binding(
            get: { selection },
            set: { selection = $0 }
        )
        let queryBinding = Binding(
            get: { hostQuery },
            set: { hostQuery = $0 }
        )

        _ = FeedbackListColumn(model: model, selection: selectionBinding)
            .threadRows(label: { _ in nil }, actions: { _ in ChatThreadActions() })
            .modelOptions(FeedbackModelOption.defaultOptions, default: .auto)
            .search(.external(queryBinding))
            .showsComposeButton(false)
            .opening(FeedbackOpenRequest(chat: "fb_item"))

        _ = FeedbackDetailColumn(model: model, selection: selection) { _ in nil }
            .liveControls(identifiers: FeedbackLiveIdentifiers())
            .showsBuilderOfflineBanner(false)

        #expect(selection == .thread("fb_item"))
        #expect(hostQuery == "navigation")
    }
}
