import DurableNetworking
@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

@MainActor
struct FeedbackSendFailureTests {
    @Test(arguments: [413, 503])
    func aDirectSendShowsTheHTTPStatus(status: Int) async {
        let transport = FailedSend(outcome: .success(status))
        let model = model(transport)
        let route = model.compose(reusing: nil)
        model.drafts[route.box] = "Private feedback"

        await model.send(route)

        if status == 503 {
            #expect(model.error == "The feedback server returned HTTP 503. Feedback is queued and will retry automatically.")
            #expect(model.isSending(route.box))
        } else {
            #expect(model.error == "The feedback server returned HTTP 413.")
            #expect(model.draft(for: route.box) == "Private feedback")
        }
    }

    @Test(arguments: [
        (URLError.Code.notConnectedToInternet, "You’re offline."),
        (.timedOut, "The feedback request timed out."),
        (.secureConnectionFailed, "A network error interrupted the feedback request."),
    ])
    func aDirectSendShowsTheNetworkFailureClass(code: URLError.Code, reason: String) async {
        let error = URLError(code, userInfo: [NSLocalizedDescriptionKey: "Private feedback with fixture-token"])
        let model = model(FailedSend(outcome: .failure(error)))
        let route = FeedbackRoute.thread("feedback-thread")
        model.drafts[route.box] = "Private feedback"

        await model.send(route)

        #expect(model.error == "\(reason) Feedback is queued and will retry automatically.")
        #expect(model.isSending(route.box))
    }

    @Test(arguments: [
        ("A video on this message has not been uploaded.", "A video on this message has not been uploaded."),
        ("Private feedback with fixture-token", "The feedback server returned HTTP 400."),
    ])
    func aWorkerRefusalShowsOnlyRecognizedSafeText(message: String, expected: String) async {
        let connection = URLFeedbackConnection(baseURL: { URL(string: "https://worker.test")! }, bearer: { "fixture-token" }) {
            request in
            let response = HTTPURLResponse(url: request.url!, statusCode: 400, httpVersion: nil, headerFields: nil)!
            return (try JSONEncoder().encode(["error": message]), response)
        }
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: connection), defaults: nil)
        let route = model.compose(reusing: nil)
        model.drafts[route.box] = "Private feedback"

        await model.send(route)

        #expect(model.error == expected)
    }

    @Test func anErrorBeforeQueuingUsesTheSameSafeReason() {
        let model = model(FailedSend(outcome: .success(500)))
        let underlying = [NSLocalizedDescriptionKey: "Private feedback with fixture-token"]
        #expect(model.sendProblem(URLError(.timedOut, userInfo: underlying)) == "The feedback request timed out.")
        #expect(model.sendProblem(FeedbackRefusal(status: 401, message: "Private feedback with fixture-token"))
            == "The feedback server returned HTTP 401.")
    }

    private func model(_ transport: FailedSend) -> FeedbackRequestsModel {
        FeedbackRequestsModel(client: FeedbackClient(direct: FeedbackDirect(
            baseURL: URL(string: "https://worker.test")!,
            token: { _ in "fixture-token" },
            http: transport,
            streams: DirectHTTP()
        )), defaults: nil)
    }

    private struct FailedSend: HTTPTransport {
        let outcome: Result<Int, URLError>

        func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
            let status = try outcome.get()
            let response = HTTPURLResponse(
                url: request.url!, statusCode: status, httpVersion: nil, headerFields: nil
            )!
            return (Data(#"{"error":"Private feedback with fixture-token"}"#.utf8), response)
        }
    }
}
