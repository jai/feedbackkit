import DurableNetworking
@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// jai/prhub#231 with a video, as Jai sent it: straight to the Worker, the video goes up first, then the first message
/// makes the thread while the list read after it is still on its way. The new conversation stays open, the drawer
/// closed; once the list has the chat it stays so.
@MainActor
@Suite(.serialized)
struct FeedbackFirstVideoSelectionTests {
    typealias Policy = FeedbackSelectionPolicy

    static let earlierOnly = #"{"threads":[{"id":"fb_earlier","title":"Animation smoothness","#
        + #""createdAt":"2027-01-02T08:00:00Z","lastAgentAt":"2027-01-02T09:00:00Z"}],"builderOnline":true}"#
    static let bothListed = #"{"threads":[{"id":"fb_new","title":"Feedback page jumps","#
        + #""createdAt":"2027-01-02T10:00:00Z"},{"id":"fb_earlier","title":"Animation smoothness","#
        + #""createdAt":"2027-01-02T08:00:00Z","lastAgentAt":"2027-01-02T09:00:00Z"}],"builderOnline":true}"#
    static let newChat = #"{"id":"fb_new","messages":[],"isWorking":true,"builderOnline":true}"#

    @Test("jai/prhub#231: a first message with a video keeps the new thread open and the drawer closed",
          arguments: [
              (Policy.LayoutClass.compact, Policy.SplitPresentation.beside, Policy.SplitPresentation.beside),
              (.regular, .overlay, .overlay),
              (.regular, .overlay, .beside),
              (.regular, .beside, .beside),
          ])
    func prhub231FirstVideoMessageKeepsTheNewThreadOpen(
        sizeClass: Policy.LayoutClass, composedIn: Policy.SplitPresentation, reconciledIn: Policy.SplitPresentation
    ) async throws {
        let url = try await makeFilm()
        defer { try? FileManager.default.removeItem(at: url) }
        let rest = DirectHTTP(list: Self.earlierOnly, chat: Self.newChat)
        let lists = HeldDirectList(rest)
        let model = FeedbackRequestsModel(client: FeedbackClient(direct: FeedbackDirect(
            baseURL: URL(string: "https://worker.test")!, token: { _ in "fixture" }, http: lists, streams: rest,
            images: rest
        )), defaults: nil)
        await model.refresh()
        let route = model.compose(reusing: nil)
        let composed = Self.reduce(.initial, model, sizeClass, composedIn, .userCompose(route)).state
        await model.attachments(for: route.box).add(video: url)
        model.drafts[route.box] = "Feedback page jumps"

        await lists.hold()
        let sending = Task { await model.send(route) }
        try await eventually { await lists.heldReads == 1 }
        #expect(await rest.requests("POST", "/v2/feedback/uploads").count == 1, "the video went up first")
        #expect(model.thread(for: route) == "fb_new")
        // What the screen reconciles while the list read after the send is on its way.
        let meanwhile = Self.reduce(composed, model, sizeClass, reconciledIn, .reconcile)
        #expect(meanwhile.state.selection == route, "it jumped to \(String(describing: meanwhile.state.selection))")
        #expect(meanwhile.state.columnVisibility == composed.columnVisibility, "the drawer opened")
        #expect(!meanwhile.shouldEnsureSidebarVisible, "the drawer opened")

        await lists.release(answering: Self.bothListed)
        await sending.value
        #expect(model.error == nil)
        let listed = Self.reduce(meanwhile.state, model, sizeClass, reconciledIn, .reconcile)
        #expect(listed.state.selection == route)
        #expect(listed.state.columnVisibility == composed.columnVisibility)
        #expect(!listed.shouldEnsureSidebarVisible)
    }

    private func eventually(_ condition: @MainActor () async -> Bool) async throws {
        for _ in 0 ..< 2000 {
            if await condition() { return }
            try await Task.sleep(for: .milliseconds(5))
        }
        Issue.record("timed out")
    }

    static func reduce(
        _ state: Policy.State, _ model: FeedbackRequestsModel, _ sizeClass: Policy.LayoutClass,
        _ presentation: Policy.SplitPresentation, _ action: Policy.Action
    ) -> Policy.Output {
        // As FeedbackRequestsView.applySelection builds it.
        let context = Policy.Context(
            sizeClass: sizeClass, presentation: presentation, savedID: model.savedSelectedChatID,
            list: model.selectionListSnapshot, resolvedCurrentThreadID: state.selection.flatMap(model.thread(for:))
        )
        return Policy.reduce(state: state, context: context, action: action)
    }
}

/// `GET /v2/feedback` waits while held until released with an answer; everything else goes to `DirectHTTP`.
private actor HeldDirectList: HTTPTransport {
    private let rest: DirectHTTP
    private var holds = false
    private var held: [CheckedContinuation<String, Never>] = []

    init(_ rest: DirectHTTP) { self.rest = rest }

    var heldReads: Int { held.count }
    func hold() { holds = true }

    func release(answering answer: String) {
        holds = false
        held.forEach { $0.resume(returning: answer) }
        held = []
    }

    func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        guard holds, request.url!.path == "/v2/feedback", request.httpMethod != "POST" else {
            return try await rest.send(request)
        }
        let answer = await withCheckedContinuation { held.append($0) }
        return (Data(answer.utf8), HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    }
}
