import UIKit
import XCTest

/// Verifies the FeedbackKit composer Model Chooser chip across Light/Dark appearances, selection state updates,
/// sending with a pinned model, and automatic hiding in public issue mode.
@MainActor
final class FeedbackModelChooserUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
    }

    private func launch(appearance: String) {
        app = XCUIApplication()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launchEnvironment["FEEDBACKKIT_DEMO_APPEARANCE"] = appearance
        app.launch()
    }

    func testModelChooserSelectsModelPersistsAcrossSendAndHidesInIssueMode() throws {
        for appearance in ["light", "dark"] {
            launch(appearance: appearance)

            let compose = app.buttons["feedback-new"].firstMatch
            XCTAssertTrue(compose.waitForExistence(timeout: 10), "\(appearance): New feedback button must appear")
            compose.tap()

            let chooser = app.buttons["feedback-model-chooser"].firstMatch
            XCTAssertTrue(chooser.waitForExistence(timeout: 5), "\(appearance): Model chooser chip must appear in composer")
            XCTAssertEqual(chooser.value as? String, "Auto")
            screenshot("model-chooser-auto-\(appearance)")

            chooser.tap()
            let opusOption = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Claude Opus")).firstMatch
            XCTAssertTrue(opusOption.waitForExistence(timeout: 5), "\(appearance): Claude Opus menu option must exist")
            opusOption.tap()

            XCTAssertTrue(
                chooser.waitForExistence(timeout: 5),
                "\(appearance): Model chooser chip stays visible after picking Claude Opus"
            )
            XCTAssertEqual(chooser.value as? String, "Claude Opus")
            screenshot("model-chooser-pinned-\(appearance)")

            if appearance == "light" {
                let field = app.textViews["sessionReplyField"]
                XCTAssertTrue(field.waitForExistence(timeout: 5))
                field.tap()
                field.typeText("Audit dark mode borders")
                app.buttons["sessionReplySend"].tap()
                XCTAssertTrue(
                    app.staticTexts["Audit dark mode borders"].waitForExistence(timeout: 10),
                    "Sent message should appear in the conversation"
                )
                XCTAssertEqual(chooser.value as? String, "Claude Opus", "Pinned model should persist on the started thread")

                app.navigationBars.buttons.element(boundBy: 0).tap()
                app.segmentedControls["demo-role"].buttons["Everyone else"].tap()
                app.buttons["feedback-new"].firstMatch.tap()
                XCTAssertTrue(app.textViews["sessionReplyField"].waitForExistence(timeout: 5))
                XCTAssertFalse(
                    app.buttons["feedback-model-chooser"].firstMatch.exists,
                    "Model chooser must be hidden in public GitHub issue mode"
                )
            }
            app.terminate()
        }
    }

    private func screenshot(_ name: String) {
        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            do {
                try shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name).png"))
            } catch {
                XCTFail("Could not write screenshot \(name): \(error)")
            }
        }
    }
}
