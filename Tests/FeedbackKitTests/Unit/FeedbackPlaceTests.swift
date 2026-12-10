@testable import FeedbackKit
import FeedbackKitTestSupport
import SwiftUI
import Testing

/// A host keeps where the person is in Feedback (`FeedbackRequestsView.place(_:)`): the one copy of it.
@MainActor
struct FeedbackPlaceTests {
    @MainActor
    private final class Host {
        var place: FeedbackPlace
        var writes = 0

        init(_ place: FeedbackPlace = .list) {
            self.place = place
        }

        func view(_ model: FeedbackRequestsModel) -> FeedbackRequestsView {
            FeedbackRequestsView(model: model).place(Binding(get: { self.place }, set: {
                self.place = $0
                self.writes += 1
            }))
        }
    }

    private func loadedModel() async -> FeedbackRequestsModel {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        await model.refresh()
        return model
    }

    /// A host's own route holds any selection and gives back the same one.
    @Test func aSelectionIsItsKindAndBack() {
        let draft = UUID()
        let selections: [FeedbackSelection] = [.coordinator, .thread("a"), .new(draft)]
        #expect(selections.map(\.kind) == [.coordinator, .thread(id: "a"), .new(draft)])
        #expect(selections.map(\.kind).map(FeedbackSelection.init) == selections)
    }

    @Test func aPlaceSaysWhoOpenedItsConversation() {
        #expect(FeedbackPlace.list.origin == .none)
        #expect(FeedbackPlace(selection: nil, isAutomatic: true) == .list, "nobody opened nothing")
        #expect(FeedbackPlace(selection: .thread("a")).origin == .user)
        #expect(FeedbackPlace(selection: .thread("a"), isAutomatic: true).origin == .automatic)
        for origin in [FeedbackSelectionPolicy.SelectionOrigin.automatic, .user] {
            let state = FeedbackSelectionPolicy.State(
                selection: .thread("a"), origin: origin, columnVisibility: .all, autoCollapsedOverlay: false
            )
            #expect(FeedbackPlace(state).origin == origin)
        }
    }

    @Test func openingAConversationWritesTheHostsPlaceOnce() async {
        let host = Host()
        let view = await host.view(loadedModel())
        view.applySelection(.userSelect(.thread("sesn_1")))
        #expect(host.place == FeedbackPlace(selection: .thread("sesn_1")))
        view.applySelection(.userSelect(.thread("sesn_1")))
        #expect(host.writes == 1)
    }

    @Test func aWideLayoutAtTheListFillsItsDetailAndSaysSo() async {
        let host = Host()
        let view = await host.view(loadedModel())
        view.applySelection(.reconcile)
        #expect(host.place == FeedbackPlace(selection: .thread("sesn_1"), isAutomatic: true))
    }

    @Test func aViewMadeAgainIsWhereTheHostSays() async {
        let model = await loadedModel()
        let draft = model.composeFeedback(reusing: nil)
        let host = Host(FeedbackPlace(selection: draft))
        #expect(host.view(model).selection == draft.route)
        host.view(model).applySelection(.reconcile)
        #expect(host.place.selection == draft, "a new conversation is not replaced by the list's read")
        #expect(host.writes == 0)
    }

    @Test func foldingKeepsWhatThePersonOpenedAndNotWhatFeedbackKitPicked() async {
        let model = await loadedModel()
        for isAutomatic in [true, false] {
            let host = Host(FeedbackPlace(selection: .thread("sesn_1"), isAutomatic: isAutomatic))
            host.view(model).applySelection(.sizeClassChanged(from: .regular, target: .compact))
            #expect((host.place == .list) == isAutomatic)
        }
    }
}
