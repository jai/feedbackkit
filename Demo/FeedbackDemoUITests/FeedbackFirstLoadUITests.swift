import XCTest

/// Verifies cold first-visit behavior inside a native iOS tab container: shows a loading state while the initial fetch
/// is in flight, renders rows immediately when the fetch lands (with no pending-order pill and without switching tabs),
/// shows the empty state for a genuinely empty result, and surfaces an inline error with Retry when the first fetch fails.
@MainActor
final class FeedbackFirstLoadUITests: XCTestCase {
    func testColdFirstVisitShowsLoadingThenPopulatesImmediatelyWithoutLeavingScreen() {
        let release = "com.jaigovindani.feedbackkit.demo.release-first-load.\(UUID().uuidString)"
        let app = launch(
            extraArgs: ["-DemoDelayedFirstLoad", "-DemoHoldFirstLoad"],
            environment: ["FEEDBACKDEMO_FIRST_LOAD_RELEASE": release]
        )

        enterFeedbackTab(in: app)

        let loading = app.descendants(matching: .any)["feedback-list-loading"].firstMatch
        XCTAssertTrue(loading.waitForExistence(timeout: 10), "cold first visit must show a loading state while fetching")
        screenshot("ios-first-load-loading")
        // The demo holds the fetch until now, so the loading state cannot end before the test has seen it.
        releaseFirstLoad(release)

        let firstRow = row("Confirm reminder digest schedule", in: app)
        XCTAssertTrue(firstRow.waitForExistence(timeout: 8), "rows must appear immediately when the first fetch completes")
        XCTAssertTrue(row("Keep sidebar width across relaunches", in: app).waitForExistence(timeout: 3))
        XCTAssertTrue(row("Follow system appearance in settings", in: app).waitForExistence(timeout: 3))
        XCTAssertTrue(loading.waitForNonExistence(timeout: 3), "loading indicator clears once rows arrive")
        XCTAssertFalse(
            app.buttons["feedback-list-order-update"].firstMatch.exists,
            "first population of an empty presentation must never show a pending-apply pill"
        )
        screenshot("ios-first-load-loaded")
    }

    func testColdFirstVisitTracksReplacedModelWithoutSwitchingTabs() {
        let app = launch(extraArgs: ["-DemoDelayedFirstLoad", "-DemoDelayedEmptyList", "-DemoDelayedSwapModel"])

        enterFeedbackTab(in: app)

        let firstRow = row("Confirm reminder digest schedule", in: app)
        XCTAssertTrue(
            firstRow.waitForExistence(timeout: 8),
            "replacing the externally owned model on first visit must load rows without switching tabs"
        )
        XCTAssertFalse(app.buttons["feedback-list-order-update"].firstMatch.exists)
    }

    func testColdFirstVisitGenuineEmptyShowsEmptyState() {
        let app = launch(extraArgs: ["-DemoDelayedFirstLoad", "-DemoDelayedEmptyList"])

        enterFeedbackTab(in: app)

        let empty = app.descendants(matching: .any)["feedback-empty"].firstMatch
        XCTAssertTrue(empty.waitForExistence(timeout: 8), "genuinely empty fetch must render the empty state")
        XCTAssertFalse(app.descendants(matching: .any)["feedback-list-loading"].firstMatch.exists)
        screenshot("ios-first-load-empty")
    }

    func testColdFirstVisitFailureShowsErrorWithRetryAndRecoversInPlace() {
        let app = launch(extraArgs: ["-DemoDelayedFirstLoad", "-DemoDelayedFailOnce"])

        enterFeedbackTab(in: app)

        let retry = app.buttons["feedback-list-retry"].firstMatch
        XCTAssertTrue(retry.waitForExistence(timeout: 8), "failed first fetch must surface a Retry control")
        XCTAssertTrue(app.descendants(matching: .any)["feedback-list-error"].firstMatch.exists)
        screenshot("ios-first-load-error")

        retry.tap()

        let firstRow = row("Confirm reminder digest schedule", in: app)
        XCTAssertTrue(firstRow.waitForExistence(timeout: 8), "tapping Retry must load the feedback list in place")
        XCTAssertFalse(app.descendants(matching: .any)["feedback-list-error"].firstMatch.exists)
    }

    /// Lets the demo's held first fetch finish (`-DemoHoldFirstLoad`, see `DemoFirstLoadGate`).
    private func releaseFirstLoad(_ name: String) {
        CFNotificationCenterPostNotification(
            CFNotificationCenterGetDarwinNotifyCenter(),
            CFNotificationName(name as CFString),
            nil,
            nil,
            true
        )
    }

    private func launch(extraArgs: [String], environment: [String: String] = [:]) -> XCUIApplication {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"] + extraArgs
        app.launchEnvironment.merge(environment) { _, new in new }
        app.launch()
        XCTAssertTrue(app.descendants(matching: .any)["demo-home-screen"].firstMatch.waitForExistence(timeout: 10))
        return app
    }

    private func enterFeedbackTab(in app: XCUIApplication) {
        let tab = app.tabBars.buttons["Feedback"].firstMatch
        XCTAssertTrue(tab.waitForExistence(timeout: 5), "Feedback tab must exist in the host tab bar")
        tab.tap()
    }

    private func row(_ title: String, in app: XCUIApplication) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }

    private func screenshot(_ name: String) {
        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            try? shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name).png"))
        }
    }
}
