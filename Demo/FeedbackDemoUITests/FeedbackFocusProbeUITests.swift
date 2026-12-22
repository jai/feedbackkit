import UIKit
import XCTest

/// Validation-only probe: which hardware keys turn on iPadOS keyboard focus in the Feedback split list.
@MainActor
final class FeedbackFocusProbeUITests: XCTestCase {
    func testProbeFocusKeys() throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "iPad only")
        let app = XCUIApplication.demo()
        app.launchArguments += [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoResetSavedSelection",
        ]
        app.launchEnvironment["FEEDBACKKIT_DEMO_APPEARANCE"] = "light"
        app.launch()
        let digest = app.buttons.containing(NSPredicate(format: "label == %@", "Group daily digest notes cleanly"))
            .firstMatch
        XCTAssertTrue(digest.waitForExistence(timeout: 10))
        digest.tap()
        XCTAssertTrue(app.descendants(matching: .any).matching(
            NSPredicate(format: "label CONTAINS %@", "Should the digest group notes")
        ).firstMatch.waitForExistence(timeout: 5))
        shot(app, "probe-0-tapped")
        let steps: [(String, XCUIKeyboardKey)] = [
            ("1-tab", .tab), ("2-tab", .tab), ("3-down", .downArrow), ("4-down", .downArrow), ("5-tab", .tab),
        ]
        for (name, key) in steps {
            app.typeKey(key, modifierFlags: [])
            _ = app.navigationBars.firstMatch.waitForExistence(timeout: 2)
            shot(app, "probe-\(name)")
        }
    }

    private func shot(_ app: XCUIApplication, _ name: String) {
        let focused = app.descendants(matching: .any).matching(NSPredicate(format: "hasFocus == true"))
            .allElementsBoundByIndex.map { "\($0.elementType.rawValue):\($0.label.prefix(40))" }
        print("PROBE \(name) focused=\(focused) nav=\(app.navigationBars.allElementsBoundByIndex.map(\.identifier))")
        let attachment = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
