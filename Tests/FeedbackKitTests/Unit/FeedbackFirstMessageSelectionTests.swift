@testable import FeedbackKit
import Foundation
import Observation
import Testing

/// jai/prhub#231: "Once the first message goes in, for some reason, the drawer kicks open, so I see the list of
/// feedback, and then it kicks me to a whole different feedback thread." The first message makes the new
/// conversation a thread before any list has it: while the list read after the send is on its way, or when that read
/// joined one begun before the Worker had the chat. The conversation must stay open, and the sidebar as it was.
@MainActor
struct FeedbackFirstMessageSelectionTests {
    typealias Policy = FeedbackSelectionPolicy

    /// The chat Jai was in before: the most recent one in the list.
    static let earlierOnly = #"{"threads": [{"id": "fb_earlier", "title": "Animation smoothness", "#
        + #""createdAt": "2027-01-02T08:00:00Z", "lastAgentAt": "2027-01-02T09:00:00Z"}], "builderOnline": true}"#
    static let bothListed = #"{"threads": [{"id": "fb_new", "title": "Feedback page jumps", "#
        + #""createdAt": "2027-01-02T10:00:00Z"}, {"id": "fb_earlier", "title": "Animation smoothness", "#
        + #""createdAt": "2027-01-02T08:00:00Z", "lastAgentAt": "2027-01-02T09:00:00Z"}], "builderOnline": true}"#

    @Test("jai/prhub#231: the first message keeps the new thread open and the drawer closed",
          arguments: firstMessageLayouts)
    func prhub231FirstMessageKeepsTheNewThreadOpen(layout: FirstMessageLayout) async throws {
        let worker = HeldListWorker(list: Self.earlierOnly)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: layout)
        let route = screen.compose()

        worker.hold()
        model.drafts[route.box] = "Feedback page jumps"
        let sending = Task { await model.send(route) }
        // The id swap: the conversation is fb_new now, and the list read after the send is still on its way.
        try await eventually { model.thread(for: route) == "fb_new" && worker.heldReads == 1 }
        await Task.yield()
        worker.release(answering: Self.bothListed)
        await sending.value
        screen.settle()

        screen.expectStayed(on: route)
        #expect(model.list.threads.contains { $0.id == "fb_new" })
        #expect(screen.outputs.contains { $0.persistChatID == "fb_new" }, "the new thread is the one to open next launch")
    }

    /// The read after the send joined one begun before the Worker had the chat: its answer lacks it. One more read,
    /// begun after, lists it; the conversation stays open throughout.
    @Test("jai/prhub#231: a list read begun before the chat existed does not close it", arguments: firstMessageLayouts)
    func prhub231StaleListReadKeepsTheNewThreadOpen(layout: FirstMessageLayout) async throws {
        let worker = HeldListWorker(list: Self.earlierOnly)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: layout)
        let route = screen.compose()

        worker.hold()
        let reading = Task { await model.refresh() }
        try await eventually { worker.heldReads == 1 }
        worker.lists(Self.bothListed)
        model.drafts[route.box] = "Feedback page jumps"
        let sending = Task { await model.send(route) }
        try await eventually { model.thread(for: route) == "fb_new" }
        await Task.yield()
        worker.release(answering: Self.earlierOnly)
        await reading.value
        await sending.value
        screen.settle()

        screen.expectStayed(on: route)
        #expect(worker.reads == 3, "the first read, the one joined, and one begun after the chat existed")
        #expect(model.list.threads.contains { $0.id == "fb_new" })
    }

    /// Bounded: a read begun after the chat was made answers without it, so the Worker does not list it (deleted
    /// elsewhere, or not kept). The selection is then not held on it: the wide layout moves on as for any chat gone.
    @Test("jai/prhub#231: a thread the Worker never lists is not held open")
    func prhub231UnlistedThreadIsNotHeldForever() async throws {
        let worker = HeldListWorker(list: Self.earlierOnly)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: firstMessageLayouts[3])
        let route = screen.compose()
        model.drafts[route.box] = "Feedback page jumps"
        await model.send(route)
        screen.settle()

        #expect(model.thread(for: route) == "fb_new")
        #expect(screen.state.selection == .thread("fb_earlier"), "a read begun after it answered without it")
        #expect(worker.reads == 2, "no read after the one that answered")
    }

    /// A create the Worker refuses makes no thread: nothing waits for a list, and the unsent conversation stays open
    /// with its words back, the sidebar as it was.
    @Test("jai/prhub#231: a failed create keeps the unsent conversation open and waits for nothing",
          arguments: firstMessageLayouts)
    func prhub231FailedCreateWaitsForNothing(layout: FirstMessageLayout) async throws {
        let worker = HeldListWorker(list: Self.earlierOnly, createStatus: 400)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: layout)
        let route = screen.compose()
        model.drafts[route.box] = "Feedback page jumps"
        await model.send(route)
        screen.settle()

        #expect(model.thread(for: route) == nil)
        #expect(model.error != nil)
        #expect(model.draft(for: route.box) == "Feedback page jumps")
        screen.expectStayed(on: route)
        #expect(worker.reads == 1, "a refused create reads no list")
    }
}

struct FirstMessageLayout: Sendable, CustomTestStringConvertible {
    let testDescription: String
    let sizeClass: FeedbackSelectionPolicy.LayoutClass
    /// How the split read when New was tapped, and how it reads once the sidebar is away: UIKit's `.secondaryOnly`
    /// reads as beside on an iPad whose split tiles (`SplitViewOverlayController.overlayMode`).
    let composedIn: FeedbackSelectionPolicy.SplitPresentation
    let reconciledIn: FeedbackSelectionPolicy.SplitPresentation
}

let firstMessageLayouts = [
    FirstMessageLayout(testDescription: "iPhone", sizeClass: .compact, composedIn: .beside, reconciledIn: .beside),
    FirstMessageLayout(testDescription: "iPad, sidebar over the chat", sizeClass: .regular, composedIn: .overlay,
                       reconciledIn: .overlay),
    FirstMessageLayout(testDescription: "iPad portrait, sidebar away then reads beside", sizeClass: .regular,
                       composedIn: .overlay, reconciledIn: .beside),
    FirstMessageLayout(testDescription: "Mac and wide iPad, sidebar beside", sizeClass: .regular,
                       composedIn: .beside, reconciledIn: .beside),
]

/// Applies `FeedbackSelectionPolicy` as `FeedbackRequestsView` does: New, then a reconcile on each change of the list
/// snapshot or of the thread the selection resolves to, and keeps every output.
@MainActor
final class SelectionDriver {
    typealias Policy = FeedbackSelectionPolicy
    let model: FeedbackRequestsModel
    let layout: FirstMessageLayout
    private(set) var state = Policy.State.initial
    private(set) var outputs: [Policy.Output] = []
    private var composed = Policy.State.initial
    private var presentation: Policy.SplitPresentation

    init(model: FeedbackRequestsModel, layout: FirstMessageLayout) {
        self.model = model
        self.layout = layout
        presentation = layout.composedIn
        apply(.reconcile)
        watch()
    }

    func compose() -> FeedbackRoute {
        let route = model.compose(reusing: state.selection)
        apply(.userCompose(route))
        composed = state
        // The sidebar went away: from now on the split reads as it does then.
        presentation = layout.reconciledIn
        // The view reads the thread the selection resolves to at each render: watch the new selection's too.
        watch()
        return route
    }

    /// One more reconcile, as a later change would run, once the sends and reads are done.
    func settle() { apply(.reconcile) }

    func expectStayed(on route: FeedbackRoute, sourceLocation: SourceLocation = #_sourceLocation) {
        let after = outputs.drop { $0.state != composed }
        #expect(!after.isEmpty, sourceLocation: sourceLocation)
        for output in after {
            #expect(output.state.selection == route,
                    "it jumped to \(String(describing: output.state.selection))", sourceLocation: sourceLocation)
            #expect(output.state.origin == .user, sourceLocation: sourceLocation)
            #expect(output.state.columnVisibility == composed.columnVisibility, "the drawer opened",
                    sourceLocation: sourceLocation)
            #expect(!output.shouldEnsureSidebarVisible, "the drawer opened", sourceLocation: sourceLocation)
        }
    }

    private func apply(_ action: Policy.Action) {
        let context = Policy.Context(
            sizeClass: layout.sizeClass, presentation: presentation, savedID: model.savedSelectedChatID,
            list: model.selectionListSnapshot, pinnedOpenChatID: nil,
            resolvedCurrentThreadID: state.selection.flatMap(model.thread(for:))
        )
        let output = Policy.reduce(state: state, context: context, action: action)
        if let id = output.persistChatID { model.persistSelectedChatID(id) }
        outputs.append(output)
        state = output.state
    }

    private func watch() {
        withObservationTracking {
            _ = model.selectionListSnapshot
            _ = state.selection.flatMap(model.thread(for:))
        } onChange: { [weak self] in
            Task { @MainActor in
                self?.apply(.reconcile)
                self?.watch()
            }
        }
    }
}

/// `GET /feedback` answers the list, or waits while held until released with an answer of its own. `POST /feedback`
/// makes fb_new, or is refused with `createStatus`.
final class HeldListWorker: @unchecked Sendable {
    static let newChat = #"{"id": "fb_new", "isWorking": true, "builderOnline": true, "messages": ["#
        + #"{"id": "e1", "role": "you", "text": "Feedback page jumps", "anchor": null}]}"#
    private let lock = NSLock()
    private var list: String
    private let createStatus: Int
    private var holds = false
    private var held: [CheckedContinuation<String, Never>] = []
    private var readCount = 0

    init(list: String, createStatus: Int = 200) {
        self.list = list
        self.createStatus = createStatus
    }

    var reads: Int { lock.withLock { readCount } }
    var heldReads: Int { lock.withLock { held.count } }
    func lists(_ list: String) { lock.withLock { self.list = list } }
    func hold() { lock.withLock { holds = true } }

    func release(answering answer: String) {
        let waiting = lock.withLock {
            holds = false
            defer { held = [] }
            return held
        }
        waiting.forEach { $0.resume(returning: answer) }
    }

    var client: FeedbackClient {
        FeedbackClient(connection: URLFeedbackConnection(
            baseURL: { URL(string: "https://worker.example.com")! }, bearer: { "token" },
            exchange: { try await self.answer($0) }
        ))
    }

    private func answer(_ request: URLRequest) async throws -> (Data, URLResponse) {
        let path = request.url?.path() ?? ""
        let body: String
        var status = 200
        if request.httpMethod ?? "GET" == "GET", path == "/feedback" {
            body = await withCheckedContinuation { waiting in
                let answer: String? = lock.withLock {
                    readCount += 1
                    guard !holds else {
                        held.append(waiting)
                        return nil
                    }
                    return list
                }
                if let answer { waiting.resume(returning: answer) }
            }
        } else if request.httpMethod == "POST", path == "/feedback", createStatus != 200 {
            status = createStatus
            body = #"{"error": "That feedback can't be sent."}"#
        } else {
            body = Self.newChat
        }
        let response = HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: nil, headerFields: nil)!
        return (Data(body.utf8), response)
    }
}

/// Waits, a little at a time, until `condition` holds.
@MainActor
func eventually(_ condition: () -> Bool, sourceLocation: SourceLocation = #_sourceLocation) async throws {
    for _ in 0 ..< 2000 where !condition() {
        try await Task.sleep(for: .milliseconds(1))
    }
    #expect(condition(), "timed out", sourceLocation: sourceLocation)
}
