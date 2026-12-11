import DurableNetworking
import Foundation

/// Where a `FeedbackRequestsModel` keeps its list between launches, so Feedback opens on the requests it last had and
/// reads again behind them, never on an empty list (Jai, 2026-11-24: "I never want to see this loading screen we must
/// cache aggressively locally"). The model made with a client alone keeps to `standard()`; a host with more than one
/// account names a place for each, and clears it when the account leaves.
///
/// A file keep is a DurableNetworking `ReadStore` and the key of the list in it (#40): the model's list is an `Inbox`
/// read that opens on the answer kept there and says how fresh it is.
public struct FeedbackKeep: Sendable {
    /// Nil for a keep made of closures.
    let store: ReadStore?
    let key: InboxKey
    let scopeName: String?
    /// Only for a keep made of closures: what the model opens on, and where each list it reads is copied.
    let copy: Copy?

    struct Copy: Sendable {
        let load: @Sendable () -> Data?
        let save: @Sendable (Data) -> Void
        let remove: @Sendable () -> Void
    }

    /// Keeps to something else than a file: a test's own memory. The model opens on `load` and copies each list it
    /// reads to `save`; its inbox keeps nothing, so the list says no freshness until its first read.
    public init(
        load: @escaping @Sendable () -> Data?, save: @escaping @Sendable (Data) -> Void,
        remove: @escaping @Sendable () -> Void = {}
    ) {
        store = nil
        key = Self.listKey
        scopeName = nil
        copy = Copy(load: load, save: save, remove: remove)
    }

    /// Keeps to one file, made with its folder at the first save.
    public init(file: URL) {
        self.init(file: file, scopeName: nil)
    }

    /// The file's folder is the store, and its name without `.json` the key, so a file named `list.json` is the
    /// same file a keep wrote before the store.
    init(file: URL, scopeName: String?) {
        store = ReadStore(directory: file.deletingLastPathComponent())
        key = InboxKey(file.pathExtension == "json" ? file.deletingPathExtension().lastPathComponent
            : file.lastPathComponent)
        self.scopeName = scopeName
        copy = nil
    }

    static let listKey = InboxKey("list")

    /// In Application Support, which the system never clears: `FeedbackKit/<name>/list.json`, under the app's own
    /// folder on the Mac. Nil where the app has no such folder.
    public static func standard(named name: String = "default") -> FeedbackKeep? {
        guard var folder = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else {
            return nil
        }
        #if os(macOS)
        if let bundle = Bundle.main.bundleIdentifier {
            folder.append(path: bundle, directoryHint: .isDirectory)
        }
        #endif
        folder.append(path: "FeedbackKit", directoryHint: .isDirectory)
        folder.append(path: name, directoryHint: .isDirectory)
        return FeedbackKeep(file: folder.appending(path: "list.json"), scopeName: name)
    }

    /// What is kept goes: an account signed out.
    public func clear() {
        store?.remove(key)
        copy?.remove()
    }

    func list() -> FeedbackList? {
        let data = copy.map { $0.load() } ?? store?.load(key)?.data
        return data.flatMap { try? JSONDecoder().decode(FeedbackList.self, from: $0) }
    }

    /// Writes `list` as the kept answer, read from the server at `savedAt` (now when nil).
    func keep(_ list: FeedbackList, savedAt: Date? = nil) {
        guard let data = try? JSONEncoder().encode(list) else {
            return
        }
        try? store?.save(KeptAnswer(data: data, savedAt: savedAt ?? Date()), for: key)
        copy?.save(data)
    }
}

// The list as the Worker sends it, written back with the Worker's own names (`FeedbackKeep`), so a kept list is read
// by the same decoders as a fresh one.

extension FeedbackThread: Encodable {
    public func encode(to encoder: any Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(id, forKey: .id)
        try fields.encode(title, forKey: .title)
        try fields.encode(createdAt, forKey: .createdAt)
        try fields.encodeIfPresent(thread, forKey: .thread)
        try fields.encodeIfPresent(agent, forKey: .agent)
        try fields.encodeIfPresent(shipped, forKey: .shipped)
        try fields.encode(ended, forKey: .ended)
        try fields.encodeIfPresent(initialMessage, forKey: .initialMessage)
        if isCoordinator {
            try fields.encode(true, forKey: .coordinator)
        }
        try fields.encodeIfPresent(area, forKey: .area)
        try fields.encodeIfPresent(lastAgentAt, forKey: .lastAgentAt)
        try fields.encodeIfPresent(lastSentAt, forKey: .lastSentAt)
    }
}

extension FeedbackThreadAgent: Encodable {
    public func encode(to encoder: any Encoder) throws {
        var fields = encoder.container(keyedBy: CodingKeys.self)
        try fields.encode(state, forKey: .state)
        try fields.encodeIfPresent(activity, forKey: .activity)
        try fields.encode(isQueued, forKey: .queued)
        try fields.encode(asks, forKey: .asks)
    }
}
