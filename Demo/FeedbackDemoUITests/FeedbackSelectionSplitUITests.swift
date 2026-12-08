import UIKit
import XCTest

/// Verifies default sidebar visibility, non-blank regular-width detail auto-selection/restoration, and compact phone
/// list-first landing (never auto-pushing into a conversation).
@MainActor
final class FeedbackSelectionSplitUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
        app = XCUIApplication()
    }

    func testRegularWidthShowsSidebarAutoSelectsTopNeedsYouAndRestoresSavedSelection() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "Regular-width split check requires iPad")
        app.launchArguments = [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()",
            "-DemoResetSavedSelection", "-DemoSearchHostShell",
        ]
        app.launch()

        // Sidebar is visible by default (never collapsed) and detail is non-blank (top Needs you auto-selected).
        let newButton = app.buttons["feedback-new"].firstMatch
        XCTAssertTrue(newButton.waitForExistence(timeout: 10), "Sidebar must be visible on initial regular-width entry")
        XCTAssertTrue(newButton.isHittable, "Sidebar controls must be immediately interactive on entry")
        XCTAssertFalse(
            app.staticTexts["No feedback open"].exists,
            "Detail pane must not show empty placeholder when chats exist"
        )
        let digestAnswer = app.staticTexts.matching(
            NSPredicate(format: "label CONTAINS %@", "Should the digest group notes by folder or by date?")
        ).firstMatch
        XCTAssertTrue(digestAnswer.waitForExistence(timeout: 10), "Top Needs you conversation must be open in detail")

        // Select a different conversation to persist it, then relaunch and confirm it restores with sidebar visible.
        let shippedRow = row("Settings should follow dark mode")
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        shippedRow.tap()
        XCTAssertTrue(
            app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 5),
            "Selected conversation should open in the detail pane"
        )

        app.terminate()
        app.launchArguments = ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoSearchHostShell"]
        app.launch()

        XCTAssertTrue(newButton.waitForExistence(timeout: 10), "Sidebar must remain visible on relaunch")
        XCTAssertTrue(newButton.isHittable, "Sidebar must be interactive on relaunch")
        XCTAssertTrue(
            app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 10),
            "Persisted conversation must restore automatically on regular-width relaunch"
        )
        XCTAssertFalse(app.staticTexts["No feedback open"].exists)
    }

    func testCompactPhoneLandsOnListEvenWhenSavedSelectionExists() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom == .pad, "Compact stack landing test runs on iPhone")
        app.launchArguments = [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoResetSavedSelection",
        ]
        app.launch()

        // Fresh launch lands on the list (no auto-push).
        let newButton = app.buttons["feedback-new"].firstMatch
        XCTAssertTrue(newButton.waitForExistence(timeout: 10), "Compact iPhone must land on the feedback list")
        XCTAssertFalse(
            app.textViews["sessionReplyField"].firstMatch.exists,
            "Compact iPhone must not auto-push into a conversation on launch"
        )

        // Open a conversation so its ID is persisted, then relaunch and verify compact still lands on the list.
        let shippedRow = row("Settings should follow dark mode")
        if !shippedRow.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        shippedRow.tap()
        XCTAssertTrue(app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 5))

        app.terminate()
        app.launchArguments = ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launch()

        XCTAssertTrue(newButton.waitForExistence(timeout: 10), "Compact relaunch must still land on the feedback list")
        XCTAssertFalse(
            app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.exists,
            "Compact iPhone must never auto-push a saved chat on relaunch"
        )
    }

    private func row(_ title: String) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }
}
