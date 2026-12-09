import AgentChatCore
import Foundation

/// A standalone chat stops when the agent is idle; a host keeps discovering its thread until the view hands off.
enum FeedbackFollowMode {
    case whileWorking
    case untilHandoff

    func keepsReading(_ chat: FeedbackChat?) -> Bool {
        switch self {
        case .whileWorking: chat?.isWorking == true
        case .untilHandoff: true
        }
    }
}

/// What goes to the builder: the words, the screenshots, the videos already put up (`FeedbackDirect.upload`) and the
/// build the sender is on. `client_ref` makes a retry send it once. A message with no video has no `videos` at all, as
/// a host's own backend and an older Worker expect.
struct FeedbackMessage: Encodable, Sendable {
    let text: String
    let build: String?
    let images: [MessageImage]
    var videos: [MessageVideo]?
    // swiftlint:disable:next identifier_name
    let client_ref: String
    var coordinator: Bool? = nil
    var preferredAgent: FeedbackPreferenceUpdate = .unchanged
    var preferredModel: FeedbackPreferenceUpdate = .unchanged

    private enum CodingKeys: String, CodingKey {
        case text, build, images, videos, coordinator, preferredAgent, preferredModel
        // swiftlint:disable:next identifier_name
        case client_ref
    }

    func encode(to encoder: any Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(text, forKey: .text)
        try container.encodeIfPresent(build, forKey: .build)
        try container.encode(images, forKey: .images)
        try container.encodeIfPresent(videos, forKey: .videos)
        try container.encode(client_ref, forKey: .client_ref)
        try container.encodeIfPresent(coordinator, forKey: .coordinator)
        try Self.encodePreference(preferredAgent, forKey: .preferredAgent, into: &container)
        try Self.encodePreference(preferredModel, forKey: .preferredModel, into: &container)
    }

    private static func encodePreference(
        _ update: FeedbackPreferenceUpdate,
        forKey key: CodingKeys,
        into container: inout KeyedEncodingContainer<CodingKeys>
    ) throws {
        switch update {
        case .unchanged:
            break
        case .clear:
            try container.encodeNil(forKey: key)
        case .set(let value):
            try container.encode(value, forKey: key)
        }
    }
}

extension FeedbackThread {
    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil
    ) {
        self.init(
            id: id, title: title, createdAt: createdAt, thread: thread, agent: agent, shipped: shipped,
            ended: false, initialMessage: nil, isCoordinator: false, area: nil, preferredAgent: nil, preferredModel: nil
        )
    }

    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread?, agent: FeedbackThreadAgent?,
        shipped: FeedbackShipped?, ended: Bool
    ) {
        self.init(
            id: id, title: title, createdAt: createdAt, thread: thread, agent: agent, shipped: shipped,
            ended: ended, initialMessage: nil, isCoordinator: false, area: nil, preferredAgent: nil, preferredModel: nil
        )
    }

    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil, ended: Bool = false, initialMessage: String?
    ) {
        self.init(
            id: id, title: title, createdAt: createdAt, thread: thread, agent: agent, shipped: shipped,
            ended: ended, initialMessage: initialMessage, isCoordinator: false, area: nil,
            preferredAgent: nil, preferredModel: nil
        )
    }

    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil, ended: Bool = false, initialMessage: String? = nil, isCoordinator: Bool
    ) {
        self.init(
            id: id, title: title, createdAt: createdAt, thread: thread, agent: agent, shipped: shipped,
            ended: ended, initialMessage: initialMessage, isCoordinator: isCoordinator, area: nil,
            preferredAgent: nil, preferredModel: nil
        )
    }

    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil, ended: Bool = false, initialMessage: String? = nil,
        isCoordinator: Bool = false, area: String?
    ) {
        self.init(
            id: id, title: title, createdAt: createdAt, thread: thread, agent: agent, shipped: shipped,
            ended: ended, initialMessage: initialMessage, isCoordinator: isCoordinator, area: area,
            preferredAgent: nil, preferredModel: nil, lastAgentAt: nil, lastSentAt: nil
        )
    }

    public init(
        id: String, title: String, createdAt: String, thread: FeedbackAgentThread? = nil, agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil, ended: Bool = false, initialMessage: String? = nil,
        isCoordinator: Bool = false, area: String? = nil, preferredAgent: String?, preferredModel: String?
    ) {
        self.init(
            id: id, title: title, createdAt: createdAt, thread: thread, agent: agent, shipped: shipped,
            ended: ended, initialMessage: initialMessage, isCoordinator: isCoordinator, area: area,
            preferredAgent: preferredAgent, preferredModel: preferredModel, lastAgentAt: nil, lastSentAt: nil
        )
    }
}
