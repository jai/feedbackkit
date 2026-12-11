import XCTest

/// Verifies the composer Model Chooser chip in the macOS FeedbackDemo split view.
@MainActor
final class FeedbackMacModelChooserUITests: XCTestCase {
    func testModelChooserChipSelectsModelAndHidesInIssueModeOnMac() {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launch()

        let compose = app.buttons["feedback-new"].firstMatch
        XCTAssertTrue(compose.waitForExistence(timeout: 10))
        compose.click()

        let chooser = app.descendants(matching: .any)["feedback-model-chooser"].firstMatch
        XCTAssertTrue(chooser.waitForExistence(timeout: 5), "Model chooser chip must appear in macOS composer")
        XCTAssertEqual(chooser.value as? String, "Auto")
        chooser.click()

        let opusItem = app.menuItems.matching(NSPredicate(format: "title CONTAINS %@", "Claude Opus")).firstMatch
        if opusItem.waitForExistence(timeout: 5) {
            opusItem.click()
        } else {
            let fallback = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Claude Opus")).firstMatch
            XCTAssertTrue(fallback.waitForExistence(timeout: 5))
            fallback.click()
        }

        XCTAssertEqual(chooser.value as? String, "Claude Opus")

        let everyoneButton = app.radioButtons["Everyone else"].firstMatch
        if everyoneButton.exists {
            everyoneButton.click()
        } else {
            app.buttons["Everyone else"].firstMatch.click()
        }
        compose.click()
        XCTAssertFalse(
            app.descendants(matching: .any)["feedback-model-chooser"].firstMatch.exists,
            "Model chooser must be hidden in public GitHub issue mode on macOS"
        )
    }
}
