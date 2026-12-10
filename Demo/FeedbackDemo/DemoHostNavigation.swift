import FeedbackKit
import SwiftUI

/// `-DemoHostNavigation`: an app that keeps every tab's navigation itself (`FeedbackRequestsView.place(_:)`), so
/// Feedback keeps its conversation under another tab, and a tap on its tab while it shows goes back to its list. Home
/// has the two changes an app can make under an open conversation: the views made again, and another connection.
struct DemoHostNavigation: View {
    static var isRequested: Bool { ProcessInfo.processInfo.arguments.contains("-DemoHostNavigation") }

    enum Section: Hashable {
        case home
        case feedback
    }

    @Bindable var demo: DemoState
    @State private var selected = Section.feedback
    @State private var place = FeedbackPlace.list
    @State private var made = 0
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var sizeClass
    #endif

    private var isNarrow: Bool {
        #if os(iOS)
        sizeClass != .regular
        #else
        false
        #endif
    }

    var body: some View {
        TabView(selection: Binding(get: { selected }, set: pick)) {
            Tab("Home", systemImage: "house", value: Section.home) {
                VStack(spacing: 16) {
                    Button("Make Feedback's views again") { made += 1 }
                        .accessibilityIdentifier("demo-remake")
                    Button("Change the connection") { demo.model.connect(FeedbackClient(connection: DemoWorker(role: demo.role))) }
                        .accessibilityIdentifier("demo-reconnect")
                }
            }
            Tab("Feedback", systemImage: "bubble.left.and.bubble.right", value: Section.feedback) {
                feedback.id(made)
            }
        }
    }

    @ViewBuilder private var feedback: some View {
        if isNarrow {
            NavigationStack(path: path) {
                FeedbackRequestsView(model: demo.model)
                    .place($place)
                    .navigationDestination(for: FeedbackSelection.self) {
                        FeedbackDetailColumn(model: demo.model, selection: $0)
                    }
            }
        } else {
            FeedbackRequestsView(model: demo.model).place($place)
        }
    }

    /// The place as the host's stack needs it.
    private var path: Binding<[FeedbackSelection]> {
        Binding(
            get: { place.selection.map { [$0] } ?? [] },
            set: { place = FeedbackPlace(selection: $0.last) }
        )
    }

    private func pick(_ section: Section) {
        if section == selected, section == .feedback, isNarrow {
            place = .list
        }
        selected = section
    }
}
