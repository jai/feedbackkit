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
        // MainActor. After the fix it stays in the low single-digit milliseconds (generous 50 ms cap for loaded CI).
        #expect(avgMain < .milliseconds(50), "Average MainActor time per keystroke exceeded 50 ms: \(avgMain)")
        #expect(worstMainActor < .milliseconds(100), "Worst MainActor keystroke exceeded 100 ms: \(worstMainActor)")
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
