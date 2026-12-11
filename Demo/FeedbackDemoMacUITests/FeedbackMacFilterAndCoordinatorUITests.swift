import XCTest

/// Verifies the status filter bar and pinned Coordinator chat in the macOS split-view sidebar.
@MainActor
final class FeedbackMacFilterAndCoordinatorUITests: XCTestCase {
    func testFilterBarAndPinnedCoordinatorWorkInMacSidebar() {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launch()

        let pinned = app.buttons["feedback-coordinator-row"].firstMatch
        XCTAssertTrue(pinned.waitForExistence(timeout: 10))

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 5), "Needs you top section appears in macOS sidebar")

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

        let allArea = app.buttons["feedback-area-filter-all"].firstMatch
        let stabilityArea = app.buttons["feedback-area-filter-stability"].firstMatch
        let otherArea = app.buttons["feedback-area-filter-other"].firstMatch
        XCTAssertTrue(allArea.waitForExistence(timeout: 5))
        XCTAssertTrue(stabilityArea.exists)
        XCTAssertTrue(otherArea.exists)

        let groupToggle = app.buttons["feedback-group-by-area"].firstMatch
        XCTAssertTrue(groupToggle.waitForExistence(timeout: 5))
        groupToggle.click()

        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 5), "Needs you top section stays visible in By area mode")
        XCTAssertFalse(
            app.buttons["feedback-area-section-alerts"].firstMatch.exists,
            "Alerts item bubbles into Needs you without duplicating as a lower Area section"
        )

        let settingsSection = app.buttons["feedback-area-section-settings"].firstMatch
        let stabilitySection = app.buttons["feedback-area-section-stability"].firstMatch
        let threadsSection = app.buttons["feedback-area-section-threads"].firstMatch
        let otherSection = app.buttons["feedback-area-section-other"].firstMatch
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        XCTAssertTrue(stabilitySection.waitForExistence(timeout: 5))
        XCTAssertLessThan(needsYouHeader.frame.minY, settingsSection.frame.minY)
        XCTAssertLessThan(settingsSection.frame.minY, stabilitySection.frame.minY)

        // Collapse Settings and Stability in the macOS sidebar so Threads and Other sit clearly within the window.
        settingsSection.click()
        XCTAssertTrue(shippedRow.waitForNonExistence(timeout: 5))
        stabilitySection.click()

        XCTAssertTrue(threadsSection.waitForExistence(timeout: 5))
        XCTAssertTrue(otherSection.waitForExistence(timeout: 5))
        XCTAssertLessThan(stabilitySection.frame.minY, threadsSection.frame.minY)
        XCTAssertLessThan(threadsSection.frame.minY, otherSection.frame.minY)

        // Expand Settings back and confirm its row returns cleanly.
        settingsSection.click()
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        stabilitySection.click()

        groupToggle.click()
    }
}
