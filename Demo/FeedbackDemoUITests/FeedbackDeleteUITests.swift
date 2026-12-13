import XCTest

/// Delete on iPhone (#14): with no Delete of the host's, a row's long press deletes the chat on the Worker once
/// confirmed, Recently deleted restores it, and a refused delete says why and keeps the chat.
@MainActor
final class FeedbackDeleteUITests: XCTestCase {
    private var app: XCUIApplication!
    private let title = "Export my notes as CSV"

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
        app.sheets.buttons["Delete"].firstMatch.tap()
        XCTAssertTrue(row.waitForNonExistence(timeout: 5), "the deleted chat left the list")
        let show = app.buttons["feedback-show-deleted"]
        if !show.waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(show.waitForExistence(timeout: 5))
        XCTAssertEqual(show.label, "Recently deleted (1)")
        show.tap()
        if !text("30 days left").waitForExistence(timeout: 2) {
            app.swipeUp()
        }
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

    /// Finds the row, opens its menu and taps Delete: the confirmation is up when this returns.
    private func deleteRow() -> XCUIElement {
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
