import UIKit
import XCTest

/// A host that keeps Feedback's place itself (`-DemoHostNavigation`): a new conversation and its unsent words survive
/// another tab, its views made again and another connection, and a tap on the tab while it shows goes to the list.
@MainActor
final class FeedbackHostNavigationUITests: XCTestCase {
    private static let words = "Bigger clock"
    private var app: XCUIApplication!

    override func setUp() {
        continueAfterFailure = false
        app = XCUIApplication.demo()
        app.launchArguments = [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoResetSavedSelection",
            "-DemoHostNavigation",
        ]
        app.launch()
    }

    func testANewConversationStaysUnderAnotherTabRemadeViewsAndAnotherConnection() async {
        let field = startNewFeedback()
        tab("Home").tap()
        for change in ["demo-remake", "demo-reconnect"] {
            let button = app.buttons[change].firstMatch
            XCTAssertTrue(button.waitForExistence(timeout: 5))
            button.tap()
        }
        tab("Feedback").tap()
        XCTAssertTrue(field.waitForExistence(timeout: 5), "the conversation is still open")
        let draftLost = XCTNSPredicateExpectation(
            predicate: NSPredicate(format: "exists == NO OR value != %@", Self.words),
            object: field
        )
        draftLost.isInverted = true
        let result = await XCTWaiter.fulfillment(of: [draftLost], timeout: 3)
        XCTAssertEqual(result, .completed, "the conversation keeps its unsent words")
    }

    func testBackAndASecondTapOnTheTabGoToTheList() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom == .pad, "a wide layout keeps its list beside the conversation")
        let list = app.buttons["feedback-new"].firstMatch
        let field = startNewFeedback()
        tab("Feedback").tap()
        XCTAssertTrue(list.waitForExistence(timeout: 5))
        XCTAssertTrue(field.waitForNonExistence(timeout: 5), "a tap on the tab while it shows pops its conversation")

        let row = app.buttons.containing(NSPredicate(format: "label == %@", "Settings should follow dark mode")).firstMatch
        if !row.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(row.waitForExistence(timeout: 5))
        row.tap()
        let header = app.descendants(matching: .any)["feedback-shipped-header"].firstMatch
        XCTAssertTrue(header.waitForExistence(timeout: 5), "a row opens its conversation on the host's stack")
        app.navigationBars.buttons.element(boundBy: 0).tap()
        XCTAssertTrue(header.waitForNonExistence(timeout: 5))
        XCTAssertTrue(list.isHittable, "Back shows the list")
    }

    private func startNewFeedback() -> XCUIElement {
        let new = app.buttons["feedback-new"].firstMatch
        XCTAssertTrue(new.waitForExistence(timeout: 10))
        new.tap()
        let field = app.textViews["sessionReplyField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5), "a new conversation opens")
        field.tap()
        field.typeText(Self.words)
        // The keyboard covers the tab bar; dragging the conversation down into it puts it away.
        let keyboard = app.keyboards.firstMatch
        if keyboard.exists {
            let window = app.windows.firstMatch
            window.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.35))
                .press(forDuration: 0.05, thenDragTo: window.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.95)))
            XCTAssertTrue(keyboard.waitForNonExistence(timeout: 5), "the keyboard goes away")
        }
        return field
    }

    private func tab(_ name: String) -> XCUIElement {
        app.tabBars.buttons[name].firstMatch.exists ? app.tabBars.buttons[name].firstMatch : app.buttons[name].firstMatch
    }
}
