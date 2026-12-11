import XCTest

@MainActor
final class FeedbackMacSelectionUITests: XCTestCase {
    func testDefaultSidebarVisibilityAutoSelectsMostRecentAndRestoresAcrossRelaunch() {
        let app = XCUIApplication.demo()
        app.launchArguments += [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoResetSavedSelection",
        ]
        app.launch()

        // Regular width opens with sidebar visible and the most recent chat auto-selected (never blank detail).
        let newButton = app.buttons["feedback-new"].firstMatch
        XCTAssertTrue(newButton.waitForExistence(timeout: 10), "Sidebar New feedback button must be visible on launch")
        // On macOS, StaticText exposes its body words in `value` rather than `label`.
        let message = "Swiping a note to archive drops frames on older phones."
        XCTAssertTrue(
            app.staticTexts.matching(
                NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", message, message)
            ).firstMatch.waitForExistence(timeout: 10),
            "Regular width must auto-select the most recent conversation on fresh launch"
        )
        XCTAssertFalse(
            app.staticTexts["No feedback open"].exists,
            "Detail pane must not show the empty placeholder when conversations exist"
        )

        // Pick a different conversation so it persists, then relaunch without resetting and verify restoration.
        let shippedRow = app.buttons.matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", "Settings should follow dark mode")).firstMatch
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        shippedRow.click()
        XCTAssertTrue(
            app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 5),
            "Selecting a conversation opens it in the detail column"
        )

        app.terminate()
        let relaunched = XCUIApplication.demo()
        relaunched.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        relaunched.launch()

        XCTAssertTrue(relaunched.buttons["feedback-new"].firstMatch.waitForExistence(timeout: 10))
        XCTAssertTrue(
            relaunched.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 10),
            "Relaunching must restore the last selected conversation"
        )
        XCTAssertFalse(relaunched.staticTexts["No feedback open"].exists)
    }

    func testEmptyListShowsEmptyStateWithVisibleSidebar() {
        let app = XCUIApplication.demo()
        app.launchArguments += [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()",
            "-DemoResetSavedSelection", "-DemoDelayedFirstLoad", "-DemoDelayedEmptyList",
        ]
        app.launch()

        let sidebarItem = app.descendants(matching: .any)["demo-sidebar-feedback"].firstMatch
        XCTAssertTrue(sidebarItem.waitForExistence(timeout: 10))
        sidebarItem.click()

        XCTAssertTrue(
            app.descendants(matching: .any)["feedback-empty"].firstMatch.waitForExistence(timeout: 8),
            "Sidebar must remain visible and show empty list copy"
        )
        XCTAssertTrue(
            app.staticTexts["No feedback open"].firstMatch.waitForExistence(timeout: 5),
            "Empty list must show the empty detail state"
        )
    }

    func testNativeSelectionOpensTheDirectLiveConversation() {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO"]
        app.launchEnvironment["FEEDBACKKIT_LIVE_FIXTURE"] = "status"
        app.launch()
        // The thread's own row: once New is open, its unsent "New feedback" row is a `feedback-thread` too, above it.
        let row = app.buttons.matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", "Direct live feedback")).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        row.click()
        XCTAssertTrue(app.descendants(matching: .any)["feedback-cancel-pending"].firstMatch.waitForExistence(timeout: 5))
        app.buttons["feedback-new"].click()
        // A text field on the Mac.
        XCTAssertTrue(app.descendants(matching: .any)["sessionReplyField"].firstMatch.waitForExistence(timeout: 5))
        row.click()
        XCTAssertTrue(app.descendants(matching: .any)["feedback-cancel-pending"].firstMatch.waitForExistence(timeout: 5))
    }
}
