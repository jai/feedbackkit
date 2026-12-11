import XCTest

/// Verifies on macOS that replying to a "Needs you" row immediately moves it out of the amber "Needs you" section,
/// never displays Building or Shipped badges inside "Needs you", and hides the section header when empty.
@MainActor
final class FeedbackMacNeedsYouReplyUITests: XCTestCase {
    func testReplyingToSoleNeedsYouChatLeavesSectionAndHidesEmptyHeader() {
        let app = launch(extraArgs: ["-DemoSlowBuild"])

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let feedbackHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        let digestRow = row("Group daily digest notes cleanly", in: app)
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10), "Needs you top section renders before reply")
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertLessThan(digestRow.frame.minY, feedbackHeader.frame.minY, "row starts inside Needs you")
        screenshot("needs-you-reply-before-mac", app: app)

        digestRow.click()
        sendReply("Group by folder, please.", in: app)
        XCTAssertTrue(
            text("Reading the app", in: app).waitForExistence(timeout: 10),
            "demo worker transitions to Building after reply"
        )

        // Needs you section header disappears when empty and the row sits below Feedback (not duplicated).
        XCTAssertTrue(
            needsYouHeader.waitForNonExistence(timeout: 5),
            "Needs you section header must disappear when empty on macOS"
        )
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertEqual(app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 0")
        XCTAssertEqual(app.buttons["feedback-filter-working"].firstMatch.label, "Working, 3")
        screenshot("needs-you-reply-after-empty-mac", app: app)

        if !digestRow.exists {
            feedbackHeader.scroll(byDeltaX: 0, deltaY: -220)
        }
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertGreaterThan(
            digestRow.frame.minY, feedbackHeader.frame.minY,
            "replied row must sit below Feedback section header"
        )
    }

    func testReplyingToOneOfTwoNeedsYouChatsNeverShowsBuildingOrShippedInsideNeedsYou() {
        let app = launch(extraArgs: ["-DemoExtraNeedsYou", "-DemoSlowBuild"])

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let feedbackHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        let dateFormatRow = row("Confirm export date format", in: app)
        let digestRow = row("Group daily digest notes cleanly", in: app)
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10))
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(dateFormatRow.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertEqual(needsYouHeader.label, "Needs you, 2")
        screenshot("needs-you-multi-before-mac", app: app)

        dateFormatRow.click()
        sendReply("Use ISO-8601 dates, please.", in: app)
        XCTAssertTrue(text("Reading the app", in: app).waitForExistence(timeout: 10))

        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertEqual(needsYouHeader.label, "Needs you, 1")
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertGreaterThan(digestRow.frame.minY, needsYouHeader.frame.minY)
        XCTAssertLessThan(digestRow.frame.minY, feedbackHeader.frame.minY)
        XCTAssertTrue(dateFormatRow.waitForExistence(timeout: 5))
        XCTAssertGreaterThan(dateFormatRow.frame.minY, feedbackHeader.frame.minY)

        assertNoNonNeedsYouBadgesInsideNeedsYou(
            in: app,
            sectionTopY: needsYouHeader.frame.minY,
            sectionBottomY: feedbackHeader.frame.minY
        )
        screenshot("needs-you-multi-after-mac", app: app)
    }

    func testClosedNonAskingReplyStaysOutOfNeedsYouShowsUnreadDotAndClearsOnOpen() {
        let app = launch(extraArgs: ["-DemoClosedNonAsking", "-DemoSlowBuild"])

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let feedbackHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        let digestRow = row("Group daily digest notes cleanly", in: app)
        let closedRow = row("Closed: keeping existing sort rule", in: app)
        // AppKit flattens a plain SwiftUI Button's child accessibility labels into the row button's combined label.
        let unreadClosedRow = app.descendants(matching: .any).matching(identifier: "feedback-thread")
            .matching(NSPredicate(
                format: "label CONTAINS %@ AND label CONTAINS %@",
                "Closed: keeping existing sort rule",
                "Unread reply"
            ))
            .firstMatch

        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10))
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertTrue(closedRow.waitForExistence(timeout: 5))
        XCTAssertEqual(needsYouHeader.label, "Needs you, 1")
        XCTAssertEqual(app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 1")
        XCTAssertLessThan(digestRow.frame.minY, feedbackHeader.frame.minY, "explicit question sits in Needs you")
        XCTAssertGreaterThan(
            closedRow.frame.minY, feedbackHeader.frame.minY,
            "non-asking closed reply must stay in Feedback even with legacy needs_you state"
        )
        XCTAssertFalse(unreadClosedRow.exists, "initial load seeds baseline so historical rows stay quiet")
        screenshot("closed-non-asking-before-mac", app: app)

        // Replying triggers a fresh non-asking reply on the closed thread; it stays below Feedback with an unread dot.
        digestRow.click()
        sendReply("Group by folder, please.", in: app)
        XCTAssertTrue(text("Reading the app", in: app).waitForExistence(timeout: 10))

        XCTAssertTrue(needsYouHeader.waitForNonExistence(timeout: 5))
        XCTAssertEqual(app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 0")
        XCTAssertTrue(closedRow.waitForExistence(timeout: 5))
        XCTAssertGreaterThan(closedRow.frame.minY, feedbackHeader.frame.minY)
        XCTAssertTrue(unreadClosedRow.waitForExistence(timeout: 5), "fresh non-asking reply must show unread dot on macOS")
        screenshot("closed-non-asking-unread-mac", app: app)

        // Clicking the unread row marks it read; moving selection elsewhere keeps the dot cleared.
        closedRow.click()
        XCTAssertTrue(staticText("Logged the decision", in: app).waitForExistence(timeout: 5))
        let otherRow = row("Fix swipe-to-archive animation stutter", in: app)
        XCTAssertTrue(otherRow.waitForExistence(timeout: 5))
        otherRow.click()
        XCTAssertTrue(unreadClosedRow.waitForNonExistence(timeout: 5), "opening thread must clear unread dot on macOS")
        screenshot("closed-non-asking-read-mac", app: app)
    }

    private func launch(extraArgs: [String]) -> XCUIApplication {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"] + extraArgs
        app.launch()
        return app
    }

    private func sendReply(_ reply: String, in app: XCUIApplication) {
        let field = app.descendants(matching: .any)["sessionReplyField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.click()
        field.typeText(reply)
        let send = app.buttons["sessionReplySend"].firstMatch
        XCTAssertTrue(send.waitForExistence(timeout: 5))
        send.click()
    }

    private func assertNoNonNeedsYouBadgesInsideNeedsYou(
        in app: XCUIApplication,
        sectionTopY: CGFloat,
        sectionBottomY: CGFloat
    ) {
        let forbidden = [
            "feedback-status-building",
            "feedback-status-queued",
            "feedback-status-idle",
            "feedback-status-on_main",
            "feedback-status-released",
            "feedback-status-read_only",
        ]
        for identifier in forbidden {
            let matches = app.descendants(matching: .any).matching(identifier: identifier)
            for index in 0..<matches.count {
                let badge = matches.element(boundBy: index)
                guard let badgeFrame = badge.snapshotFrame, !badgeFrame.isEmpty else { continue }
                let insideNeedsYou = badgeFrame.midY > sectionTopY && badgeFrame.midY < sectionBottomY
                XCTAssertFalse(
                    insideNeedsYou,
                    "badge \(identifier) at y=\(badgeFrame.midY) must never appear inside Needs you (\(sectionTopY)...\(sectionBottomY))"
                )
            }
        }
    }

    private func row(_ title: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", title)).firstMatch
    }

    private func text(_ part: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    private func staticText(_ part: String, in app: XCUIApplication) -> XCUIElement {
        app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", part, part)).firstMatch
    }

    private func screenshot(_ name: String, app: XCUIApplication) {
        let shot = app.windows.firstMatch.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            try? shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name).png"))
        }
    }
}
