@testable import FeedbackKit
import Foundation
import Observation
import Testing

/// jai/prhub#231: after starting a new feedback thread and sending the first message, the drawer opens and the view
/// switches to a different, existing feedback thread. The first message makes the new conversation a thread before any
/// list has it: the screen reconciles while the list read after the send is on its way, and that read may have joined
/// one begun before the Worker had the chat. The conversation must stay open, and the sidebar as it was.
@MainActor
struct FeedbackFirstMessageSelectionTests {
    typealias Policy = FeedbackSelectionPolicy

    /// The chat Jai was in before: the most recent one in the list.
    static let earlierOnly = #"{"threads": [{"id": "fb_earlier", "title": "Animation smoothness", "#
        + #""createdAt": "2027-01-02T08:00:00Z", "lastAgentAt": "2027-01-02T09:00:00Z"}], "builderOnline": true}"#
    static let bothListed = #"{"threads": [{"id": "fb_new", "title": "Feedback page jumps", "#
        + #""createdAt": "2027-01-02T10:00:00Z"}, {"id": "fb_earlier", "title": "Animation smoothness", "#
        + #""createdAt": "2027-01-02T08:00:00Z", "lastAgentAt": "2027-01-02T09:00:00Z"}], "builderOnline": true}"#

    struct Layout: Sendable, CustomTestStringConvertible {
        let testDescription: String
        let sizeClass: Policy.LayoutClass
        /// How the split read when New was tapped, and how it reads once the sidebar is away: UIKit's
        /// `.secondaryOnly` reads as beside on an iPad whose split tiles (`SplitViewOverlayController.overlayMode`).
        let composedIn: Policy.SplitPresentation
        let reconciledIn: Policy.SplitPresentation
    }

    nonisolated static let layouts = [
        Layout(testDescription: "iPhone", sizeClass: .compact, composedIn: .beside, reconciledIn: .beside),
        Layout(testDescription: "iPad, sidebar over the chat", sizeClass: .regular, composedIn: .overlay,
               reconciledIn: .overlay),
        Layout(testDescription: "iPad portrait, sidebar away then reads beside", sizeClass: .regular,
               composedIn: .overlay, reconciledIn: .beside),
        Layout(testDescription: "Mac and landscape iPad, sidebar beside", sizeClass: .regular,
               composedIn: .beside, reconciledIn: .beside),
    ]

    @Test("jai/prhub#231: the first message keeps the new thread open and the drawer closed", arguments: layouts)
    func prhub231FirstMessageKeepsTheNewThreadOpen(layout: Layout) async throws {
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
        screen.settle()
        screen.expectStayed(on: route)

        worker.release(answering: Self.bothListed)
        await sending.value
        screen.settle()
        screen.expectStayed(on: route)
        #expect(model.list.threads.contains { $0.id == "fb_new" })
        #expect(worker.reads == 2, "one read after the send, begun after the Worker had the chat")
        #expect(screen.outputs.contains { $0.persistChatID == "fb_new" }, "it is the chat to open next launch")
    }

    /// The read after the send joined one begun before the Worker had the chat: its answer lacks it. One more read,
    /// begun after, lists it; the conversation stays open throughout.
    @Test("jai/prhub#231: a list read begun before the chat existed does not close it", arguments: layouts)
    func prhub231StaleListReadKeepsTheNewThreadOpen(layout: Layout) async throws {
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
        screen.settle()
        screen.expectStayed(on: route)

        worker.release(answering: Self.earlierOnly)
        await reading.value
        await sending.value
        screen.settle()
        screen.expectStayed(on: route)
        #expect(worker.reads == 3, "the first read, the one joined, and one begun after the chat existed")
        #expect(model.list.threads.contains { $0.id == "fb_new" })
    }

    /// The read after the send fails: it says nothing of the chat, so the conversation stays open and one more read
    /// follows, which lists it.
    @Test("jai/prhub#231: a failed list read after the send does not close it", arguments: layouts)
    func prhub231FailedListReadKeepsTheNewThreadOpen(layout: Layout) async throws {
        let worker = HeldListWorker(list: Self.earlierOnly)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: layout)
        let route = screen.compose()

        worker.failReads(1)
        worker.hold()
        model.drafts[route.box] = "Feedback page jumps"
        let sending = Task { await model.send(route) }
        // The first read after the send has failed; the second waits.
        try await eventually { worker.reads == 3 && worker.heldReads == 1 }
        screen.settle()
        screen.expectStayed(on: route)

        worker.release(answering: Self.bothListed)
        await sending.value
        screen.settle()
        screen.expectStayed(on: route)
        #expect(worker.reads == 3, "the first read, the failed one, and one more")
        #expect(model.list.threads.contains { $0.id == "fb_new" })
    }

    /// Archived here while still unlisted: the person put it away, so the wide layout moves on as for any archived chat.
    @Test("jai/prhub#231: a new thread archived before it is listed is not held open")
    func prhub231ArchivedUnlistedThreadIsNotHeld() async throws {
        let worker = HeldListWorker(list: Self.earlierOnly)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: Self.layouts[3])
        let route = screen.compose()

        worker.hold()
        model.drafts[route.box] = "Feedback page jumps"
        let sending = Task { await model.send(route) }
        try await eventually { model.thread(for: route) == "fb_new" && worker.heldReads == 1 }
        screen.settle()
        screen.expectStayed(on: route)

        model.archive("fb_new")
        screen.settle()
        #expect(screen.state.selection == .thread("fb_earlier"))
        worker.release(answering: Self.bothListed)
        await sending.value
    }

    /// Bounded: a read begun after the chat was made answers without it, so the Worker does not list it (deleted
    /// elsewhere, or not kept). The selection is then not held on it: the wide layout moves on as for any chat gone.
    @Test("jai/prhub#231: a thread the Worker never lists is not held open")
    func prhub231UnlistedThreadIsNotHeldForever() async throws {
        let worker = HeldListWorker(list: Self.earlierOnly)
        let model = FeedbackRequestsModel(client: worker.client, defaults: nil)
        await model.refresh()
        let screen = SelectionDriver(model: model, layout: Self.layouts[3])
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
    @Test("jai/prhub#231: a failed create keeps the unsent conversation open and waits for nothing", arguments: layouts)
    func prhub231FailedCreateWaitsForNothing(layout: Layout) async throws {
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

/// Applies `FeedbackSelectionPolicy` as `FeedbackRequestsView` does: New, then a reconcile on each change of the list
/// snapshot or of the thread the selection resolves to, and keeps every output. `settle()` reconciles at once.
@MainActor
private final class SelectionDriver {
    typealias Policy = FeedbackSelectionPolicy
    let model: FeedbackRequestsModel
    let layout: FeedbackFirstMessageSelectionTests.Layout
    private(set) var state = Policy.State.initial
    private(set) var outputs: [Policy.Output] = []
    private var composed = Policy.State.initial
    private var presentation: Policy.SplitPresentation

    init(model: FeedbackRequestsModel, layout: FeedbackFirstMessageSelectionTests.Layout) {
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

    func settle() { apply(.reconcile) }

    func expectStayed(on route: FeedbackRoute, sourceLocation: SourceLocation = #_sourceLocation) {
        let after = outputs.drop { $0.state != composed }
        #expect(after.count > 1, "nothing reconciled after New", sourceLocation: sourceLocation)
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

/// `GET /feedback` answers the list, fails while failures are left, or waits while held until released with an answer
/// of its own. `POST /feedback` makes fb_new, or is refused with `createStatus`.
private final class HeldListWorker: @unchecked Sendable {
    static let newChat = #"{"id": "fb_new", "isWorking": true, "builderOnline": true, "messages": ["#
        + #"{"id": "e1", "role": "you", "text": "Feedback page jumps", "anchor": null}]}"#
    private let lock = NSLock()
    private var list: String
    private let createStatus: Int
    private var holds = false
    private var failures = 0
    private var held: [CheckedContinuation<String?, Never>] = []
    private var readCount = 0

    init(list: String, createStatus: Int = 200) {
        self.list = list
        self.createStatus = createStatus
    }

    var reads: Int { lock.withLock { readCount } }
    var heldReads: Int { lock.withLock { held.count } }
    func lists(_ list: String) { lock.withLock { self.list = list } }
    func hold() { lock.withLock { holds = true } }
    func failReads(_ count: Int) { lock.withLock { failures = count } }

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
            let answer: String? = await withCheckedContinuation { waiting in
                let now: String?? = lock.withLock {
                    readCount += 1
                    if failures > 0 {
                        failures -= 1
                        return .some(nil)
                    }
                    guard !holds else {
                        held.append(waiting)
                        return nil
                    }
                    return .some(list)
                }
                if let now { waiting.resume(returning: now) }
            }
            if let answer {
                body = answer
            } else {
                status = 500
                body = #"{"error": "Not found"}"#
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
private func eventually(_ condition: () -> Bool, sourceLocation: SourceLocation = #_sourceLocation) async throws {
    for _ in 0 ..< 2000 where !condition() {
        try await Task.sleep(for: .milliseconds(1))
    }
    #expect(condition(), "timed out", sourceLocation: sourceLocation)
}
