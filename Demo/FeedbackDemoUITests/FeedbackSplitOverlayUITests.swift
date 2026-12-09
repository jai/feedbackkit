import UIKit
import XCTest

/// Verifies `FeedbackRequestsView`'s split-view sidebar behavior on iPad:
/// - In portrait / narrow overlay split mode (e.g. iPad mini portrait), tapping New or picking a conversation
///   dismisses the sidebar overlay so the detail pane and composer keyboard are never dimmed or buried behind it.
/// - In wider side-by-side split mode (e.g. iPad 11"/13" or landscape), the sidebar remains visible beside the detail.
@MainActor
final class FeedbackSplitOverlayUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
        app = XCUIApplication()
        app.launchArguments += [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoResetSavedSelection",
        ]
    }

    func testNewFeedbackDismissesOverlaySidebarOnPortraitSplit() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "Split-view overlay test requires iPad")
        app.launch()

        let screen = app.windows.firstMatch.frame
        let isOverlayWidth = screen.width - 375 < 440

        // On initial entry, the sidebar is visible and the top "Needs you" chat is auto-selected (never blank detail).
        let newButton = app.buttons["feedback-new"].firstMatch
        XCTAssertTrue(newButton.waitForExistence(timeout: 10), "New feedback button should be visible on entry")
        XCTAssertTrue(newButton.isHittable, "New feedback button should be hittable on entry")
        XCTAssertFalse(
            app.staticTexts["No feedback open"].exists,
            "Detail pane should not show empty placeholder when chats exist"
        )
        screenshot(isOverlayWidth ? "after-overlay-1-initial" : "after-beside-1-initial")

        if isOverlayWidth {
            // Tapping the already auto-selected top row in overlay mode must still dismiss the sidebar.
            let topNeedsYou = row("Group daily digest notes cleanly")
            XCTAssertTrue(topNeedsYou.waitForExistence(timeout: 5))
            topNeedsYou.tap()
            XCTAssertTrue(
                waitForSidebarDismissed(newButton: newButton, timeout: 5),
                "Overlay sidebar must dismiss when tapping the already-selected conversation"
            )
            openSidebar()
            XCTAssertTrue(newButton.waitForExistence(timeout: 5) && newButton.isHittable)
        }

        newButton.tap()
        let field = app.textViews["sessionReplyField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5), "New feedback composer should appear")

        if isOverlayWidth {
            verifyOverlayDismissal(newButton: newButton, field: field)
        } else {
            verifySideBySidePersistence(newButton: newButton, field: field)
        }
    }

    private func verifyOverlayDismissal(newButton: XCUIElement, field: XCUIElement) {
        XCTAssertTrue(waitForSidebarDismissed(newButton: newButton, timeout: 5),
                      "Overlay sidebar must dismiss after tapping New")
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5),
                      "Composer keyboard should focus after the overlay sidebar dismisses")
        XCTAssertTrue(field.isHittable, "Composer field should be unobstructed and hittable")
        screenshot("after-overlay-2-new-dismissed")

        // Re-open the sidebar overlay via the system sidebar button and pick an existing thread.
        openSidebar()
        XCTAssertTrue(newButton.waitForExistence(timeout: 5) && newButton.isHittable,
                      "Sidebar overlay should reopen when tapping the sidebar toggle")
        screenshot("after-overlay-3-sidebar-reopened")

        let shippedRow = row("Settings should follow dark mode")
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        shippedRow.tap()
        XCTAssertTrue(app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 5),
                      "Selected conversation should open in the detail pane")
        XCTAssertTrue(waitForSidebarDismissed(newButton: newButton, timeout: 5),
                      "Overlay sidebar must dismiss after selecting an existing conversation")
        screenshot("after-overlay-4-thread-dismissed")

        // Re-open sidebar again and tap New a second time (reusing the unsent draft).
        openSidebar()
        XCTAssertTrue(newButton.waitForExistence(timeout: 5) && newButton.isHittable)
        newButton.tap()
        XCTAssertTrue(waitForSidebarDismissed(newButton: newButton, timeout: 5),
                      "Overlay sidebar must dismiss when tapping New again to reuse an unsent draft")
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5),
                      "Composer should focus again after reusing the unsent draft")
        screenshot("after-overlay-5-new-reused-dismissed")

        // Re-open sidebar and tap Coordinator (also an unsent chat before first message).
        openSidebar()
        let coordinatorRow = app.buttons["feedback-coordinator-row"].firstMatch
        XCTAssertTrue(coordinatorRow.waitForExistence(timeout: 5))
        let allChip = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "All")).firstMatch
        if let chipFrame = allChip.snapshotFrame,
           let rowFrame = coordinatorRow.snapshotFrame,
           rowFrame.minY < chipFrame.maxY + 60 {
            app.collectionViews.firstMatch.swipeDown()
        }
        XCTAssertTrue(coordinatorRow.waitForExistence(timeout: 5) && coordinatorRow.isHittable)
        coordinatorRow.tap()
        XCTAssertTrue(waitForSidebarDismissed(newButton: newButton, timeout: 5),
                      "Overlay sidebar must dismiss after tapping Coordinator")
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5),
                      "Coordinator composer should focus after the overlay sidebar dismisses")
        screenshot("after-overlay-6-coordinator-dismissed")
    }

    private func verifySideBySidePersistence(newButton: XCUIElement, field: XCUIElement) {
        XCTAssertTrue(newButton.exists && newButton.isHittable,
                      "Side-by-side sidebar must stay visible after tapping New")
        XCTAssertTrue(field.isHittable, "Composer must remain hittable in side-by-side mode")
        screenshot("after-beside-2-new")

        let shippedRow = row("Settings should follow dark mode")
        XCTAssertTrue(shippedRow.waitForExistence(timeout: 5))
        shippedRow.tap()
        XCTAssertTrue(app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(newButton.exists && newButton.isHittable,
                      "Side-by-side sidebar must stay visible after selecting a conversation")
        screenshot("after-beside-3-thread")
    }

    private func waitForSidebarDismissed(newButton: XCUIElement, timeout: TimeInterval) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if isSidebarDismissed(newButton: newButton) {
                return true
            }
            RunLoop.current.run(until: Date().addingTimeInterval(0.1))
        }
        return isSidebarDismissed(newButton: newButton)
    }

    private func isSidebarDismissed(newButton: XCUIElement) -> Bool {
        guard let frame = newButton.snapshotFrame else { return true }
        return frame.isEmpty || frame.maxX <= 1 || !newButton.isHittable
    }

    private func openSidebar() {
        let sidebarToggle = app.navigationBars.buttons.matching(
            NSPredicate(format: "label CONTAINS[c] 'Sidebar' OR label CONTAINS[c] 'Feedback'")
        ).firstMatch
        if sidebarToggle.waitForExistence(timeout: 3), sidebarToggle.isHittable {
            sidebarToggle.tap()
            return
        }
        let firstBarButton = app.navigationBars.buttons.element(boundBy: 0)
        XCTAssertTrue(firstBarButton.waitForExistence(timeout: 3), "Sidebar toggle button should exist in detail bar")
        firstBarButton.tap()
    }

    private func row(_ title: String) -> XCUIElement {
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
