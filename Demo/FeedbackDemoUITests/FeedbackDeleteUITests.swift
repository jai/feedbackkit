import XCTest

/// Delete on iPhone (#14): with no Delete of the host's, a row's long press deletes the chat on the Worker once
/// confirmed, Recently deleted restores it, and a refused delete says why and keeps the chat.
@MainActor
final class FeedbackDeleteUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() {
        continueAfterFailure = false
        app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
    }

    func testDeleteAsksFirstAndRestoreBringsTheChatBack() throws {
        app.launch()
        let row = deleteRow()
        XCTAssertTrue(text("restore it from Recently deleted for 30 days").exists)
        screenshot("delete-confirmation")
        let show = confirmDeleteAndShowRecentlyDeleted(row)
        XCTAssertEqual(show.label, "Hide recently deleted")
        XCTAssertTrue(text("30 days left").waitForExistence(timeout: 5))
        screenshot("recently-deleted")
        app.buttons["feedback-restore"].firstMatch.tap()
        XCTAssertTrue(row.waitForExistence(timeout: 5), "the restored chat is back in the list")
        XCTAssertFalse(show.exists)
    }

    /// The Worker refuses someone who is neither the chat's sender nor an app owner.
    func testARefusedDeleteSaysWhyAndKeepsTheChat() throws {
        app.launchArguments += ["-DemoDeleteRefused"]
        app.launch()
        let row = deleteRow()
        app.sheets.buttons["Delete"].firstMatch.tap()
        XCTAssertTrue(text("Only the chat’s sender or an app owner can do that.").waitForExistence(timeout: 5))
        screenshot("delete-refused")
        app.buttons["OK"].firstMatch.tap()
        XCTAssertTrue(row.exists, "the refused chat stays in the list")
        XCTAssertFalse(app.buttons["feedback-show-deleted"].exists)
    }

    func testOwnerCanCancelThenConfirmPermanentPurge() {
        app.launch()
        let row = deleteRow()
        let recentlyDeleted = confirmDeleteAndShowRecentlyDeleted(row)
        let purge = app.buttons["feedback-purge"].firstMatch
        XCTAssertTrue(purge.waitForExistence(timeout: 5))
        screenshot("owner-purge-action")

        purge.tap()
        let alert = app.alerts.firstMatch
        XCTAssertTrue(alert.staticTexts["This permanently deletes the chat. It can’t be undone."]
            .waitForExistence(timeout: 5))
        screenshot("purge-confirmation")
        alert.buttons["Cancel"].tap()
        XCTAssertTrue(purge.waitForExistence(timeout: 5))

        purge.tap()
        alert.buttons["Purge now"].tap()
        XCTAssertTrue(recentlyDeleted.waitForNonExistence(timeout: 5))
        XCTAssertFalse(row.exists)
        screenshot("after-purge")
    }

    func testNonOwnerCanRestoreButHasNoPurgeAction() {
        app.launchArguments += ["-DemoStartAsBuilder"]
        app.launch()
        let row = deleteRow(titled: "Add a light haptic when a note saves")
        _ = confirmDeleteAndShowRecentlyDeleted(row)
        XCTAssertFalse(app.buttons["feedback-purge"].firstMatch.exists)
        screenshot("non-owner-restore-only")
        app.buttons["feedback-restore"].firstMatch.tap()
        XCTAssertTrue(row.waitForExistence(timeout: 5))
    }

    func testPurgeRefusalKeepsTheChatRestorable() {
        app.launchArguments += ["-DemoPurgeRevoked"]
        app.launch()
        let row = deleteRow()
        _ = confirmDeleteAndShowRecentlyDeleted(row)
        app.buttons["feedback-purge"].firstMatch.tap()
        app.alerts.buttons["Purge now"].tap()
        XCTAssertTrue(text("Only an app owner can purge a chat.").waitForExistence(timeout: 5))
        screenshot("purge-refused")
        app.alerts.buttons["OK"].tap()
        XCTAssertFalse(app.buttons["feedback-purge"].firstMatch.exists)
        XCTAssertTrue(app.buttons["feedback-restore"].firstMatch.exists)
    }

    private func confirmDeleteAndShowRecentlyDeleted(_ row: XCUIElement) -> XCUIElement {
        app.sheets.buttons["Delete"].firstMatch.tap()
        XCTAssertTrue(row.waitForNonExistence(timeout: 5))
        let show = app.buttons["feedback-show-deleted"]
        if !show.waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(show.waitForExistence(timeout: 5))
        show.tap()
        let restore = app.buttons["feedback-restore"].firstMatch
        if !restore.waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(restore.waitForExistence(timeout: 5))
        return show
    }

    /// Finds the row, opens its menu and taps Delete: the confirmation is up when this returns.
    private func deleteRow(titled title: String = "Export my notes as CSV") -> XCUIElement {
        // The row's button holds its title as a text of its own on iOS 26, not as its label.
        let row = app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
        if !row.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        row.press(forDuration: 1.2)
        app.buttons["Delete"].firstMatch.tap()
        XCTAssertTrue(app.sheets.buttons["Delete"].firstMatch.waitForExistence(timeout: 5))
        return row
    }

    private func text(_ part: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    private func screenshot(_ name: String) {
        let attachment = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
