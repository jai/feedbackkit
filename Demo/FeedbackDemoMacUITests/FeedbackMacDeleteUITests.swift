import XCTest

/// Delete on the Mac: a row's right-click deletes the chat on the Worker once confirmed, and Recently deleted restores
/// it (#14). A refused delete says why and keeps the chat.
final class FeedbackMacDeleteUITests: XCTestCase {
    private let title = "Export my notes as CSV"

    func testDeleteAsksFirstAndRestoreBringsTheChatBack() {
        let app = launch()
        let row = deleteRow(in: app)
        XCTAssertTrue(row.waitForNonExistence(timeout: 5), "the deleted chat left the list")
        let show = app.buttons["feedback-show-deleted"]
        XCTAssertTrue(show.waitForExistence(timeout: 5))
        show.click()
        let restore = app.buttons["feedback-restore"].firstMatch
        XCTAssertTrue(restore.waitForExistence(timeout: 5))
        restore.click()
        XCTAssertTrue(row.waitForExistence(timeout: 5), "the restored chat is back in the list")
        XCTAssertFalse(show.exists)
    }

    func testARefusedDeleteSaysWhyAndKeepsTheChat() {
        let app = launch(["-DemoDeleteRefused"])
        let row = deleteRow(in: app)
        let why = app.staticTexts.matching(NSPredicate(format: "value CONTAINS %@ OR label CONTAINS %@",
                                                       "sender or an app owner", "sender or an app owner")).firstMatch
        XCTAssertTrue(why.waitForExistence(timeout: 5))
        // OK is the alert's default button; an "OK" query also finds the Touch Bar's copy, which can't be clicked.
        app.typeKey(.return, modifierFlags: [])
        XCTAssertTrue(why.waitForNonExistence(timeout: 5), "OK closed the alert")
        XCTAssertTrue(row.exists, "the refused chat stays in the list")
        XCTAssertFalse(app.buttons["feedback-show-deleted"].exists)
    }

    private func launch(_ extra: [String] = []) -> XCUIApplication {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"] + extra
        app.launch()
        return app
    }

    /// Right-clicks the row, chooses Delete and confirms.
    private func deleteRow(in app: XCUIApplication) -> XCUIElement {
        let row = app.buttons.matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", title)).firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        row.rightClick()
        // "Delete" also names the Edit menu's item (`delete:`): the row's menu item is the other one.
        app.menuItems.matching(NSPredicate(format: "(title == %@ OR label == %@) AND identifier != %@",
                                           "Delete", "Delete", "delete:")).firstMatch.click()
        let confirm = app.buttons["thread-confirm-delete"].firstMatch
        XCTAssertTrue(confirm.waitForExistence(timeout: 5))
        confirm.click()
        return row
    }
}
