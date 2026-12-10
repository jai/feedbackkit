import AgentChatCore
import Foundation

/// One feature request, as the Worker lists it (`worker/src/feedback.ts` in Agent Pager's pr-worker).
public struct FeedbackThread: Decodable, Equatable, Identifiable, Hashable, Sendable {
    public let id: String
    /// Its name: set once, by the sender's Rename… or the agent's first title, and kept (docs/worker.md#titles).
    public internal(set) var title: String
    public let createdAt: String
    /// The coding thread behind this feedback, when the runner has started it. Hosts can show their live row data.
    public let thread: FeedbackAgentThread?
    /// Where its agent stands, for the row; nil from a Worker before this was served, and for issue chats.
    public let agent: FeedbackThreadAgent?
    /// What its feedback shipped, for the row's accessories; nil until the runner found any.
    public let shipped: FeedbackShipped?
    /// The runner tidied its agent's chat away, so a reply can't reach it: the row shows it read-only.
    public let ended: Bool
    /// The sender's full initial message text, for the row's expandable preview; nil from older Workers or media-only chats.
    public let initialMessage: String?
    /// True when this thread is the app's persistent pinned Coordinator conversation.
    public let isCoordinator: Bool
    /// Optional Feature Area tag (for example "Alerts", "Workspaces", "PR Diff") for chip display and grouping.
    public let area: String?
    /// Optional preferred builder agent selected for this thread.
    public let preferredAgent: String?
    /// Optional preferred builder model selected for this thread.
    public let preferredModel: String?
    /// ISO-8601 timestamp of the latest agent reply, when the Worker supplies it.
    public let lastAgentAt: String?
    /// ISO-8601 timestamp of the latest non-failed sender message, when the Worker supplies it.
    public let lastSentAt: String?

    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil, ended: Bool = false, initialMessage: String? = nil,
        isCoordinator: Bool = false, area: String? = nil, preferredAgent: String? = nil, preferredModel: String? = nil,
        lastAgentAt: String?, lastSentAt: String?
    ) {
        self.id = id
        self.title = title
        self.createdAt = createdAt
        self.thread = thread
        self.agent = agent
        self.shipped = shipped
        self.ended = ended
        self.initialMessage = FeedbackInitialMessage.normalized(initialMessage)
        self.isCoordinator = isCoordinator
        self.area = FeedbackArea.normalized(area)
        self.preferredAgent = FeedbackModelOption.normalizedAgent(preferredAgent)
        self.preferredModel = FeedbackModelOption.normalizedModel(preferredModel)
        self.lastAgentAt = FeedbackInitialMessage.normalized(lastAgentAt)
        self.lastSentAt = FeedbackInitialMessage.normalized(lastSentAt)
    }

    enum CodingKeys: String, CodingKey {
        case id, title, createdAt, thread, agent, shipped, ended, initialMessage, coordinator, area
        case preferredAgent, preferredModel, lastAgentAt, lastSentAt
    }

    public init(from decoder: any Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        title = try container.decode(String.self, forKey: .title)
        createdAt = try container.decode(String.self, forKey: .createdAt)
        thread = try FeedbackAgentThread.decodeNamed(container, forKey: .thread)
        agent = try? container.decodeIfPresent(FeedbackThreadAgent.self, forKey: .agent)
        shipped = FeedbackShipped.decodeLenient(container, forKey: .shipped)
        ended = (try? container.decodeIfPresent(Bool.self, forKey: .ended)) ?? false
        initialMessage = FeedbackInitialMessage.normalized(try? container.decodeIfPresent(String.self, forKey: .initialMessage))
        isCoordinator = (try? container.decodeIfPresent(Bool.self, forKey: .coordinator)) ?? false
        area = FeedbackArea.normalized(try? container.decodeIfPresent(String.self, forKey: .area))
        preferredAgent = FeedbackModelOption.normalizedAgent(try? container.decodeIfPresent(String.self, forKey: .preferredAgent))
        preferredModel = FeedbackModelOption.normalizedModel(try? container.decodeIfPresent(String.self, forKey: .preferredModel))
        lastAgentAt = FeedbackInitialMessage.normalized(try? container.decodeIfPresent(String.self, forKey: .lastAgentAt))
        lastSentAt = FeedbackInitialMessage.normalized(try? container.decodeIfPresent(String.self, forKey: .lastSentAt))
    }
}

/// A feedback chat's agent on the list: working (and at what), waiting on the sender, or idle. Working and `isQueued`:
/// a message waits for the runner or the agent's next turn. Needs you and `asks`: the agent asked a question the sender
/// has not answered.
public struct FeedbackThreadAgent: Decodable, Equatable, Hashable, Sendable {
    public enum State: String, Codable, Sendable {
        case working
        case needsYou = "needs_you"
        case idle
    }

    public let state: State
    public let activity: String?
    /// False from a Worker before it served `queued`.
    public let isQueued: Bool
    /// The agent asked the sender a question that has no answer yet. False from a Worker before it served `asks`.
    public let asks: Bool

    public init(state: State, activity: String? = nil) {
        self.init(state: state, activity: activity, isQueued: false)
    }

    public init(state: State, activity: String?, isQueued: Bool) {
        self.init(state: state, activity: activity, isQueued: isQueued, asks: false)
    }

    public init(state: State, activity: String?, isQueued: Bool, asks: Bool) {
        self.state = state
        self.activity = activity
        self.isQueued = isQueued
        self.asks = asks
    }

    enum CodingKeys: String, CodingKey { case state, activity, queued, asks }

    public init(from decoder: any Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        state = try fields.decode(State.self, forKey: .state)
        activity = try fields.decodeIfPresent(String.self, forKey: .activity)
        isQueued = (try? fields.decodeIfPresent(Bool.self, forKey: .queued)) ?? false
        asks = (try? fields.decodeIfPresent(Bool.self, forKey: .asks)) ?? false
    }
}

/// The requests and whether the builder Mac is taking work.
public struct FeedbackList: Codable, Equatable, Sendable {
    public var threads: [FeedbackThread]
    public var builderOnline: Bool
    /// What sending does, when the Worker says (an issue Worker: a public GitHub issue); nil is the coding agent.
    public var notice: String?

    public init(threads: [FeedbackThread], builderOnline: Bool, notice: String? = nil) {
        self.threads = threads
        self.builderOnline = builderOnline
        self.notice = notice
    }
}

/// The coding thread the feedback agent runs in, once the runner has started it.
public struct FeedbackAgentThread: Codable, Equatable, Hashable, Sendable {
    public let host: String
    public let id: String

    public init(host: String, id: String) {
        self.host = host
        self.id = id
    }
}

extension FeedbackAgentThread {
    /// Both response boundaries share the same metadata rule; unnamed references keep the default Feedback row/chat.
    static func decodeNamed<Key: CodingKey>(
        _ container: KeyedDecodingContainer<Key>, forKey key: Key
    ) throws -> Self? {
        guard let thread = try container.decodeIfPresent(Self.self, forKey: key),
              !thread.host.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              !thread.id.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        return thread
    }
}

/// What the feedback runner knows of a message. Missing or newer states stay unknown until it confirms delivery.
public enum FeedbackMessageDelivery: Equatable, Sendable, Decodable {
    case pending
    case delivering
    case delivered
    case failed
    case unknown

    public init(from decoder: any Decoder) throws {
        self = switch try decoder.singleValueContainer().decode(String.self) {
        case "pending": .pending
        case "delivering": .delivering
        case "delivered": .delivered
        case "failed": .failed
        default: .unknown
        }
    }
}

/// One request's conversation with the builder agent: the Ask chat's shape, and whether the builder Mac is taking work.
public struct FeedbackChat: Decodable, Equatable, Sendable {
    /// One line of the conversation: the sender's (`you`) or the agent's.
    public struct Message: Decodable, Equatable, Identifiable, Sendable {
        public let id: String
        public let role: String
        public let text: String
        public let anchor: String?

        public init(id: String, role: String, text: String, anchor: String? = nil) {
            self.id = id
            self.role = role
            self.text = text
            self.anchor = anchor
        }

        /// The sender's own.
        public var isJai: Bool { role == "you" }
    }

    public var id: String
    public var messages: [Message]
    public var isWorking: Bool
    public var activity: String?
    public var problem: String?
    public var costCents: Int?
    public var builderOnline: Bool
    /// The agent's coding thread. A host with its own thread conversation can use that same reply path here.
    public var thread: FeedbackAgentThread?
    /// How many screenshots each message carried, by its id; none for a message without.
    public var screenshots: [String: Int]
    /// Only the sender's messages have delivery states; agent messages do not travel through the runner's queue.
    public var delivery: [String: FeedbackMessageDelivery]
    /// What the feedback shipped, for the chat's header; nil until the runner found any.
    public var shipped: FeedbackShipped?
    /// Its agent's chat was tidied away: a reply can't reach it, so the chat is read-only.
    public var ended: Bool
    /// Optional preferred builder agent persisted on this chat.
    public var preferredAgent: String?
    /// Optional preferred builder model persisted on this chat.
    public var preferredModel: String?

    public var hasUndeliveredMessages: Bool { delivery.values.contains { $0 != .delivered } }

    /// Its runner answered and named no coding thread, as the Rex runner does: no thread is coming.
    var answeredWithoutThread: Bool { thread == nil && messages.contains { !$0.isJai } }

    public init(
        id: String, messages: [Message], isWorking: Bool, activity: String?, problem: String?,
        costCents: Int?, builderOnline: Bool, screenshots: [String: Int] = [:], thread: FeedbackAgentThread? = nil,
        delivery: [String: FeedbackMessageDelivery] = [:], shipped: FeedbackShipped? = nil
    ) {
        self.init(
            id: id, messages: messages, isWorking: isWorking, activity: activity, problem: problem, costCents: costCents,
            builderOnline: builderOnline, screenshots: screenshots, thread: thread, delivery: delivery, shipped: shipped,
            ended: false, preferredAgent: nil, preferredModel: nil
        )
    }

    public init(
        id: String, messages: [Message], isWorking: Bool, activity: String?, problem: String?,
        costCents: Int?, builderOnline: Bool, screenshots: [String: Int], thread: FeedbackAgentThread?,
        delivery: [String: FeedbackMessageDelivery], shipped: FeedbackShipped?, ended: Bool
    ) {
        self.init(
            id: id, messages: messages, isWorking: isWorking, activity: activity, problem: problem, costCents: costCents,
            builderOnline: builderOnline, screenshots: screenshots, thread: thread, delivery: delivery, shipped: shipped,
            ended: ended, preferredAgent: nil, preferredModel: nil
        )
    }

    public init(
        id: String, messages: [Message], isWorking: Bool, activity: String?, problem: String?,
        costCents: Int?, builderOnline: Bool, screenshots: [String: Int] = [:], thread: FeedbackAgentThread? = nil,
        delivery: [String: FeedbackMessageDelivery] = [:], shipped: FeedbackShipped? = nil, ended: Bool = false,
        preferredAgent: String?, preferredModel: String?
    ) {
        self.id = id
        self.messages = messages
        self.isWorking = isWorking
        self.activity = activity
        self.problem = problem
        self.costCents = costCents
        self.builderOnline = builderOnline
        self.thread = thread
        self.screenshots = screenshots
        self.delivery = delivery
        self.shipped = shipped
        self.ended = ended
        self.preferredAgent = FeedbackModelOption.normalizedAgent(preferredAgent)
        self.preferredModel = FeedbackModelOption.normalizedModel(preferredModel)
    }

    private enum CodingKeys: String, CodingKey {
        case id, messages, isWorking, activity, problem, costCents, builderOnline, thread, shipped, ended
        case preferredAgent, preferredModel
    }

    /// The screenshot count and persisted delivery state; a Worker from before either field sends none.
    private struct MessageMetadata: Decodable {
        var id: String
        var images: Int?
        var status: FeedbackMessageDelivery?
    }

    public init(from decoder: any Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        messages = try container.decode([Message].self, forKey: .messages)
        isWorking = try container.decode(Bool.self, forKey: .isWorking)
        activity = try container.decodeIfPresent(String.self, forKey: .activity)
        problem = try container.decodeIfPresent(String.self, forKey: .problem)
        costCents = try container.decodeIfPresent(Int.self, forKey: .costCents)
        builderOnline = try container.decode(Bool.self, forKey: .builderOnline)
        thread = try FeedbackAgentThread.decodeNamed(container, forKey: .thread)
        shipped = FeedbackShipped.decodeLenient(container, forKey: .shipped)
        ended = (try? container.decodeIfPresent(Bool.self, forKey: .ended)) ?? false
        preferredAgent = FeedbackModelOption.normalizedAgent(try? container.decodeIfPresent(String.self, forKey: .preferredAgent))
        preferredModel = FeedbackModelOption.normalizedModel(try? container.decodeIfPresent(String.self, forKey: .preferredModel))
        let metadata = try container.decode([MessageMetadata].self, forKey: .messages)
        screenshots = Dictionary(metadata.compactMap { message in
            message.images.flatMap { $0 > 0 ? (message.id, $0) : nil }
        }, uniquingKeysWith: { first, _ in first })
        let sent = Set(messages.filter(\.isJai).map(\.id))
        delivery = Dictionary(metadata.filter { sent.contains($0.id) }.map { message in
            (message.id, message.status ?? .unknown)
        }, uniquingKeysWith: { first, _ in first })
    }
}

/// Made-up requests and no Worker, for UI tests and screenshots: a send is answered a moment later.
public struct FeedbackSamples: Sendable {
    public var list: FeedbackList
    /// A listed request's conversation.
    public var chat: @Sendable (String) -> FeedbackChat
    /// The agent's answer to anything sent.
    public var answer: String
    /// A picture each composer starts with in its tray; nil starts them empty.
    public var screenshot: Data?

    public init(
        list: FeedbackList, chat: @escaping @Sendable (String) -> FeedbackChat, answer: String, screenshot: Data? = nil
    ) {
        self.list = list
        self.chat = chat
        self.answer = answer
        self.screenshot = screenshot
    }
}

/// The Worker's feature-request routes. The host gives where they are and how to reach them (`FeedbackConnection`).
public struct FeedbackClient: Sendable {
    /// The routes' root on the Worker: `GET/POST feedback` and `GET/POST feedback/<id>`.
    static let root = "feedback"

    let connection: any FeedbackConnection
    public let direct: FeedbackDirect?
    /// Set: nothing leaves the device (`FeedbackSamples`).
    public let samples: FeedbackSamples?

    public init(connection: any FeedbackConnection, samples: FeedbackSamples? = nil) {
        self.connection = connection
        self.samples = samples
        self.direct = nil
    }

    /// Direct/v2 with REST creation and list, and ACP live conversations.
    public init(direct: FeedbackDirect) {
        self.direct = direct
        connection = DirectFeedbackConnection(configuration: direct)
        samples = nil
    }

    /// Straight to a Worker with `URLSession`: its root, and the bearer each request carries.
    public init(
        baseURL: @escaping @Sendable () -> URL?, bearer: @escaping @Sendable () async throws -> String,
        samples: FeedbackSamples? = nil
    ) {
        self.init(connection: URLFeedbackConnection(baseURL: baseURL, bearer: bearer), samples: samples)
    }

    func list() async throws -> FeedbackList {
        try await connection.read(Self.root, as: FeedbackList.self)
    }

    func chat(_ thread: String) async throws -> FeedbackChat {
        try await connection.read("\(Self.root)/\(thread)", as: FeedbackChat.self)
    }

    /// The longest name the Worker keeps (`PATCH /feedback/{id}`, docs/api.md).
    static let titleLimit = 140

    /// The sender's name as the Worker keeps it: one line, single spaces; nil when it has no word or is too long.
    static func renameTitle(_ name: String) -> String? {
        let title = name.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        return title.isEmpty || title.count > titleLimit ? nil : title
    }

    /// Renames the chat, as the sender's: no agent's title replaces it afterwards.
    func rename(_ thread: String, to title: String) async throws {
        struct Body: Encodable { let title: String }
        _ = try await connection.update("\(Self.root)/\(thread)", Body(title: title), as: FeedbackChat.self)
    }

    /// To the thread, or as a new request when there is none: that makes the thread.
    func send(_ message: FeedbackMessage, to thread: String?) async throws -> FeedbackChat {
        try await connection.send(thread.map { "\(Self.root)/\($0)" } ?? Self.root, message, as: FeedbackChat.self)
    }
}
