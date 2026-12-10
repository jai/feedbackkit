@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Performance and isolation checks for large synthetic feedback lists: verifies off-main index construction and
/// filtering keep main-actor work per keystroke fast even with 1,000 multi-paragraph threads.
@MainActor
struct FeedbackSearchPerformanceTests {
    private static func makeSyntheticList(count: Int) -> FeedbackList {
        let areas = [
            "Alerts", "Sync", "Settings", "UI & Design", "Workspaces", "Threads", "Release & CI", "Feedback", nil,
        ]
        let baseParagraph = """
        When pulling down the list or typing quickly into the search field on mobile, the filter chips and rows \
        should stay responsive and smooth even when there are hundreds of historical requests with multi-paragraph \
        descriptions, diagnostic logs, screenshots, café unicode tokens, and release tags across several feature areas.
        """
        let body = Array(repeating: baseParagraph, count: 4).joined(separator: "\n\n")
        let threads = (0..<count).map { idx -> FeedbackThread in
            let state: FeedbackThreadAgent.State = switch idx % 5 {
            case 0: .needsYou
            case 1: .working
            default: .idle
            }
            return FeedbackThread(
                id: "fb_\(idx)",
                title: "Feedback thread #\(idx) for café sync & layout polish",
                createdAt: "2026-12-07T09:00:00Z",
                thread: nil,
                agent: FeedbackThreadAgent(
                    state: state,
                    activity: state == .working ? "Testing" : nil,
                    isQueued: false,
                    asks: state == .needsYou
                ),
                shipped: nil,
                ended: false,
                initialMessage: "\(body)\nMarker token-\(idx) detail-group-\(idx % 25)",
                isCoordinator: false,
                area: areas[idx % areas.count]
            )
        }
        return FeedbackList(threads: threads, builderOnline: true)
    }

    nonisolated private static func isCurrentlyMainThread() -> Bool {
        pthread_main_np() != 0
    }

    @Test func searchEngineExecutesFilteringOffMainThread() async {
        let ranOnMain = MainThreadFlag()
        let engine = FeedbackSearchEngine { _ in
            let onMain = Self.isCurrentlyMainThread()
            await ranOnMain.record(onMain)
        }
        let model = FeedbackRequestsModel(
            client: FeedbackHTTP().client,
            defaults: nil,
            searchEngine: engine
        )
        model.list = Self.makeSyntheticList(count: 60)
        await model.waitForSearchIndexWarm()

        model.scheduleInteractiveSearch("token-42")
        await model.waitForActiveSearch()

        #expect(await ranOnMain.wasRecorded)
        #expect(await !ranOnMain.sawMainThread)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_42"])
    }

    @Test func interactiveSearchStaysResponsiveOnLargeSyntheticList() async {
        let clock = ContinuousClock()
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = Self.makeSyntheticList(count: 1_000)
        await model.waitForSearchIndexWarm()

        let typed = "token-999"
        let keystrokes = (1...typed.count).map { String(typed.prefix($0)) }

        var totalMainActor = Duration.zero
        var worstMainActor = Duration.zero

        for query in keystrokes {
            let dispatchDuration = clock.measure {
                model.scheduleInteractiveSearch(query)
            }
            await model.waitForActiveSearch()
            let renderDuration = clock.measure {
                for filter in FeedbackStatusFilter.allCases {
                    _ = model.count(for: filter)
                }
                _ = model.displayedAvailableAreas
                _ = model.hasPendingListOrderChanges
                _ = model.showsNeedsYouSection
                _ = model.displayedNeedsYouThreads
                _ = model.displayedRemainingFeedbackThreads
                _ = model.displayedFeedbackThreads
                _ = model.selectionListSnapshot
            }
            let keyMain = dispatchDuration + renderDuration
            totalMainActor += keyMain
            if keyMain > worstMainActor {
                worstMainActor = keyMain
            }
        }

        let avgMain = totalMainActor / keystrokes.count
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_999"])
        #expect(model.count(for: .all) == 1)
        // Before pre-normalized off-main search + memoized projections, N=1,000 averaged >6,500 ms/keystroke on
        // MainActor. After the fix it stays in the low single-digit milliseconds. The caps are wall-clock backstops
        // against that regression, set well above what a shared CI runner can take for one slow sample; the
        // counters in the next test are the exact check that no search work runs on MainActor.
        #expect(avgMain < .milliseconds(50), "Average MainActor time per keystroke exceeded 50 ms: \(avgMain)")
        #expect(worstMainActor < .seconds(1), "Worst MainActor keystroke exceeded 1 s: \(worstMainActor)")
    }

    @Test func activeSearchDuringOpenThreadUpdatesAndRapidTypingStaysOffMainActor() async {
        let clock = ContinuousClock()
        let model = FeedbackRequestsModel(
            client: FeedbackHTTP().client,
            defaults: nil,
            searchDebounce: FeedbackRequestsModel.defaultInteractiveSearchDebounce
        )
        model.list = Self.makeSyntheticList(count: 1_000)
        await model.waitForSearchIndexWarm()

        // 1. Activate a search query and simulate opening a thread while search stays active.
        model.scheduleInteractiveSearch("detail-group-5")
        await model.waitForActiveSearch()
        model.isConversationPushed = true

        // Reset counters after initial search commits.
        model.searchState.diagnostics = FeedbackSearchDiagnostics()

        // 2. Simulate 5 live replies / thread status mutations while the thread is open and search stays active.
        let updateDuration = clock.measure {
            for step in 0..<5 {
                let targetID = "fb_\(step * 5)"
                _ = model.change(targetID) { current in
                    FeedbackListPartition.needsYou(current) ? current.answered() : current
                }
            }
        }
        let afterUpdates = model.searchState.diagnostics
        #expect(afterUpdates.syncMainActorIndexBuilds == 0)
        #expect(afterUpdates.syncMainActorQueryScans == 0)
        #expect(afterUpdates.areaGroupBuilds == 0)
        // The counters above are the exact check. This wall-clock cap only catches a rebuild-per-update regression
        // (seconds at N=1,000): a tight cap failed on a shared CI runner at 122 ms with every counter at zero.
        #expect(updateDuration < .seconds(1), "5 open-thread updates took \(updateDuration) on MainActor")

        // 3. Simulate a rapid 12-char typing burst (35 ms/keystroke < 120 ms debounce): must coalesce to 1 commit/diff.
        model.isConversationPushed = false
        model.searchState.diagnostics = FeedbackSearchDiagnostics()
        let phrase = "detail-group"
        let startOrderRev = model.listOrderResetRevision
        for len in 1...phrase.count {
            model.scheduleInteractiveSearch(String(phrase.prefix(len)))
            try? await Task.sleep(for: .milliseconds(35))
        }
        await model.waitForActiveSearch()
        let afterTyping = model.searchState.diagnostics
        let listDiffs = model.listOrderResetRevision - startOrderRev
        #expect(model.searchQuery == phrase)
        #expect(afterTyping.interactiveSearchCommits == 1)
        #expect(listDiffs == 1)
        #expect(afterTyping.syncMainActorIndexBuilds == 0)
        #expect(afterTyping.syncMainActorQueryScans == 0)

        // 4. Clearing search must take effect immediately with zero debounce delay.
        model.clearSearch()
        #expect(!model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.count == 1_000)
    }
}

private actor MainThreadFlag {
    private(set) var wasRecorded = false
    private(set) var sawMainThread = false

    func record(_ isMain: Bool) {
        wasRecorded = true
        if isMain {
            sawMainThread = true
        }
    }
}
