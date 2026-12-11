import Foundation

/// Pure policy deciding whether a feedback thread carries an unread non-asking agent reply.
///
/// Threads that are ended, actively working, or explicitly asking (`FeedbackListPartition.needsYou`) do not show a
/// separate unread dot (open questions already carry the prominent amber "Needs you" badge). A non-asking reply is
/// unread when its `lastAgentAt` timestamp is at least as recent as `lastSentAt` (so replies sent from another device
/// clear it automatically) and strictly newer than both the per-thread read watermark and the device's initial upgrade
/// baseline.
enum FeedbackUnreadPolicy {
    static func isUnread(
        thread: FeedbackThread,
        readAt: Date?,
        baselineAt: Date?
    ) -> Bool {
        guard !thread.ended,
              !FeedbackListPartition.needsYou(thread),
              thread.agent?.state != .working
        else {
            return false
        }
        guard let agentDate = parseISO8601(thread.lastAgentAt) else {
            return false
        }
        if let sentDate = parseISO8601(thread.lastSentAt), sentDate > agentDate {
            return false
        }
        if let readAt, agentDate <= readAt {
            return false
        }
        if let baselineAt, agentDate <= baselineAt {
            return false
        }
        return true
    }

    static func latestAgentDate(in threads: [FeedbackThread]) -> Date? {
        threads.compactMap { parseISO8601($0.lastAgentAt) }.max()
    }

    static func parseISO8601(_ raw: String?) -> Date? {
        guard let trimmed = raw?.trimmingCharacters(in: .whitespacesAndNewlines), !trimmed.isEmpty else {
            return nil
        }
        if let fractional = try? Date(
            trimmed,
            strategy: Date.ISO8601FormatStyle(includingFractionalSeconds: true)
        ) {
            return fractional
        }
        return try? Date(trimmed, strategy: .iso8601)
    }
}

/// Persisted per-app read watermarks and upgrade baseline for unread non-asking agent replies.
struct FeedbackUnreadState: Equatable, Sendable {
    var readAtByThread: [String: Date] = [:]
    var baselineAt: Date?
}

struct FeedbackUnreadStore: Sendable {
    let load: @Sendable () -> FeedbackUnreadState
    let save: @Sendable (FeedbackUnreadState) -> Void
    /// True for real persisted `UserDefaults` stores so upgrading onto existing history seeds a baseline instead of
    /// flooding every historical thread with an unread dot.
    let seedsBaselineOnFirstLoad: Bool

    static let readAtPrefix = "FeedbackKit.unreadReadAt."
    static let baselinePrefix = "FeedbackKit.unreadBaselineAt."

    static func make(defaults: UserDefaults?, appKey: String?, keepScope: String?) -> FeedbackUnreadStore {
        let scope = FeedbackSelectionStore.resolvedAppScope(
            appKey: appKey,
            keepScope: keepScope,
            bundleIdentifier: defaults == nil ? nil : Bundle.main.bundleIdentifier
        )
        return userDefaults(defaults, appScope: scope)
    }

    static func userDefaults(_ defaults: UserDefaults?, appScope: String) -> FeedbackUnreadStore {
        guard let defaults else {
            return FeedbackUnreadStore(
                load: { FeedbackUnreadState() },
                save: { _ in },
                seedsBaselineOnFirstLoad: false
            )
        }
        let trimmed = appScope.trimmingCharacters(in: .whitespacesAndNewlines)
        let scope = trimmed.isEmpty ? "default" : trimmed
        let readKey = "\(readAtPrefix)\(scope)"
        let baselineKey = "\(baselinePrefix)\(scope)"
        nonisolated(unsafe) let storage = defaults
        return FeedbackUnreadStore(
            load: {
                let rawMap = storage.dictionary(forKey: readKey) as? [String: Double] ?? [:]
                let readAtByThread = rawMap.mapValues { Date(timeIntervalSince1970: $0) }
                let baselineAt: Date? = if storage.object(forKey: baselineKey) != nil {
                    Date(timeIntervalSince1970: storage.double(forKey: baselineKey))
                } else {
                    nil
                }
                return FeedbackUnreadState(readAtByThread: readAtByThread, baselineAt: baselineAt)
            },
            save: { state in
                let encoded = state.readAtByThread.mapValues(\.timeIntervalSince1970)
                if encoded.isEmpty {
                    storage.removeObject(forKey: readKey)
                } else {
                    storage.set(encoded, forKey: readKey)
                }
                if let baseline = state.baselineAt {
                    storage.set(baseline.timeIntervalSince1970, forKey: baselineKey)
                } else {
                    storage.removeObject(forKey: baselineKey)
                }
            },
            seedsBaselineOnFirstLoad: true
        )
    }
}

extension FeedbackRequestsModel {
    /// True when `thread` has a non-asking agent reply the sender has not opened or answered yet.
    public func isUnread(_ thread: FeedbackThread) -> Bool {
        FeedbackUnreadPolicy.isUnread(
            thread: thread,
            readAt: unreadState.readAtByThread[thread.id],
            baselineAt: unreadState.baselineAt
        )
    }

    /// Marks `threadID`'s latest agent reply as read on this device.
    public func markRead(_ threadID: String) {
        let agentDate = list.threads
            .first(where: { $0.id == threadID })
            .flatMap { FeedbackUnreadPolicy.parseISO8601($0.lastAgentAt) }
        let watermark = max(agentDate ?? now(), unreadState.readAtByThread[threadID] ?? .distantPast)
        guard unreadState.readAtByThread[threadID] != watermark else {
            return
        }
        unreadState.readAtByThread[threadID] = watermark
        unreadStore.save(unreadState)
    }

    /// Clears persisted per-thread unread watermarks and upgrade baseline for this app scope.
    public func clearUnreadState() {
        unreadState = FeedbackUnreadState()
        unreadStore.save(unreadState)
    }

    /// Drops the read watermarks of chats the Worker no longer lists (#42), so the map holds live chats only. Called
    /// with each full list read; a chat that comes back later starts from the upgrade baseline.
    func pruneUnreadWatermarks(toLive threads: [FeedbackThread]) {
        let live = Set(threads.map(\.id))
        let pruned = unreadState.readAtByThread.filter { live.contains($0.key) }
        guard pruned.count != unreadState.readAtByThread.count else {
            return
        }
        unreadState.readAtByThread = pruned
        unreadStore.save(unreadState)
    }

    /// Seeds the initial baseline watermark once on first persisted list load containing `lastAgentAt` timestamps so
    /// existing history does not flood with unread dots on upgrade, while all subsequent agent replies light up.
    func seedUnreadBaselineIfNeeded(from threads: [FeedbackThread]) {
        guard unreadStore.seedsBaselineOnFirstLoad,
              unreadState.baselineAt == nil,
              unreadState.readAtByThread.isEmpty,
              let latest = FeedbackUnreadPolicy.latestAgentDate(in: threads)
        else {
            return
        }
        unreadState.baselineAt = latest
        unreadStore.save(unreadState)
    }
}
