import UIKit
import XCTest

/// Walks the demo's main flows on iPhone: each role's chats, a send the mock agent answers, and the issue notice.
/// With `FEEDBACKDEMO_SCREENSHOTS` set (pass `TEST_RUNNER_FEEDBACKDEMO_SCREENSHOTS=<folder>`), it also writes the
/// README's screenshots there.
/// TEMPORARY diagnostic for #60.
let launchProbePath = "/tmp/feedbackdemo-launch-probe-\(UUID().uuidString).txt"

@MainActor
final class FeedbackDemoUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() {
        continueAfterFailure = false
        app = XCUIApplication.demo()
    }

    override func tearDown() {
        let text = (try? String(contentsOfFile: launchProbePath, encoding: .utf8)) ?? "no launch probe file"
        print("=== LAUNCH PROBE \(name) ===\n\(text)=== END LAUNCH PROBE ===")
        try? FileManager.default.removeItem(atPath: launchProbePath)
        super.tearDown()
    }

    /// With no Archive of the host's, a row's long press archives the chat on this device; "Show archived (1)" lists
    /// it with Unarchive, which brings it back (#14).
    func testArchiveHidesAChatAndUnarchiveBringsItBack() throws {
        launch()
        let title = "Export my notes as CSV"
        let row = self.row(title)
        if !row.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        row.press(forDuration: 1.2)
        app.buttons["Archive"].firstMatch.tap()
        XCTAssertTrue(row.waitForNonExistence(timeout: 5), "the archived chat left the list")
        let show = app.buttons["feedback-show-archived"]
        if !show.waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(show.waitForExistence(timeout: 5))
        XCTAssertEqual(show.label, "Show archived (1)")
        show.tap()
        if !text(title).waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(text(title).waitForExistence(timeout: 5))
        screenshot("archived-chats")
        app.buttons["feedback-unarchive"].firstMatch.tap()
        XCTAssertTrue(row.waitForExistence(timeout: 5), "the unarchived chat is back in the list")
        XCTAssertFalse(show.exists)
    }

    func testSharedRowsCallOnlyTheHostsConfirmedActions() throws {
        launch(extraArguments: ["-DemoThreadControls"])
        let title = "Increase sync button tap target"
        let row = app.staticTexts[title].firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        XCTAssertTrue(app.staticTexts["About: Shared conversation row"].firstMatch.exists)
        XCTAssertTrue(app.staticTexts["Demo chip"].firstMatch.exists)
        screenshot("shared-thread-row")
        row.press(forDuration: 1.2)
        app.buttons["Archive"].firstMatch.tap()
        XCTAssertTrue(text("Archive hook: \(title)").waitForExistence(timeout: 5))
        row.press(forDuration: 1.2)
        app.buttons["Delete"].firstMatch.tap()
        cancelConfirmation()
        XCTAssertFalse(text("Delete hook:").exists)
        row.press(forDuration: 1.2)
        app.buttons["Delete"].firstMatch.tap()
        let confirmation = app.sheets.buttons["Delete"].firstMatch
        XCTAssertTrue(confirmation.waitForExistence(timeout: 5))
        confirmation.tap()
        XCTAssertTrue(text("Delete hook: \(title)").waitForExistence(timeout: 5))
    }

    func testRowsAndChatsSayWhatTheFeedbackShipped() throws {
        launch()
        // A row is one button: its accessories are in its label.
        let released = text("In Build 41")
        if !released.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(released.waitForExistence(timeout: 10), "the owner's shipped chat: its release")
        // A release ran its own tests, so its chip carries no checks mark (docs/api.md#shipped).
        XCTAssertFalse(released.label.contains("Checks"), released.label)
        screenshot("shipped-row")
        open("Settings should follow dark mode")
        XCTAssertTrue(app.descendants(matching: .any)["feedback-shipped-header"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(text("fix(settings): follow the system appearance").exists, "the commit, a link")
        XCTAssertTrue(app.descendants(matching: .any)["feedback-release-note"].firstMatch.exists,
                      "a released chat ends with the release that carries it")
        screenshot("shipped-header")
        back()
        role("Builder")
        XCTAssertTrue(text("PR open").waitForExistence(timeout: 5), "the builder's chat: its pull request is open")
        XCTAssertTrue(text("Pull request 57, open, Checks running").exists, "an open pull request shows its checks")
    }

    func testASendingMessageShowsItsScreenshotAndOpensIt() throws {
        // A send that takes seconds, so the message is seen while it is on its way.
        launch(extraArguments: ["-DemoSlowSend"])
        // Put the picture on the clipboard before opening the composer so ClipboardWatch sees it on its first tick.
        UIPasteboard.general.image = UIGraphicsImageRenderer(size: CGSize(width: 120, height: 200)).image { context in
            UIColor.systemTeal.setFill()
            context.fill(CGRect(x: 0, y: 0, width: 120, height: 200))
        }
        app.buttons["feedback-new"].tap()
        let field = app.textViews["sessionReplyField"]
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText("The badge is cut off")
        // Keep the keyboard up (real user flow), waiting for keyboard/menu frames to settle before tapping.
        _ = app.keyboards.firstMatch.waitForExistence(timeout: 5)
        let attach = app.descendants(matching: .any)["composerAttach"].firstMatch
        XCTAssertTrue(waitForStableFrame(attach, timeout: 20))
        attach.tap()
        let paste = app.descendants(matching: .any)["composerAttachPaste"].firstMatch
        XCTAssertTrue(waitForStableFrame(paste, timeout: 20))
        paste.tap()
        XCTAssertTrue(app.descendants(matching: .any)["composerAttachment"].firstMatch.waitForExistence(timeout: 5))
        app.buttons["sessionReplySend"].tap()
        let thumbnail = app.descendants(matching: .any)["feedback-screenshot-sending-0"].firstMatch
        XCTAssertTrue(thumbnail.waitForExistence(timeout: 3), "the screenshot shows in the message while it sends")
        screenshot("sending-screenshot")
        thumbnail.tap()
        let viewer = app.descendants(matching: .any)["sent-screenshot-viewer"].firstMatch
        XCTAssertTrue(viewer.waitForExistence(timeout: 5), "a tap opens it")
        app.descendants(matching: .any)["sent-screenshot-viewer-close"].firstMatch.tap()
        XCTAssertTrue(viewer.waitForNonExistence(timeout: 5))
    }

    /// In a host with its own thread page, a delivered message nobody answered yet leaves Send ready for the next one
    /// (Jai, 2026-11-24: "I can't send another message").
    func testAFollowUpSendsWhileTheAgentStarts() throws {
        launch(extraArguments: ["-DemoHostedChat"])
        send("Bigger clock")
        let working = app.descendants(matching: .any)["feedback-working"].firstMatch
        XCTAssertTrue(working.waitForExistence(timeout: 10))
        XCTAssertTrue(text("Delivered").waitForExistence(timeout: 10), "the first message reached the runner")
        XCTAssertTrue(working.label.contains("Starting the agent"), working.label)

        let field = app.textViews["sessionReplyField"]
        field.tap()
        field.typeText("And the badge")
        screenshot("follow-up-while-starting")
        XCTAssertTrue(app.buttons["sessionReplySend"].isEnabled, "Send is ready while the agent starts")
        app.buttons["sessionReplySend"].tap()
        XCTAssertTrue(app.staticTexts["And the badge"].waitForExistence(timeout: 10), "the follow-up is in the chat")
        XCTAssertEqual(field.value as? String ?? "", "", "the box is empty for the next one")
        XCTAssertTrue(working.exists, "the chat still waits for its agent")
    }

    func testMainFlows() throws {
        launch()
        XCTAssertEqual(app.staticTexts["demo-badge"].label, "Demo")
        // Owner: the agent working, a message that failed, and new feedback answered.
        XCTAssertTrue(text("An agent makes the change, tests it and ships a build.").waitForExistence(timeout: 10))
        // Each request's row says where it stands: needs you at the top, then queued, building, merged, and released.
        XCTAssertTrue(app.descendants(matching: .any)["feedback-status-needs_you"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.descendants(matching: .any)["feedback-status-queued"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.descendants(matching: .any)["feedback-status-building"].exists)
        XCTAssertTrue(app.descendants(matching: .any)["feedback-status-on_main"].exists)
        // Building (with a prior main commit) and Merged rows must not render a contradictory or duplicate "On main" chip.
        XCTAssertFalse(text("On main").exists)
        screenshot("owner-list")
        let releasedStatus = app.descendants(matching: .any)["feedback-status-released"].firstMatch
        if !releasedStatus.waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(releasedStatus.waitForExistence(timeout: 5))
        app.swipeDown()
        open("Increase sync button tap target")
        XCTAssertTrue(app.descendants(matching: .any)["feedback-working"].waitForExistence(timeout: 5))
        back()
        open("Export my notes as CSV")
        XCTAssertTrue(text("didn't reach the builder Mac").waitForExistence(timeout: 5))
        back()
        send("Add a search field to the notes list")
        XCTAssertTrue(text("build 58 is on TestFlight").waitForExistence(timeout: 60))
        screenshot("owner-chat")
        back()

        // Builder: the answer is a pull request.
        role("Builder")
        XCTAssertTrue(text("opens a pull request for an owner to merge").waitForExistence(timeout: 5))
        send("Make the note title bold")
        XCTAssertTrue(text("pull request #58").waitForExistence(timeout: 60))
        back()

        // Everyone else: a public issue, with the owner's comment from GitHub.
        role("Everyone else")
        open("The app crashes when I rotate on the map")
        XCTAssertTrue(text("issue #212").waitForExistence(timeout: 5))
        XCTAssertTrue(text("@jai").exists)
        screenshot("issue-chat")
        back()
        app.buttons["feedback-new"].tap()
        XCTAssertTrue(text("public GitHub issue on example/notes-app").waitForExistence(timeout: 5))

        // Switching back keeps what the owner sent.
        back()
        role("Owner")
        XCTAssertTrue(row("Add a search field to the notes list").waitForExistence(timeout: 5))
    }

    func testInitialMessagePreviewExpandsAndCollapsesWithoutOpeningChat() throws {
        for appearance in ["light", "dark"] {
            launch(extraEnvironment: ["FEEDBACKKIT_DEMO_APPEARANCE": appearance])

            let longTitle = "Increase sync button tap target"
            let shortPreview = app.staticTexts["Swiping a note to archive drops frames on older phones."].firstMatch
            XCTAssertTrue(shortPreview.waitForExistence(timeout: 10), "\(appearance): short distinct initial message shows below title")

            // Only the overflowing initial message row renders an expand toggle; short and duplicate rows do not.
            let toggles = app.buttons.matching(identifier: "feedback-row-toggle")
            XCTAssertTrue(toggles.firstMatch.waitForExistence(timeout: 5), "\(appearance): overflowing initial message shows toggle")
            XCTAssertEqual(toggles.count, 1, "\(appearance): short initial message should not show an expand button")
            let toggle = toggles.firstMatch
            XCTAssertEqual(toggle.label, "Show more for \(longTitle)")

            let preview = app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH %@", "Make the sync button bigger")).firstMatch
            XCTAssertTrue(preview.waitForExistence(timeout: 5))
            let collapsedHeight = preview.frame.height
            screenshot("initial-message-collapsed-\(appearance)")

            // Expanding shows the full message inline without opening the conversation.
            toggle.tap()
            let showLess = app.buttons["Show less for \(longTitle)"].firstMatch
            XCTAssertTrue(showLess.waitForExistence(timeout: 5), "\(appearance): toggle switches to Show less")
            XCTAssertFalse(app.descendants(matching: .any)["feedback-working"].exists, "\(appearance): tapping Show more must not open the chat")
            let expandedHeight = preview.frame.height
            XCTAssertGreaterThan(expandedHeight, collapsedHeight + 20, "\(appearance): expanded preview must grow taller")
            screenshot("initial-message-expanded-\(appearance)")

            // Collapsing shrinks it back cleanly without opening the chat.
            showLess.tap()
            XCTAssertTrue(app.buttons["Show more for \(longTitle)"].firstMatch.waitForExistence(timeout: 5), "\(appearance): toggle switches back to Show more")
            XCTAssertLessThan(preview.frame.height, expandedHeight - 20, "\(appearance): collapsed preview shrinks back")
            XCTAssertFalse(app.descendants(matching: .any)["feedback-working"].exists)
        }

        // Tapping the row itself still opens the conversation as expected.
        open("Increase sync button tap target")
        XCTAssertTrue(app.descendants(matching: .any)["feedback-working"].waitForExistence(timeout: 5))
    }

    func testWorkerBadgeMatchesConnectionMode() {
        for (direct, label) in [("0", "Live"), ("1", "Direct")] {
            launch(extraEnvironment: [
                "FEEDBACKKIT_DEMO_WORKER_URL": "http://127.0.0.1:1",
                "FEEDBACKKIT_DEMO_WORKER_TOKEN": "ui-test-token",
                "FEEDBACKKIT_DEMO_DIRECT": direct,
            ])

            let badge = app.staticTexts["demo-badge"]
            XCTAssertTrue(badge.waitForExistence(timeout: 10))
            XCTAssertEqual(badge.label, label)
        }
    }
}

private extension FeedbackDemoUITests {
    func launch(extraArguments: [String] = [], extraEnvironment: [String: String] = [:]) {
        switch app.state {
        case .runningForeground, .runningBackground, .runningBackgroundSuspended:
            app.terminate()
            _ = app.wait(for: .notRunning, timeout: 10)
        case .notRunning, .unknown:
            break
        @unknown default:
            app.terminate()
            _ = app.wait(for: .notRunning, timeout: 10)
        }
        let next = XCUIApplication.demo()
        // The mock, whatever the hidden setting says on this simulator, with no chat archived by an earlier run.
        next.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"] + extraArguments
        for (key, value) in extraEnvironment {
            next.launchEnvironment[key] = value
        }
        next.launchEnvironment["FEEDBACKDEMO_LAUNCH_PROBE"] = launchProbePath
        app = next
        let launchStart = Date()
        app.launchEnvironment["FEEDBACKDEMO_LAUNCH_CALLED"] = String(launchStart.timeIntervalSince1970)
        app.launch()
        print(String(format: "LAUNCH PROBE runner: launch() took %.1fs", Date().timeIntervalSince(launchStart)))
    }
    func role(_ label: String) {
        app.segmentedControls["demo-role"].buttons[label].tap()
    }

    func open(_ title: String) {
        let row = self.row(title)
        if !row.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(row.waitForExistence(timeout: 5), "No row \(title)")
        row.tap()
    }

    /// A list row: its title, then its age.
    func row(_ title: String) -> XCUIElement {
        // The row's button holds its title as a text of its own on iOS 26, not as its label.
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }

    /// iOS 26 shows a row's confirmation dialog without a Cancel button; a tap on the dimmed screen outside it cancels.
    func cancelConfirmation() {
        let cancel = app.buttons["Cancel"].firstMatch
        if cancel.waitForExistence(timeout: 2) {
            cancel.tap()
            return
        }
        let dialog = app.sheets.firstMatch
        let screen = app.windows.firstMatch.frame
        let frame = dialog.snapshotFrame ?? CGRect(x: 0, y: screen.midY, width: screen.width, height: 0)
        let y = frame.minY > 200 ? (frame.minY - 60) / screen.height : (frame.maxY + 60) / screen.height
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: min(max(y, 0.15), 0.95))).tap()
        XCTAssertTrue(dialog.waitForNonExistence(timeout: 3), "the confirmation dialog stayed open")
    }

    func back() {
        app.navigationBars.buttons.element(boundBy: 0).tap()
    }

    func send(_ words: String) {
        app.buttons["feedback-new"].tap()
        let field = app.textViews["sessionReplyField"]
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText(words)
        app.buttons["sessionReplySend"].tap()
    }

    func text(_ part: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    /// Waits until `element` exists, is hittable, and keeps the same non-empty frame across two consecutive reads.
    func waitForStableFrame(_ element: XCUIElement, timeout: TimeInterval = 20) -> Bool {
        guard element.waitForExistence(timeout: timeout) else { return false }
        let deadline = Date().addingTimeInterval(timeout)
        var previous: CGRect?
        while Date() < deadline {
            guard let current = element.snapshotFrame, !current.isEmpty, element.isHittable else {
                previous = nil
                RunLoop.current.run(until: Date().addingTimeInterval(0.2))
                continue
            }
            if let last = previous,
               abs(current.minX - last.minX) < 0.5,
               abs(current.minY - last.minY) < 0.5,
               abs(current.width - last.width) < 0.5,
               abs(current.height - last.height) < 0.5 {
                return true
            }
            previous = current
            RunLoop.current.run(until: Date().addingTimeInterval(0.2))
        }
        return false
    }

    func screenshot(_ name: String) {
        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            do {
                try shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name).png"))
            } catch {
                XCTFail("Could not keep the rendered demo: \(error)")
            }
        }
    }
}
