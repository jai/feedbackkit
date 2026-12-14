import UIKit
import XCTest

/// Verifies:
/// 1. Pulling the Feedback list down (partial pull and full pull-to-refresh) never slides the search field over the
///    status/area filter pills.
/// 2. Scrolling or tapping non-interactive space dismisses the search keyboard while keeping search text intact.
/// 3. With the search keyboard open, tapping a matching result row opens that conversation on the very first tap.
/// 4. The window-scoped tap recognizer detaches on disappear and never interferes with host UI outside FeedbackKit.
@MainActor
final class FeedbackSearchPullAndKeyboardUITests: XCTestCase {
    private let softwareKeyboardArgs = [
        "-AutomaticMinimizationEnabled", "NO",
        "-UIKeyboardAutomaticMinimizationEnabled", "NO",
    ]

    override func setUp() {
        continueAfterFailure = false
    }

    func testPullToRefreshNeverOverlapsSearchFieldAndFilterPills() throws {
        let scenarioArg = ProcessInfo.processInfo.environment["FEEDBACKDEMO_PTR_SCENARIO"] ?? "-DemoDelayedFirstLoad"
        let app = launchDemo(arguments: [scenarioArg, "-DemoPullToRefreshProbe"])
        openFeedbackSectionIfNeeded(in: app)

        let searchField = app.searchFields.firstMatch
        let statusBar = app.descendants(matching: .any)["feedback-status-filter-bar"].firstMatch
        let areaBar = app.descendants(matching: .any)["feedback-area-filter-bar"].firstMatch
        let list = app.collectionViews.firstMatch
        XCTAssertTrue(statusBar.waitForExistence(timeout: 12), "status filter bar should appear once list loads")
        XCTAssertTrue(searchField.waitForExistence(timeout: 5), "built-in search field should exist")
        XCTAssertTrue(list.waitForExistence(timeout: 5), "feedback list collection view should exist")

        assertSearchAboveStatusBar(searchField, statusBar, phase: "resting")

        // Partial pull (~110pt) then full pull-to-refresh (~520pt); DemoPullToRefreshProbe samples every frame.
        pullDownList(in: app, list: list, belowY: areaBar.snapshotFrame?.maxY ?? statusBar.frame.maxY, distance: 120)
        pullDownList(in: app, list: list, belowY: areaBar.snapshotFrame?.maxY ?? statusBar.frame.maxY, distance: 520)

        let metrics = app.descendants(matching: .any)["demo-ptr-metrics"].firstMatch
        XCTAssertTrue(metrics.waitForExistence(timeout: 5), "pull-to-refresh metrics probe should report live geometry")
        let summary = (metrics.value as? String) ?? metrics.label
        let parsed = parsePullMetrics(summary)
        XCTAssertGreaterThanOrEqual(parsed.pull, 45, "list must have pulled down meaningfully (\(summary))")
        XCTAssertTrue(parsed.refreshed, "pull-to-refresh must have activated UIRefreshControl (\(summary))")
        XCTAssertLessThanOrEqual(
            parsed.overlap,
            1.0,
            "Search field must never overlap status filter pills at any pull distance (\(summary))"
        )
    }

    func testSearchKeyboardDismissesOnScrollAndTapOutsideAndOpensRowOnFirstTap() async {
        let app = launchDemo(arguments: ["-DemoScrollStability"] + softwareKeyboardArgs)

        let searchField = app.searchFields.firstMatch
        let list = app.collectionViews.firstMatch
        XCTAssertTrue(searchField.waitForExistence(timeout: 10), "built-in search field should exist")
        XCTAssertTrue(list.waitForExistence(timeout: 5), "feedback list should exist")

        await verifyScrollDismissesSearchKeyboard(in: app, searchField: searchField, list: list)
        await verifyTapOutsideAndFirstTapRowOpen(in: app, searchField: searchField, list: list)
    }

    func testWindowTapRecognizerCleansUpOnDisappearAndIsolatesHostControls() async {
        let app = launchDemo(arguments: ["-DemoSearchHostShell", "-DemoSearchExternal"] + softwareKeyboardArgs)

        let hostField = app.textFields["demo-host-search-field"].firstMatch
        XCTAssertTrue(hostField.waitForExistence(timeout: 10), "external host search field should render")

        hostField.tap()
        hostField.typeText("dark mode")
        let keyboardVisible = await waitForKeyboard(in: app, visible: true, timeout: 6)
        XCTAssertTrue(keyboardVisible)

        let darkRow = row(in: app, title: "Settings should follow dark mode")
        let syncRow = row(in: app, title: "Increase sync button tap target")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
        XCTAssertTrue(syncRow.waitForNonExistence(timeout: 5))

        // Host Clear button sits outside FeedbackKit's bounds: tapping it must fire cleanly on first tap.
        let hostClear = app.buttons["demo-host-search-clear"].firstMatch
        XCTAssertTrue(hostClear.waitForExistence(timeout: 5) && hostClear.isHittable)
        hostClear.tap()
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5), "host clear button outside FeedbackKit must work on first tap")

        // Dismiss the external host keyboard so the bottom tab bar is uncovered before switching tabs.
        hostField.typeText("\n")
        _ = await waitForKeyboard(in: app, visible: false, timeout: 4)

        // Leave Feedback tab (detaching the window recognizer on disappear) and verify Home screen works cleanly.
        app.tabBars.buttons["Home"].firstMatch.tap()
        let homeLabel = app.descendants(matching: .any)["demo-home-screen"].firstMatch
        XCTAssertTrue(homeLabel.waitForExistence(timeout: 5))

        // Return to Feedback tab and confirm list & search stay responsive.
        app.tabBars.buttons["Feedback"].firstMatch.tap()
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
    }
}

private extension FeedbackSearchPullAndKeyboardUITests {
    func launchDemo(arguments: [String]) -> XCUIApplication {
        let app = XCUIApplication.demo()
        app.launchArguments += [
            "-liveWorkerEnabled", "NO",
            "-FeedbackKit.archivedThreads", "()",
        ] + arguments
        if let appearance = ProcessInfo.processInfo.environment["FEEDBACKKIT_DEMO_APPEARANCE"] {
            app.launchEnvironment["FEEDBACKKIT_DEMO_APPEARANCE"] = appearance
        }
        if let captureDir = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            app.launchEnvironment["FEEDBACKDEMO_PTR_CAPTURE_DIR"] = captureDir
        }
        app.launch()
        return app
    }

    private func parsePullMetrics(_ summary: String) -> (pull: Double, refreshed: Bool, overlap: Double) {
        var values: [String: Double] = [:]
        for part in summary.split(separator: " ") {
            let pair = part.split(separator: "=", maxSplits: 1)
            if pair.count == 2, let number = Double(pair[1]) {
                values[String(pair[0])] = number
            }
        }
        return (values["pull"] ?? 0, (values["refresh"] ?? 0) >= 1, values["overlap"] ?? 0)
    }

    private func openFeedbackSectionIfNeeded(in app: XCUIApplication) {
        let feedbackTab = app.tabBars.buttons["Feedback"].firstMatch
        if feedbackTab.waitForExistence(timeout: 3) {
            feedbackTab.tap()
            return
        }
        let feedbackButton = app.buttons["Feedback"].firstMatch
        if feedbackButton.waitForExistence(timeout: 3) {
            feedbackButton.tap()
            return
        }
        let sidebarFeedback = app.descendants(matching: .any)["demo-sidebar-feedback"].firstMatch
        if sidebarFeedback.waitForExistence(timeout: 3) {
            sidebarFeedback.tap()
        }
    }

    private func pullDownList(
        in app: XCUIApplication,
        list: XCUIElement,
        belowY headerBottom: CGFloat,
        distance: CGFloat
    ) {
        let window = app.windows.firstMatch
        let startY = min(list.frame.maxY - 60, headerBottom + 32)
        let endY = min(window.frame.maxY - 40, startY + distance)
        let start = window.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: list.frame.midX, dy: startY))
        let end = window.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: list.frame.midX, dy: endY))
        start.press(forDuration: 0.05, thenDragTo: end, withVelocity: .default, thenHoldForDuration: 0.15)
    }

    private func assertSearchAboveStatusBar(
        _ searchField: XCUIElement,
        _ statusBar: XCUIElement,
        phase: String
    ) {
        assertFramesDisjoint(searchFrame: searchField.frame, statusFrame: statusBar.frame, phase: phase)
    }

    private func assertFramesDisjoint(
        searchFrame: CGRect,
        statusFrame: CGRect,
        phase: String
    ) {
        XCTAssertLessThanOrEqual(
            searchFrame.maxY,
            statusFrame.minY + 1.0,
            "During \(phase), search field (\(searchFrame)) must not overlap status filter pills (\(statusFrame))"
        )
    }

    private func verifyScrollDismissesSearchKeyboard(
        in app: XCUIApplication,
        searchField: XCUIElement,
        list: XCUIElement
    ) async {
        searchField.tap()
        searchField.typeText("a")
        let keyboardVisible = await waitForKeyboard(in: app, visible: true, timeout: 6)
        XCTAssertTrue(keyboardVisible, "tapping Search feedback must raise the software keyboard")
        let viewportSettled = await list.waitForStableFrame(timeout: 5)
        XCTAssertTrue(viewportSettled, "the list viewport settles before calculating the drag")
        screenshot("search-keyboard-up")

        let topLimit = scrollableTopLimit(in: app, list: list)
        let keyboardTop = app.keyboards.firstMatch.frame.minY
        let clearBottom = min(list.frame.maxY - 24, keyboardTop - 48)
        XCTAssertGreaterThan(clearBottom - topLimit, 60, "list viewport above keyboard must be scrollable")
        // Stay clear of iPadOS's keyboard shortcut/glass bezel above keyboard.frame.minY while dragging the list.
        let bottomLimit = topLimit + (clearBottom - topLimit) * 0.72

        let window = app.windows.firstMatch
        let dragFrom = window.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: list.frame.midX, dy: bottomLimit))
        let dragTo = window.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: list.frame.midX, dy: topLimit))
        dragFrom.press(forDuration: 0.05, thenDragTo: dragTo)

        let keyboardDismissed = await waitForKeyboard(in: app, visible: false, timeout: 6)
        XCTAssertTrue(keyboardDismissed, "scrolling the Feedback list after searching must dismiss the keyboard")
        XCTAssertEqual(searchField.value as? String, "a", "scrolling to dismiss keyboard must preserve search query")
        screenshot("search-keyboard-dismissed")
    }

    private func verifyTapOutsideAndFirstTapRowOpen(
        in app: XCUIApplication,
        searchField: XCUIElement,
        list: XCUIElement
    ) async {
        searchField.tap()
        let keyboardVisible = await waitForKeyboard(in: app, visible: true, timeout: 6)
        XCTAssertTrue(keyboardVisible)
        await clearAndType(in: app, searchField: searchField, text: "compact")

        let targetRow = row(in: app, title: "Add compact density option for tablets")
        XCTAssertTrue(targetRow.waitForExistence(timeout: 5), "matching search result row should appear")

        let topLimit = scrollableTopLimit(in: app, list: list)
        let keyboardTop = app.keyboards.firstMatch.frame.minY
        let tapPoint = nonInteractiveTapPoint(
            in: app, list: list, targetRow: targetRow, topLimit: topLimit, keyboardTop: keyboardTop
        )
        app.windows.firstMatch.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: tapPoint.x, dy: tapPoint.y))
            .tap()

        let keyboardDismissed = await waitForKeyboard(in: app, visible: false, timeout: 6)
        XCTAssertTrue(keyboardDismissed, "tapping non-interactive list space must dismiss the search keyboard")
        XCTAssertTrue(targetRow.exists, "tap-outside dismissal must preserve search results")

        // Re-focus search so keyboard is UP, then tap matching result row ONCE -> opens conversation on FIRST tap.
        searchField.tap()
        let keyboardReopened = await waitForKeyboard(in: app, visible: true, timeout: 6)
        XCTAssertTrue(keyboardReopened)
        XCTAssertTrue(targetRow.waitForExistence(timeout: 5) && targetRow.isHittable)
        targetRow.tap()

        let conversationMessage = app.descendants(matching: .any)
            .matching(NSPredicate(format: "label CONTAINS %@", "standard and compact list row spacing"))
            .firstMatch
        XCTAssertTrue(
            conversationMessage.waitForExistence(timeout: 6),
            "tapping a search result row while the search keyboard is open must open the conversation on the FIRST tap"
        )
    }

    private func scrollableTopLimit(in app: XCUIApplication, list: XCUIElement) -> CGFloat {
        let areaBar = app.descendants(matching: .any)["feedback-area-filter-bar"].firstMatch
        let statusBar = app.descendants(matching: .any)["feedback-status-filter-bar"].firstMatch
        let headerBottom = areaBar.snapshotFrame?.maxY ?? statusBar.snapshotFrame?.maxY ?? list.frame.minY
        return max(list.frame.minY + 12, headerBottom + 16)
    }

    private func nonInteractiveTapPoint(
        in app: XCUIApplication,
        list: XCUIElement,
        targetRow: XCUIElement,
        topLimit: CGFloat,
        keyboardTop: CGFloat
    ) -> CGPoint {
        let sectionHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        if let headerFrame = sectionHeader.snapshotFrame,
           headerFrame.minY >= topLimit,
           headerFrame.maxY <= keyboardTop - 8 {
            return CGPoint(x: headerFrame.midX, y: headerFrame.midY)
        }
        let emptyY = min(keyboardTop - 24, targetRow.frame.maxY + 40)
        XCTAssertGreaterThan(emptyY, targetRow.frame.maxY + 8, "empty list area below row must exist")
        return CGPoint(x: list.frame.midX, y: emptyY)
    }

    private func waitForKeyboard(in app: XCUIApplication, visible: Bool, timeout: TimeInterval) async -> Bool {
        await waitForUICondition(timeout: timeout) { self.isSoftwareKeyboardVisible(in: app) == visible }
    }

    private func isSoftwareKeyboardVisible(in app: XCUIApplication) -> Bool {
        guard let frame = app.keyboards.firstMatch.snapshotFrame,
              let windowFrame = app.windows.firstMatch.snapshotFrame
        else {
            return false
        }
        return frame.height > 120 && frame.minY < windowFrame.maxY - 20
    }

    private func clearAndType(in app: XCUIApplication, searchField: XCUIElement, text: String) async {
        let clear = searchField.buttons["Clear text"].firstMatch
        if clear.exists, clear.isHittable {
            clear.tap()
            searchField.tap()
            _ = await waitForKeyboard(in: app, visible: true, timeout: 4)
        } else if let current = searchField.value as? String, !current.isEmpty {
            searchField.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: current.count))
        }
        searchField.typeText(text)
    }

    private func row(in app: XCUIApplication, title: String) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }

    private func screenshot(_ name: String) {
        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            try? FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)
            let suffix = ProcessInfo.processInfo.environment["FEEDBACKKIT_DEMO_APPEARANCE"].map { "-\($0)" } ?? ""
            try? shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name)\(suffix).png"))
        }
    }
}
