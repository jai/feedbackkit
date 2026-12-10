@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies per-app selection scoping and composition of `FeedbackSelectionPolicy` with `FeedbackRequestsModel`
/// list pinning, collapsible Area sections, scoped search, and archiving.
@MainActor
struct FeedbackSelectionScopingTests {
    @Test func perAppScopingProducesDistinctKeysAndIsolatedStores() {
        #expect(
            FeedbackSelectionStore.storageKey(appScope: "com.example.appA")
                != FeedbackSelectionStore.storageKey(appScope: "com.example.appB")
        )
        #expect(
            FeedbackSelectionStore.storageKey(appScope: "com.example.appA")
                == "FeedbackKit.lastSelectedChat.com.example.appA"
        )
        #expect(
            FeedbackSelectionStore.resolvedAppScope(
                appKey: "custom-app", keepScope: "acct", bundleIdentifier: "com.example.bundle"
            ) == "custom-app"
        )
        #expect(
            FeedbackSelectionStore.resolvedAppScope(
                appKey: nil, keepScope: "default", bundleIdentifier: "com.example.bundle"
            ) == "com.example.bundle"
        )
        #expect(
            FeedbackSelectionStore.resolvedAppScope(
                appKey: nil, keepScope: "account-2", bundleIdentifier: "com.example.bundle"
            ) == "com.example.bundle.account-2"
        )

        let backing = SharedMemoryBox()
        let appA = FeedbackRequestsModel(
            client: FeedbackHTTP().client, defaults: nil, appKey: "app-a", selectionStore: backing.store(for: "app-a")
        )
        let appB = FeedbackRequestsModel(
            client: FeedbackHTTP().client, defaults: nil, appKey: "app-b", selectionStore: backing.store(for: "app-b")
        )

        appA.persistSelectedChatID("chat_alpha")
        appB.persistSelectedChatID("chat_beta")
        #expect(appA.savedSelectedChatID == "chat_alpha")
        #expect(appB.savedSelectedChatID == "chat_beta")

        appA.clearSavedSelection()
        #expect(appA.savedSelectedChatID == nil)
        #expect(appB.savedSelectedChatID == "chat_beta")
    }

    @Test func snapshotComposesWithCollapsedAreasSearchAndArchiving() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [
                makeThread(id: "t-alerts", title: "Alert layout", area: "Alerts", asks: false),
                makeThread(id: "t-settings", title: "Theme toggle", area: "Settings", asks: false),
            ],
            builderOnline: true
        )
        model.hasReadList = true
        model.groupByArea = true
        model.toggleAreaCollapsed("Alerts")
        #expect(model.selectionListSnapshot.displayedVisibleUserIDs == ["t-settings", "t-alerts"])
        #expect(
            FeedbackSelectionPolicy.resolveSavedOrFallback(savedID: nil, list: model.selectionListSnapshot)
                == .thread("t-settings")
        )

        let openState = FeedbackSelectionPolicy.State(
            selection: .thread("t-settings"), origin: .user, columnVisibility: .all, autoCollapsedOverlay: false
        )
        model.searchQuery = "Alert"
        let duringSearch = FeedbackSelectionPolicy.reduce(
            state: openState,
            context: .init(sizeClass: .regular, presentation: .beside, savedID: "t-settings", list: model.selectionListSnapshot),
            action: .reconcile
        )
        #expect(duringSearch.state.selection == .thread("t-settings"))

        model.clearSearch()
        model.groupByArea = false
        model.archive("t-settings")
        let afterArchive = FeedbackSelectionPolicy.reduce(
            state: openState,
            context: .init(sizeClass: .regular, presentation: .beside, savedID: "t-settings", list: model.selectionListSnapshot),
            action: .reconcile
        )
        #expect(afterArchive.state.selection == .thread("t-alerts"))

        model.archive("t-alerts")
        let afterEmpty = FeedbackSelectionPolicy.reduce(
            state: .init(selection: .thread("t-alerts"), origin: .user, columnVisibility: .detailOnly, autoCollapsedOverlay: true),
            context: .init(sizeClass: .regular, presentation: .overlay, savedID: "t-alerts", list: model.selectionListSnapshot),
            action: .reconcile
        )
        #expect(afterEmpty.state.selection == nil)
        #expect(afterEmpty.state.columnVisibility == .all)
        #expect(afterEmpty.shouldEnsureSidebarVisible)
    }

    @Test func snapshotRespectsPinnedListPresentationOrderWithPendingApplyPill() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [
                makeThread(id: "t1", title: "First", area: nil, asks: false),
                makeThread(id: "t2", title: "Second", area: nil, asks: false),
            ],
            builderOnline: true
        )
        model.hasReadList = true
        model.pinCurrentPresentation()
        // Background refresh prepends a new row: presentation stays pinned until user applies pending order.
        model.list = FeedbackList(
            threads: [
                makeThread(id: "t-new", title: "Arrived later", area: nil, asks: false),
                makeThread(id: "t1", title: "First", area: nil, asks: false),
                makeThread(id: "t2", title: "Second", area: nil, asks: false),
            ],
            builderOnline: true
        )
        #expect(model.hasPendingListOrderChanges)
        #expect(model.selectionListSnapshot.displayedVisibleUserIDs == ["t1", "t2"])
        #expect(
            FeedbackSelectionPolicy.resolveSavedOrFallback(savedID: nil, list: model.selectionListSnapshot)
                == .thread("t1")
        )
        model.applyPendingListOrder()
        #expect(!model.hasPendingListOrderChanges)
        #expect(model.selectionListSnapshot.displayedVisibleUserIDs == ["t-new", "t1", "t2"])
    }

    @Test func needsYouIsItsOwnPartitionAndTheFallbackIsTheMostRecentChat() {
        let working = FeedbackThread(
            id: "t-working", title: "Building feature", createdAt: "2026-12-08T11:00:00Z", thread: nil,
            agent: FeedbackThreadAgent(state: .working, activity: "Testing", isQueued: false, asks: false),
            shipped: nil, ended: false, initialMessage: "Building", isCoordinator: false, area: nil
        )
        let nonAskingReply = FeedbackThread(
            id: "t-non-asking", title: "Closed without asking", createdAt: "2026-12-08T10:30:00Z", thread: nil,
            agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: false),
            shipped: nil, ended: false, initialMessage: "Closed", isCoordinator: false, area: nil
        )
        let waitingQuestion = FeedbackThread(
            id: "t-needs-reply", title: "Ready for decision", createdAt: "2026-12-08T10:00:00Z", thread: nil,
            agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true),
            shipped: nil, ended: false, initialMessage: "Ready", isCoordinator: false, area: nil
        )
        #expect(FeedbackListPartition.needsYou(waitingQuestion))
        #expect(!FeedbackListPartition.needsYou(nonAskingReply))
        #expect(!FeedbackListPartition.needsYou(working))

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(threads: [working, nonAskingReply, waitingQuestion], builderOnline: true)
        model.hasReadList = true

        #expect(model.selectionListSnapshot.displayedNeedsYouIDs == ["t-needs-reply"])
        #expect(
            FeedbackSelectionPolicy.resolveSavedOrFallback(savedID: nil, list: model.selectionListSnapshot)
                == .thread("t-working")
        )
    }

    /// A message from either side makes a chat the most recent; where none has one, the last made is.
    @Test func theMostRecentChatIsTheOneWithTheNewestMessage() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.hasReadList = true
        func mostRecent(_ threads: FeedbackThread...) -> String? {
            model.list = FeedbackList(threads: threads, builderOnline: true)
            return model.selectionListSnapshot.mostRecentID
        }
        let asks = dated("asks", made: "01", asks: true)
        #expect(mostRecent(asks, dated("new", made: "03"), dated("old", made: "02")) == "new")
        #expect(mostRecent(asks, dated("new", made: "03"), dated("answered", made: "02", agent: "04")) == "answered")
        #expect(mostRecent(asks, dated("wrote", made: "02", sent: "05"), dated("answered", made: "02", agent: "04")) == "wrote")
        #expect(mostRecent(dated("asks", made: "01", agent: "06", asks: true), dated("new", made: "03")) == "asks")
        #expect(mostRecent(dated("first", made: "03"), dated("second", made: "03")) == "first")
        #expect(mostRecent() == nil)
    }

    private func dated(
        _ id: String, made: String, agent: String? = nil, sent: String? = nil, asks: Bool = false
    ) -> FeedbackThread {
        func day(_ day: String) -> String { "2026-12-\(day)T10:00:00Z" }
        return FeedbackThread(
            id: id, title: id, createdAt: day(made), thread: nil,
            agent: FeedbackThreadAgent(state: asks ? .needsYou : .idle, activity: nil, isQueued: false, asks: asks),
            shipped: nil, ended: false, initialMessage: nil, isCoordinator: false, area: nil,
            lastAgentAt: agent.map(day), lastSentAt: sent.map(day)
        )
    }

    private func makeThread(id: String, title: String, area: String?, asks: Bool) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: "2026-12-08T10:00:00Z",
            thread: nil,
            agent: asks
                ? FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
                : FeedbackThreadAgent(state: .idle),
            shipped: nil,
            ended: false,
            initialMessage: title,
            isCoordinator: false,
            area: area
        )
    }
}

private final class SharedMemoryBox: @unchecked Sendable {
    var values: [String: String] = [:]

    func store(for scope: String) -> FeedbackSelectionStore {
        let key = FeedbackSelectionStore.storageKey(appScope: scope)
        return FeedbackSelectionStore(
            load: { self.values[key] },
            save: { self.values[key] = $0 }
        )
    }
}
