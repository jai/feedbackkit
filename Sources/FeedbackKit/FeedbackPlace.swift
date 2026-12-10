import SwiftUI

/// Where the person is in Feedback: at the list, or in a conversation. A host that keeps its tabs' navigation in one
/// place keeps this there too (`FeedbackRequestsView.place(_:)`), so nothing is lost when a view is made again.
public struct FeedbackPlace: Hashable, Sendable {
    /// The open conversation; nil at the list.
    public var selection: FeedbackSelection?
    /// FeedbackKit picked the conversation to fill a wide layout's detail. A narrow layout then starts at the list.
    public var isAutomatic: Bool

    /// The list, with nothing open.
    public static let list = FeedbackPlace(selection: nil)

    public init(selection: FeedbackSelection?, isAutomatic: Bool = false) {
        self.selection = selection
        self.isAutomatic = selection != nil && isAutomatic
    }

    init(_ state: FeedbackSelectionPolicy.State) {
        self.init(
            selection: state.selection.map(FeedbackSelection.init(route:)), isAutomatic: state.origin == .automatic
        )
    }

    var origin: FeedbackSelectionPolicy.SelectionOrigin {
        if selection == nil {
            return .none
        }
        return isAutomatic ? .automatic : .user
    }
}

extension FeedbackRequestsView {
    /// The host keeps where the person is. The wide layout is the same split view. The narrow one is the list alone,
    /// with no navigation stack of its own: the host's stack pushes `FeedbackDetailColumn` while `place` has a
    /// selection, and sets `place` to `.list` when the conversation is popped.
    ///
    ///     NavigationStack(path: $path) {
    ///         FeedbackRequestsView(model: feedback).place($place)
    ///             .navigationDestination(for: FeedbackSelection.self) {
    ///                 FeedbackDetailColumn(model: feedback, selection: $0)
    ///             }
    ///     }
    public func place(_ place: Binding<FeedbackPlace>) -> Self {
        var view = self
        view.hostPlace = place
        return view
    }

    /// Selection and column state, changed only by `FeedbackSelectionPolicy`. With a host's place the selection is read
    /// from it and written to it, so there is one copy of it.
    var selectionState: FeedbackSelectionPolicy.State {
        get {
            guard let place = hostPlace?.wrappedValue else {
                return ownSelectionState
            }
            var state = ownSelectionState
            state.selection = place.selection?.route
            state.origin = place.origin
            return state
        }
        nonmutating set {
            ownSelectionState = newValue
            let place = FeedbackPlace(newValue)
            if let hostPlace, hostPlace.wrappedValue != place {
                hostPlace.wrappedValue = place
            }
        }
    }

    /// The narrow layout shows a conversation over the list.
    var isConversationPushed: Bool {
        hostPlace == nil ? !path.isEmpty : layoutClass == .compact && selection != nil
    }
}
