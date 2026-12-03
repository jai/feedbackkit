import XCTest

/// Verifies the status filter bar and pinned Coordinator chat in the macOS split-view sidebar.
@MainActor
final class FeedbackMacFilterAndCoordinatorUITests: XCTestCase {
    func testFilterBarAndPinnedCoordinatorWorkInMacSidebar() {
        let app = XCUIApplication()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launch()

        let pinned = app.buttons["feedback-coordinator-row"].firstMatch
        XCTAssertTrue(pinned.waitForExistence(timeout: 10))

        let needsYou = app.buttons["feedback-filter-needs_you"].firstMatch
        XCTAssertTrue(needsYou.waitForExistence(timeout: 5))
        needsYou.click()

        let digestRow = app.buttons.matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", "Group daily digest notes cleanly")).firstMatch
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))

        let shippedRow = app.buttons.matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", "Settings should follow dark mode")).firstMatch
        XCTAssertFalse(shippedRow.exists)

        pinned.click()
        let field = app.descendants(matching: .any)["sessionReplyField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))

        app.buttons["feedback-filter-all"].firstMatch.click()
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        XCTAssertTrue(field.exists, "changing status filters keeps the open Coordinator chat visible")

        let groupToggle = app.buttons["feedback-group-by-area"].firstMatch
        XCTAssertTrue(groupToggle.waitForExistence(timeout: 5))
        groupToggle.click()
        XCTAssertTrue(app.descendants(matching: .any)["feedback-area-section-threads"].firstMatch.waitForExistence(timeout: 5))
        groupToggle.click()
    }
}
