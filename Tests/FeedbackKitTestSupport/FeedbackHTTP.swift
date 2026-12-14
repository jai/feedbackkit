import DurableNetworking
import FeedbackKit
import Foundation

public final class FeedbackHTTP: @unchecked Sendable {
    private let lock = NSLock()
    private var seen: [String] = []
    private var list: String?
    private var listStatus = 200
    private var chats: [String]
    /// The chats deleted and not restored, newest first: out of `GET /feedback`, in `GET /feedback?deleted=true`.
    private var deleted: [(id: String, title: String)] = []
    private var deleteStatus = 200
    private var restoreStatus = 200
    private let canPurge: Bool?
    private var purged: Set<String> = []
    public var requests: [String] { lock.withLock { seen } }

    public func answer(_ request: URLRequest) -> (Data, URLResponse) {
        let path = request.url?.path() ?? ""
        let route = "\(request.httpMethod ?? "GET") \(path)" + (request.url?.query().map { "?\($0)" } ?? "")
        let (body, status): (String, Int) = lock.withLock {
            seen.append(route)
            if route == "GET /feedback" {
                return (withoutDeleted(list ?? Self.oneRow), listStatus)
            }
            if route == "GET /feedback?deleted=true" {
                let permission = canPurge.map { #","canPurge":\#($0)"# } ?? ""
                let stamp = canPurge == true ? "2026-12-12T09:00:00.123Z" : "2026-12-12T09:00:00Z"
                let rows = deleted.map {
                    #"{"id": "\#($0.id)", "title": "\#($0.title)", "sender": "sender", "#
                        + #""createdAt": "2026-11-05T09:00:00Z", "deletedAt": "\#(stamp)"\#(permission)}"#
                }
                return (#"{"threads": [\#(rows.joined(separator: ", "))]}"#, 200)
            }
            if request.httpMethod == "DELETE", path.hasPrefix("/feedback/") {
                let id = String(path.dropFirst("/feedback/".count))
                guard deleteStatus == 200 else { return (Self.refusal(deleteStatus), deleteStatus) }
                // As the Worker: a repeated delete answers 200, a chat it has no row for 404.
                if !deleted.contains(where: { $0.id == id }) {
                    guard let title = title(of: id) else { return (Self.refusal(404), 404) }
                    deleted.insert((id, title), at: 0)
                }
                return (#"{"ok": true}"#, 200)
            }
            if request.httpMethod == "POST", path.hasPrefix("/feedback/"), path.hasSuffix("/restore") {
                let id = String(path.dropFirst("/feedback/".count).dropLast("/restore".count))
                guard restoreStatus == 200 else { return (Self.refusal(restoreStatus), restoreStatus) }
                // As the Worker: a chat not deleted answers 404, one it has no row for (purged) 410.
                guard deleted.contains(where: { $0.id == id }) else {
                    return title(of: id) == nil ? (Self.refusal(410), 410) : (Self.refusal(404), 404)
                }
                deleted.removeAll { $0.id == id }
                return (#"{"ok": true}"#, 200)
            }
            if request.httpMethod == "POST", path.hasPrefix("/feedback/"), path.hasSuffix("/purge") {
                return purgeAnswer(request, path: path)
            }
            let chat = chats.count > 1 ? chats.removeFirst() : chats.first
            return (chat ?? #"{"id": "sesn_1", "isWorking": true, "builderOnline": true, "messages": ["#
                + #"{"id": "e1", "role": "you", "text": "Bigger clock", "anchor": null}]}"#, 200)
        }
        let response = HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: nil, headerFields: nil)!
        return (Data(body.utf8), response)
    }

    /// `list`: what `GET /feedback` answers, instead of one plain row. `chats`: what the chat routes answer, in turn;
    /// the last one from then on.
    public init(list: String? = nil, chats: [String] = [], canPurge: Bool? = nil) {
        self.list = list
        self.chats = chats
        self.canPurge = canPurge
    }

    /// What `GET /feedback` answers from now on, and with which status.
    public func lists(_ list: String?, status: Int = 200) {
        lock.withLock {
            self.list = list ?? self.list
            listStatus = status
        }
    }

    /// What `DELETE /feedback/{id}` and `POST /feedback/{id}/restore` answer from now on: 403 to someone neither the
    /// chat's sender nor an app owner, 410 once the undo period has ended (docs/api.md).
    public func refuses(delete: Int = 200, restore: Int = 200) {
        lock.withLock {
            deleteStatus = delete
            restoreStatus = restore
        }
    }

    private func purgeAnswer(_ request: URLRequest, path: String) -> (String, Int) {
        let id = String(path.dropFirst("/feedback/".count).dropLast("/purge".count))
        guard canPurge == true else { return (Self.refusal(403), 403) }
        guard let data = request.httpBody, Self.object(String(decoding: data, as: UTF8.self))["deletedAt"]
            as? Int64 == 1_797_066_000_123,
            deleted.contains(where: { $0.id == id })
        else {
            return (Self.refusal(404), 404)
        }
        deleted.removeAll { $0.id == id }
        purged.insert(id)
        return (#"{"ok": true}"#, 200)
    }

    private static let oneRow = #"{"threads": [{"id": "sesn_1", "title": "Bigger clock", "#
        + #""createdAt": "2026-11-05T09:00:00Z"}], "builderOnline": true}"#

    private static func refusal(_ status: Int) -> String {
        switch status {
        case 403: #"{"error": "Only the sender or an app owner can do that."}"#
        case 410: #"{"error": "The undo period has ended."}"#
        default: #"{"error": "Not found"}"#
        }
    }

    private static func object(_ list: String) -> [String: Any] {
        (try? JSONSerialization.jsonObject(with: Data(list.utf8)) as? [String: Any]) ?? [:]
    }

    /// The listed chat's title; nil for a chat the Worker has no row for.
    private func title(of id: String) -> String? {
        guard !purged.contains(id) else { return nil }
        let threads = Self.object(list ?? Self.oneRow)["threads"] as? [[String: Any]] ?? []
        return threads.first { $0["id"] as? String == id }?["title"] as? String
    }

    private func withoutDeleted(_ list: String) -> String {
        guard !deleted.isEmpty || !purged.isEmpty else { return list }
        var object = Self.object(list)
        let gone = Set(deleted.map(\.id)).union(purged)
        let threads = object["threads"] as? [[String: Any]] ?? []
        object["threads"] = threads.filter { !gone.contains($0["id"] as? String ?? "") }
        let data = (try? JSONSerialization.data(withJSONObject: object)) ?? Data(list.utf8)
        return String(decoding: data, as: UTF8.self)
    }

    public var client: FeedbackClient {
        FeedbackClient(connection: URLFeedbackConnection(
            baseURL: { URL(string: "https://worker.example.com")! }, bearer: { "token" }, exchange: { self.answer($0) }
        ))
    }
}

public actor DirectHTTP: HTTPTransport, StreamingTransport {
    public private(set) var requests: [URLRequest] = []
    private var statuses: [Int]
    private var fails: Bool
    private let list: String
    private let chat: String
    private let media: Data
    /// How many upload tickets were given.
    public private(set) var tickets = 0
    /// `list`: what `GET /v2/feedback` answers, instead of no chats. `chat`: what a chat's routes and a send answer,
    /// instead of a chat with no messages. `media`: the bytes of a message's attachment.
    public init(
        statuses: [Int] = [], fails: Bool = false, list: String = #"{"threads":[],"builderOnline":true}"#,
        chat: String = #"{"id":"chat-1","messages":[],"isWorking":false,"builderOnline":true}"#, media: Data = Data()
    ) {
        self.statuses = statuses
        self.fails = fails
        self.list = list
        self.chat = chat
        self.media = media
    }

    /// Every request fails from now on, as with no network, or goes again.
    public func setFails(_ fails: Bool) {
        self.fails = fails
    }

    /// The requests of one method to one path, in order.
    public func requests(_ method: String, _ path: String) -> [URLRequest] {
        requests.filter { ($0.httpMethod ?? "GET") == method && $0.url!.path == path }
    }

    /// How many times the list was read, and how many times a chat was.
    public var listReads: Int { requests.count { $0.url!.path == "/v2/feedback" && $0.httpMethod != "POST" } }
    public var chatReads: Int { requests.count { $0.url!.path != "/v2/feedback" } }

    public func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        requests.append(request)
        if fails { throw URLError(.networkConnectionLost) }
        let status = statuses.isEmpty ? 200 : statuses.removeFirst()
        let path = request.url!.path
        let body: Data
        if path == "/v2/feedback", request.httpMethod != "POST" {
            body = Data(list.utf8)
        } else if path == "/v2/feedback/uploads" {
            // A video's upload ticket (docs/api.md#videos): where to PUT it, and the uri its message names.
            tickets += 1
            body = Data(#"{"uploadUrl":"/v2/feedback/uploads/up_\#(tickets)","uri":"/v2/feedback/uploads/up_\#(tickets)","#
                .utf8) + Data(#""headers":{"Content-Type":"video/quicktime"}}"#.utf8)
        } else if path.hasPrefix("/v2/feedback/uploads/") {
            body = Data(#"{"ok":true}"#.utf8)
        } else if path.contains("/images/") {
            body = media
        } else {
            body = Data(chat.utf8)
        }
        return (body, HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: nil, headerFields: nil)!)
    }
    public func open(_ request: URLRequest) async throws -> LineStream {
        throw URLError(.unsupportedURL)
    }
}

public actor TokenCalls {
    public init() {}

    public private(set) var calls: [Bool] = []
    public func token(_ renew: Bool) -> String {
        calls.append(renew)
        return renew ? "renewed-fixture" : "initial-fixture"
    }
}
