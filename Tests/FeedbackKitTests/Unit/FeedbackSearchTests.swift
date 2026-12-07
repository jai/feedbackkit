@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Verifies client-side feedback list search matching (title, normalized Feature Area, initial message preview;
/// case/diacritic-insensitive) and its composition with pinning, pending-order updates, Needs you, and collapsed
/// Feature Area sections.
@MainActor
struct FeedbackSearchTests {
    private let stamp = "2026-12-07T09:00:00Z"

    private func thread(
        _ id: String,
        title: String,
        area: String? = nil,
        initialMessage: String? = nil,
        agent: FeedbackThreadAgent? = nil,
        shipped: FeedbackShipped? = nil,
        isCoordinator: Bool = false
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: stamp,
            thread: nil,
            agent: agent,
            shipped: shipped,
            ended: false,
            initialMessage: initialMessage,
            isCoordinator: isCoordinator,
            area: area
        )
    }

    private func sampleThreads() -> [FeedbackThread] {
        [
            thread(
                "fb_asking",
                title: "Group café digest notes cleanly",
                area: "Alerts",
                initialMessage: "Should the daily summary group notes by folder or by date?",
                agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
            ),
            thread(
                "fb_sync",
                title: "Increase sync button tap target",
                area: "Sync",
                initialMessage: "Bump the toolbar icon tap area to 44 pt for one-handed use.",
                agent: FeedbackThreadAgent(state: .working, activity: "Testing")
            ),
            thread(
                "fb_dark",
                title: "Settings should follow dark mode",
                area: "Settings",
                initialMessage: "The preferences screen stays bright white in dark appearance.",
                agent: FeedbackThreadAgent(state: .idle)
            ),
            thread(
                "fb_csv",
                title: "Export my notes as CSV",
                area: nil,
                initialMessage: "Add a quick spreadsheet export option in the toolbar.",
                agent: FeedbackThreadAgent(state: .idle)
            ),
            thread(
                "fb_coord",
                title: "Coordinator",
                area: nil,
                initialMessage: "Persistent coordinator conversation.",
                isCoordinator: true
            ),
        ]
    }

    @Test func matchesTitleAreaAndPreviewCaseAndDiacriticInsensitively() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(threads: sampleThreads(), builderOnline: true)

        // Whitespace-only query stays inactive and returns all individual feedback threads.
        model.searchQuery = "   \n\t "
        #expect(!model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_asking", "fb_sync", "fb_dark", "fb_csv"])

        // Title match, case- and diacritic-insensitive ("CAFE" matches "café").
        model.searchQuery = "CAFE"
        #expect(model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_asking"])
        #expect(model.needsYouFeedbackThreads.map(\.id) == ["fb_asking"])
        #expect(model.remainingFeedbackThreads.isEmpty)

        // Normalized Feature Area match ("Sync" normalizes to "Stability").
        model.searchQuery = "stability"
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_sync"])
        #expect(model.needsYouFeedbackThreads.isEmpty)

        // Initial message preview match (phrase not in title or area).
        model.searchQuery = "44 pt"
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_sync"])

        // Cross-field multi-token match ("settings bright" matches area + initialMessage).
        model.searchQuery = "settings bright"
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_dark"])

        // Unmatched query returns zero results while preserving underlying threads.
        model.searchQuery = "nonexistent-needle"
        #expect(model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.isEmpty)
        #expect(model.displayedFeedbackThreads.isEmpty)
        #expect(model.feedbackThreads.count == 4)

        // Clearing search restores the full list immediately.
        model.clearSearch()
        #expect(!model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_asking", "fb_sync", "fb_dark", "fb_csv"])
    }

    @Test func searchComposesWithStatusAndAreaFiltersAndUpdatesCounts() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(threads: sampleThreads(), builderOnline: true)

        model.searchQuery = "toolbar"
        // Matches fb_sync ("toolbar icon") and fb_csv ("toolbar").
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_sync", "fb_csv"])
        #expect(model.count(for: .all) == 2)
        #expect(model.count(for: .working) == 1)
        #expect(model.count(for: .needsYou) == 0)

        model.statusFilter = .working
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_sync"])

        model.areaFilter = "Settings"
        #expect(model.filteredFeedbackThreads.isEmpty)
    }

    @Test func searchRevealsMatchesInsideCollapsedAreaSectionsAndRestoresCollapseOnClear() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(threads: sampleThreads(), builderOnline: true)
        model.groupByArea = true

        // Collapse Settings and Stability sections.
        model.toggleAreaCollapsed("settings")
        model.toggleAreaCollapsed("stability")
        #expect(model.isAreaCollapsed("settings"))
        #expect(model.isAreaEffectivelyCollapsed("settings"))
        #expect(model.isAreaEffectivelyCollapsed("stability"))

        // Searching for a thread inside collapsed Settings expands it for display without mutating collapsedAreas.
        model.searchQuery = "dark mode"
        #expect(model.hasActiveSearchQuery)
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Settings"])
        #expect(model.displayedRemainingGroupedFeedbackThreads.first?.threads.map(\.id) == ["fb_dark"])
        #expect(model.isAreaCollapsed("settings"), "user collapse preference stays stored while searching")
        #expect(!model.isAreaEffectivelyCollapsed("settings"), "collapsed section expands during active search")
        #expect(!model.isAreaEffectivelyCollapsed("stability"))

        // Clearing the search query restores the user's original collapsed sections cleanly.
        model.clearSearch()
        #expect(!model.hasActiveSearchQuery)
        #expect(model.isAreaCollapsed("settings"))
        #expect(model.isAreaEffectivelyCollapsed("settings"))
        #expect(model.isAreaEffectivelyCollapsed("stability"))
        #expect(model.displayedRemainingGroupedFeedbackThreads.map(\.title) == ["Settings", "Stability", "Other"])
    }

    @Test func searchComposesWithListPresentationPinningAndPendingApplyPill() async {
        let initial = FeedbackList(
            threads: [
                thread("fb_1", title: "Sync toolbar icon", area: "Sync", initialMessage: "Enlarge sync tap target"),
                thread("fb_2", title: "Dark mode settings", area: "Settings", initialMessage: "Follow system theme"),
            ],
            builderOnline: true
        )
        let withUnrelatedNew = FeedbackList(
            threads: [
                thread("fb_3", title: "Export CSV", area: "Threads", initialMessage: "Download spreadsheet"),
                thread("fb_1", title: "Sync toolbar icon", area: "Sync", initialMessage: "Enlarge sync tap target"),
                thread("fb_2", title: "Dark mode settings", area: "Settings", initialMessage: "Follow system theme"),
            ],
            builderOnline: true
        )
        let withMatchingNew = FeedbackList(
            threads: [
                thread("fb_4", title: "Sync retry indicator", area: "Sync", initialMessage: "Show retry progress"),
                thread("fb_3", title: "Export CSV", area: "Threads", initialMessage: "Download spreadsheet"),
                thread("fb_1", title: "Sync toolbar icon", area: "Sync", initialMessage: "Enlarge sync tap target"),
                thread("fb_2", title: "Dark mode settings", area: "Settings", initialMessage: "Follow system theme"),
            ],
            builderOnline: true
        )

        let worker = ScriptedSearchConnection(lists: [initial, withUnrelatedNew, withMatchingNew])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        await model.refresh()

        model.searchQuery = "sync"
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)

        // Background refresh adding a non-matching thread does not surface a spurious pending-apply pill.
        await model.refresh()
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)

        // Background refresh adding a matching thread keeps current search results pinned and shows "List updated".
        await model.refresh()
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(model.hasPendingListOrderChanges)
        #expect(model.pendingListUpdateLabel == "List updated")

        // Applying pending updates reveals the newly matching thread in order.
        model.applyPendingListOrder()
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_4", "fb_1"])
        #expect(!model.hasPendingListOrderChanges)

        // Clearing search resets pinning immediately so the full refreshed list appears with no stale pill.
        model.clearSearch()
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_4", "fb_3", "fb_1", "fb_2"])
        #expect(!model.hasPendingListOrderChanges)
    }

    @Test func coldFirstLoadPopulatesImmediatelyEvenWhenSearchQueryMatchesArrivingRows() async {
        let loaded = FeedbackList(
            threads: [
                thread("fb_1", title: "Sync button size", area: "Sync"),
                thread("fb_2", title: "Dark mode", area: "Settings"),
            ],
            builderOnline: true
        )
        let worker = ScriptedSearchConnection(lists: [loaded])
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: worker), defaults: nil)
        model.searchQuery = "sync"

        await model.ensureInitialLoad()

        #expect(model.hasReadList)
        #expect(model.displayedFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(!model.hasPendingListOrderChanges)
    }
}

private actor ScriptedSearchConnection: FeedbackConnection {
    private var lists: [FeedbackList]
    private var cursor = 0

    init(lists: [FeedbackList]) {
        self.lists = lists
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        let index = min(cursor, max(0, lists.count - 1))
        cursor += 1
        guard let answer = lists[index] as? Answer else {
            throw URLError(.cannotDecodeContentData)
        }
        return answer
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        throw URLError(.unsupportedURL)
    }
}
