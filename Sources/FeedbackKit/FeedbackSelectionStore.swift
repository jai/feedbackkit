import Foundation

/// Persists the last selected feedback chat identifier, scoped per host app so distinct apps or accounts never share
/// one global key.
struct FeedbackSelectionStore: Sendable {
    let load: @Sendable () -> String?
    let save: @Sendable (String?) -> Void

    static let keyPrefix = "FeedbackKit.lastSelectedChat."

    /// Canonical `UserDefaults` key scoped to a host app or account identifier.
    static func storageKey(appScope: String?) -> String {
        let trimmed = appScope?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let scope = trimmed.isEmpty ? "default" : trimmed
        return "\(keyPrefix)\(scope)"
    }

    /// Resolves the per-app scope key from an explicit app key, an optional keep scope name, and the host bundle ID.
    static func resolvedAppScope(
        appKey: String? = nil,
        keepScope: String? = nil,
        bundleIdentifier: String? = Bundle.main.bundleIdentifier
    ) -> String {
        let explicit = appKey?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !explicit.isEmpty {
            return explicit
        }
        let bundle = bundleIdentifier?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let keep = keepScope?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        switch (bundle.isEmpty, keep.isEmpty || keep == "default") {
        case (false, true):
            return bundle
        case (false, false):
            return "\(bundle).\(keep)"
        case (true, false):
            return keep
        case (true, true):
            return "default"
        }
    }

    /// Default `UserDefaults`-backed store scoped to the resolved host app/account key.
    static func make(defaults: UserDefaults?, appKey: String?, keepScope: String?) -> FeedbackSelectionStore {
        let scope = resolvedAppScope(
            appKey: appKey,
            keepScope: keepScope,
            bundleIdentifier: defaults == nil ? nil : Bundle.main.bundleIdentifier
        )
        return userDefaults(defaults, appScope: scope)
    }

    /// Default `UserDefaults`-backed store scoped to `appScope`.
    static func userDefaults(_ defaults: UserDefaults?, appScope: String) -> FeedbackSelectionStore {
        guard let defaults else {
            return FeedbackSelectionStore(load: { nil }, save: { _ in })
        }
        let key = storageKey(appScope: appScope)
        // UserDefaults is thread-safe for concurrent reads and writes.
        nonisolated(unsafe) let storage = defaults
        return FeedbackSelectionStore(
            load: {
                let raw = storage.string(forKey: key)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                return raw.isEmpty ? nil : raw
            },
            save: { value in
                let trimmed = value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                if trimmed.isEmpty {
                    storage.removeObject(forKey: key)
                } else {
                    storage.set(trimmed, forKey: key)
                }
            }
        )
    }
}

extension FeedbackRequestsModel {
    /// Creates a feedback model whose persisted state (such as last selected conversation) is explicitly scoped to
    /// `appKey` (falling back to the host bundle identifier and optional `FeedbackKeep` scope when `appKey` is nil).
    public convenience init(client: FeedbackClient, keep: FeedbackKeep?, appKey: String?) {
        self.init(client: client, keep: keep, appKey: appKey, outbox: nil)
    }

    /// As `init(client:keep:appKey:)`, with messages waiting in `outbox` (nil: beside `keep`).
    public convenience init(client: FeedbackClient, keep: FeedbackKeep?, appKey: String?, outbox: FeedbackOutbox?) {
        self.init(
            client: client,
            defaults: .standard,
            build: Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String,
            keep: client.samples == nil ? keep : nil,
            appKey: appKey,
            keepScope: keep?.scopeName,
            outbox: client.samples == nil ? outbox : .memory,
            searchDebounce: Self.defaultInteractiveSearchDebounce
        )
    }

    /// Last selected feedback chat identifier persisted for this app scope.
    var savedSelectedChatID: String? {
        selectionStore.load()
    }

    /// Persists the last selected feedback chat identifier under this app scope.
    func persistSelectedChatID(_ id: String?) {
        selectionStore.save(id)
    }

    /// Clears the persisted last-selected feedback chat identifier for this app scope.
    public func clearSavedSelection() {
        selectionStore.save(nil)
    }

    /// Live projection of the visible and available feedback list used by `FeedbackSelectionPolicy`, composing with
    /// `FeedbackListPartition` ("Needs you" single source of truth), `FeedbackListPresentation` pinning, collapsible
    /// Feature Area sections, active filters, and client-side search.
    var selectionListSnapshot: FeedbackSelectionPolicy.ListSnapshot {
        let needsYouIDs = showsNeedsYouSection ? displayedNeedsYouThreads.map(\.id) : []
        let remainingVisibleIDs: [String]
        if isIssueMode {
            remainingVisibleIDs = displayedFeedbackThreads.map(\.id)
        } else if groupByArea {
            let groups = displayedRemainingGroupedFeedbackThreads
            let expanded = groups.filter { !isAreaEffectivelyCollapsed($0.id) }.flatMap { $0.threads.map(\.id) }
            let collapsed = groups.filter { isAreaEffectivelyCollapsed($0.id) }.flatMap { $0.threads.map(\.id) }
            remainingVisibleIDs = expanded + collapsed
        } else {
            remainingVisibleIDs = displayedRemainingFeedbackThreads.map(\.id)
        }
        return FeedbackSelectionPolicy.ListSnapshot(
            displayedNeedsYouIDs: needsYouIDs,
            displayedVisibleUserIDs: remainingVisibleIDs,
            allUserThreadIDs: Set(feedbackThreads.map(\.id)),
            coordinatorThreadID: coordinatorThread?.id,
            startedUnlistedIDs: Set(startedUnlisted.keys).subtracting(archived),
            mostRecentID: mostRecentID(among: needsYouIDs + remainingVisibleIDs),
            isIssueMode: isIssueMode,
            hasActiveSearch: hasActiveSearchQuery,
            hasLoadedList: hasReadList || !list.threads.isEmpty
        )
    }

    /// The chat of `ids` with the newest message, from either side, or else made last; the first listed where two match.
    private func mostRecentID(among ids: [String]) -> String? {
        let dates = Dictionary(feedbackThreads.map { ($0.id, Self.lastActivity(of: $0)) }, uniquingKeysWith: max)
        let newest = ids.compactMap { dates[$0] }.max()
        return newest.flatMap { newest in ids.first { dates[$0] == newest } }
    }

    private static func lastActivity(of thread: FeedbackThread) -> Date {
        [thread.lastAgentAt, thread.lastSentAt, thread.createdAt]
            .compactMap { FeedbackUnreadPolicy.parseISO8601($0) }.max() ?? .distantPast
    }
}
