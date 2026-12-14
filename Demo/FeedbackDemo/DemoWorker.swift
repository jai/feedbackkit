import FeedbackKit
import Foundation

/// A FeedbackKit Worker in the app's own process: the `/feedback` routes over the role's samples, and a mock agent
/// that takes each message through the runner's states (pending, delivering, delivered) and answers a few seconds
/// later. Nothing leaves the device. `FeedbackClient(connection:)` uses it as it would the real Worker, polling included.
actor DemoWorker: FeedbackConnection {
    private let script: DemoScript
    private var canPurge: Bool
    private var list: FeedbackList
    private var chats: [String: FeedbackChat]
    /// The chats deleted and not restored, newest first, with where each stood in the list.
    private var deleted: [(thread: FeedbackThread, index: Int, at: Date)] = []
    /// The next build, pull request or issue number the agent answers with.
    private var number: Int
    /// How long each of the agent's steps takes.
    private let step: Duration

    init(role: DemoRole, step: Duration? = nil) {
        let args = ProcessInfo.processInfo.arguments
        let samples = role.samples()
        script = role.script
        canPurge = role == .owner
        var threads = samples.list.threads
        var seededChats = Dictionary(uniqueKeysWithValues: samples.list.threads.map { ($0.id, samples.chat($0.id)) })
        Self.seedOptionalThreads(role: role, args: args, threads: &threads, chats: &seededChats)
        list = FeedbackList(threads: threads, builderOnline: samples.list.builderOnline, notice: samples.list.notice)
        chats = seededChats
        number = role == .everyone ? 213 : 58
        self.step = step ?? (args.contains("-DemoSlowBuild") ? .seconds(5) : .seconds(1.2))
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        try await Task.sleep(for: .milliseconds(150))
        if path.hasSuffix("?deleted=true") {
            let threads: [[String: Any]] = deleted.map {
                ["id": $0.thread.id, "title": $0.thread.title, "sender": "demo", "createdAt": $0.thread.createdAt,
                 "deletedAt": $0.at.ISO8601Format(), "canPurge": canPurge]
            }
            return try JSONDecoder().decode(type, from: JSONSerialization.data(withJSONObject: ["threads": threads]))
        }
        switch Route(path) {
        case .list:
            return try cast(list)
        case .chat(let id):
            return try cast(try chat(id))
        }
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        // `-DemoSlowSend`: a send that takes seconds, so a UI test sees a message while it is still on its way. Ten,
        // so a slow CI simulator still finds it, screenshots it and taps it before the send lands.
        let slow = ProcessInfo.processInfo.arguments.contains("-DemoSlowSend")
        try await Task.sleep(for: slow ? .seconds(10) : .milliseconds(300))
        if path.hasSuffix("/purge") {
            return try JSONDecoder().decode(type, from: Data(try purge(path).utf8))
        }
        if path.hasSuffix("/restore") {
            return try JSONDecoder().decode(type, from: Data(try restore(path).utf8))
        }
        let message = try JSONDecoder().decode(Sent.self, from: JSONEncoder().encode(body))
        let id = try targetThread(for: path, message: message)
        let isFirst = chats[id]?.messages.isEmpty ?? true
        let sent = add("you", message.text, to: id)
        update(id) { chat in
            chat.problem = nil
            chat.isWorking = true
            if message.images > 0 {
                chat.screenshots[sent] = message.images
            }
            if message.hasPreferenceUpdate {
                chat.preferredAgent = message.preferredAgent
                chat.preferredModel = message.preferredModel
            }
            // An issue Worker posts it at once; the agent's queue waits for the builder Mac to claim it.
            chat.delivery[sent] = script.isIssue ? .delivered : .pending
            chat.activity = script.isIssue ? script.steps.first : "Waiting for the builder Mac"
        }
        if let idx = list.threads.firstIndex(where: { $0.id == id }) {
            let old = list.threads[idx]
            list.threads[idx] = FeedbackThread(
                id: old.id, title: old.title, createdAt: old.createdAt, thread: old.thread,
                agent: script.isIssue ? old.agent : FeedbackThreadAgent(state: .working, activity: nil, isQueued: true),
                shipped: old.shipped, ended: old.ended,
                initialMessage: old.initialMessage, isCoordinator: old.isCoordinator, area: old.area,
                preferredAgent: message.hasPreferenceUpdate ? message.preferredAgent : old.preferredAgent,
                preferredModel: message.hasPreferenceUpdate ? message.preferredModel : old.preferredModel,
                lastAgentAt: old.lastAgentAt,
                lastSentAt: Date.now.ISO8601Format()
            )
        }
        if ProcessInfo.processInfo.arguments.contains("-DemoClosedNonAsking"), id != "demo-closed-rule" {
            let replyStamp = Date.now.ISO8601Format()
            _ = add("agent", "Logged the decision — no follow-up needed.", to: "demo-closed-rule")
            updateThreadAgent("demo-closed-rule", to: FeedbackThreadAgent(state: .idle), lastAgentAt: replyStamp)
        }
        let answered = chats[id]
        Task { await work(on: id, message: sent, isFirst: isFirst) }
        return try cast(answered)
    }

    private func targetThread(for path: String, message: Sent) throws -> String {
        switch Route(path) {
        case .list:
            if message.coordinator == true,
               let existing = list.threads.first(where: { $0.isCoordinator && !$0.ended }) {
                return existing.id
            }
            let isCoordinator = message.coordinator == true
            let id = isCoordinator ? "demo-coordinator" : "demo-\(UUID().uuidString.prefix(8).lowercased())"
            let firstLine = message.text.split(separator: "\n").first.map {
                $0.trimmingCharacters(in: .whitespacesAndNewlines)
            } ?? ""
            let title = isCoordinator ? "Coordinator" : (firstLine.isEmpty ? "Screenshot"
                : (firstLine.count > 60 ? "\(firstLine.prefix(59))…" : firstLine))
            list.threads.insert(
                FeedbackThread(
                    id: id, title: title, createdAt: Date.now.ISO8601Format(),
                    agent: script.isIssue ? nil : FeedbackThreadAgent(state: .working, activity: nil, isQueued: true),
                    initialMessage: message.text, isCoordinator: isCoordinator
                ),
                at: 0
            )
            chats[id] = FeedbackChat(
                id: id, messages: [], isWorking: false, activity: nil, problem: nil,
                costCents: script.isIssue ? nil : 0, builderOnline: true
            )
            return id
        case .chat(let thread):
            _ = try chat(thread)
            return thread
        }
    }

    /// The runner claims the message, delivers it, and the agent works through its steps, then answers.
    private func work(on id: String, message: String, isFirst: Bool) async {
        if !script.isIssue {
            let handoff = min(step * 0.6, .milliseconds(500))
            try? await Task.sleep(for: handoff)
            update(id) { $0.delivery[message] = .delivering }
            try? await Task.sleep(for: handoff)
            update(id) { $0.delivery[message] = .delivered }
        }
        // `-DemoHostedChat`: a runner that takes minutes to answer, so a UI test meets the chat before it does.
        if ProcessInfo.processInfo.arguments.contains("-DemoHostedChat") {
            return
        }
        for activity in script.steps {
            update(id) { $0.activity = activity }
            if !script.isIssue {
                updateThreadAgent(id, to: FeedbackThreadAgent(state: .working, activity: activity))
            }
            try? await Task.sleep(for: step)
        }
        let answer = (isFirst ? script.answer : script.followUp).replacing("{n}", with: "\(number)")
        if isFirst {
            number += 1
        }
        _ = add("agent", answer, to: id)
        update(id) { chat in
            chat.isWorking = false
            chat.activity = nil
            if !script.isIssue {
                chat.costCents = (chat.costCents ?? 0) + Int.random(in: 20...60)
            }
        }
        if !script.isIssue {
            updateThreadAgent(id, to: FeedbackThreadAgent(state: .idle), lastAgentAt: Date.now.ISO8601Format())
        }
    }

    private func updateThreadAgent(
        _ id: String,
        to agent: FeedbackThreadAgent,
        lastAgentAt: String? = nil
    ) {
        guard let idx = list.threads.firstIndex(where: { $0.id == id }) else { return }
        let old = list.threads[idx]
        list.threads[idx] = FeedbackThread(
            id: old.id, title: old.title, createdAt: old.createdAt, thread: old.thread,
            agent: agent, shipped: old.shipped, ended: old.ended,
            initialMessage: old.initialMessage, isCoordinator: old.isCoordinator, area: old.area,
            preferredAgent: old.preferredAgent, preferredModel: old.preferredModel,
            lastAgentAt: lastAgentAt ?? old.lastAgentAt,
            lastSentAt: old.lastSentAt
        )
    }

    private func chat(_ id: String) throws -> FeedbackChat {
        guard let chat = chats[id] else {
            throw DemoWorkerError.notFound
        }
        return chat
    }

    private func add(_ role: String, _ text: String, to id: String) -> String {
        let messageID = "m\((chats[id]?.messages.count ?? 0) + 1)"
        update(id) { $0.messages.append(.init(id: messageID, role: role, text: text)) }
        return messageID
    }

    private func update(_ id: String, _ change: (inout FeedbackChat) -> Void) {
        guard var chat = chats[id] else {
            return
        }
        change(&chat)
        chats[id] = chat
    }

    private func cast<Value, Answer>(_ value: Value) throws -> Answer {
        guard let answer = value as? Answer else {
            throw DemoWorkerError.unexpectedAnswer
        }
        return answer
    }

    private enum Route {
        case list
        case chat(String)

        init(_ path: String) {
            let parts = path.split(separator: "/")
            self = parts.count > 1 ? .chat(String(parts[1])) : .list
        }
    }

    /// What FeedbackKit posts: the words, screenshot count, and optional model preferences (`api.md`).
    private struct Sent: Decodable {
        var text: String
        var images: Int
        var coordinator: Bool?
        var preferredAgent: String?
        var preferredModel: String?
        var hasPreferenceUpdate: Bool

        private enum CodingKeys: String, CodingKey {
            case text, images, coordinator, preferredAgent, preferredModel
        }

        private struct Image: Decodable {}

        init(from decoder: any Decoder) throws {
            let container = try decoder.container(keyedBy: CodingKeys.self)
            text = try container.decode(String.self, forKey: .text)
            images = try container.decodeIfPresent([Image].self, forKey: .images)?.count ?? 0
            coordinator = try container.decodeIfPresent(Bool.self, forKey: .coordinator)
            hasPreferenceUpdate = container.contains(.preferredAgent) || container.contains(.preferredModel)
            preferredAgent = try container.decodeIfPresent(String.self, forKey: .preferredAgent)
            preferredModel = try container.decodeIfPresent(String.self, forKey: .preferredModel)
        }
    }
}

extension DemoWorker {
    /// Delete (docs/api.md): out of the list, restorable for 30 days. `-DemoDeleteRefused` answers as the Worker does
    /// to someone who is neither the chat's sender nor an app owner.
    func remove(_ path: String) async throws {
        try await Task.sleep(for: .milliseconds(300))
        if ProcessInfo.processInfo.arguments.contains("-DemoDeleteRefused") {
            throw FeedbackRefusal(status: 403, message: "Only the sender or an app owner can do that.")
        }
        guard case .chat(let id) = Route(path) else {
            throw FeedbackRefusal(status: 404, message: nil)
        }
        // As the Worker: a repeated delete answers 200, a chat it has no row for 404.
        guard !deleted.contains(where: { $0.thread.id == id }) else { return }
        guard let index = list.threads.firstIndex(where: { $0.id == id }) else {
            throw FeedbackRefusal(status: 404, message: nil)
        }
        deleted.insert((list.threads.remove(at: index), index, .now), at: 0)
    }

    nonisolated var removes: Bool { true }

    private func purge(_ path: String) throws -> String {
        if ProcessInfo.processInfo.arguments.contains("-DemoPurgeRevoked") {
            canPurge = false
        }
        guard canPurge else {
            throw FeedbackRefusal(status: 403, message: "Only an app owner can purge a chat.")
        }
        guard case .chat(let id) = Route(path),
              let index = deleted.firstIndex(where: { $0.thread.id == id })
        else {
            throw FeedbackRefusal(status: 404, message: nil)
        }
        deleted.remove(at: index)
        chats[id] = nil
        return #"{"ok":true}"#
    }

    private func restore(_ path: String) throws -> String {
        guard case .chat(let id) = Route(path), let at = deleted.firstIndex(where: { $0.thread.id == id }) else {
            // As the Worker: a chat not deleted answers 404, one it has no row for (purged) 410.
            if case .chat(let id) = Route(path), list.threads.contains(where: { $0.id == id }) {
                throw FeedbackRefusal(status: 404, message: nil)
            }
            throw FeedbackRefusal(status: 410, message: "The undo period has ended.")
        }
        let restored = deleted.remove(at: at)
        list.threads.insert(restored.thread, at: min(restored.index, list.threads.count))
        return #"{"ok":true}"#
    }
}

enum DemoWorkerError: LocalizedError {
    case notFound
    case unexpectedAnswer

    var errorDescription: String? {
        switch self {
        case .notFound: "No such feedback."
        case .unexpectedAnswer: "The demo Worker has no answer of that shape."
        }
    }
}

private extension DemoWorker {
    static func seedOptionalThreads(
        role: DemoRole,
        args: [String],
        threads: inout [FeedbackThread],
        chats: inout [String: FeedbackChat]
    ) {
        guard role == .owner else { return }
        if args.contains("-DemoExtraNeedsYou") {
            let extra = FeedbackThread(
                id: "demo-export-date-format",
                title: "Confirm export date format",
                createdAt: Date.now.addingTimeInterval(-60).ISO8601Format(),
                agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true),
                initialMessage: "Should exported filenames use ISO-8601 dates or locale dates?",
                area: "Settings"
            )
            threads.insert(extra, at: 0)
            chats[extra.id] = FeedbackChat(
                id: extra.id,
                messages: [
                    .init(id: "m1", role: "you", text: "Export notes with dates in the filename"),
                    .init(id: "m2", role: "agent", text: "Should exported filenames use ISO-8601 dates or locale dates?"),
                ],
                isWorking: false, activity: nil, problem: nil, costCents: 18, builderOnline: true
            )
        }
        if args.contains("-DemoClosedNonAsking") {
            let closed = FeedbackThread(
                id: "demo-closed-rule",
                title: "Closed: keeping existing sort rule",
                createdAt: Date.now.addingTimeInterval(-90).ISO8601Format(),
                agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: false),
                initialMessage: "Keep existing sort order on closed notes",
                area: "Threads",
                lastAgentAt: Date.now.addingTimeInterval(-60).ISO8601Format(),
                lastSentAt: Date.now.addingTimeInterval(-90).ISO8601Format()
            )
            threads.insert(closed, at: 0)
            chats[closed.id] = FeedbackChat(
                id: closed.id,
                messages: [
                    .init(id: "m1", role: "you", text: "Keep existing sort order on closed notes"),
                    .init(id: "m2", role: "agent", text: "Understood — keeping the existing sort rule as requested."),
                ],
                isWorking: false, activity: nil, problem: nil, costCents: 12, builderOnline: true
            )
        }
    }
}
