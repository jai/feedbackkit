import XCTest

/// Verifies that replying to a row in the amber "Needs you" top section removes it from "Needs you" immediately upon
/// return, never leaves a Building or Shipped badge inside "Needs you", and hides the section header once empty.
@MainActor
final class FeedbackNeedsYouReplyUITests: XCTestCase {
    func testReplyingToSoleNeedsYouChatLeavesSectionAndHidesEmptyHeader() throws {
        let app = launch(extraArgs: ["-DemoSlowBuild"])

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let feedbackHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        let digestRow = row("Group daily digest notes cleanly", in: app)
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10), "Needs you top section renders before reply")
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertLessThan(digestRow.frame.minY, feedbackHeader.frame.minY, "row starts inside Needs you")
        XCTAssertEqual(app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 1")
        screenshot("needs-you-reply-before-ios", app: app)

        // Open the Needs-you chat, send a reply, wait for Building activity, then navigate back.
        digestRow.tap()
        sendReply("Group by folder, please.", in: app)
        XCTAssertTrue(
            text("Reading the app", in: app).waitForExistence(timeout: 10),
            "demo worker transitions to Building after reply"
        )
        app.navigationBars.buttons.element(boundBy: 0).tap()

        // Needs you section header disappears completely once empty, and the row sits in Feedback (not duplicated).
        XCTAssertTrue(
            needsYouHeader.waitForNonExistence(timeout: 5),
            "Needs you section header must disappear when it becomes empty"
        )
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertEqual(app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 0")
        XCTAssertEqual(app.buttons["feedback-filter-working"].firstMatch.label, "Working, 3")
        screenshot("needs-you-reply-after-empty-ios", app: app)

        if let digestFrame = digestRow.snapshotFrame, let headerFrame = feedbackHeader.snapshotFrame {
            XCTAssertGreaterThan(
                digestFrame.minY, headerFrame.minY,
                "replied row must sit below the Feedback section header, never in Needs you"
            )
        }
        let returnedRow = scrollToRow("Group daily digest notes cleanly", in: app)
        // Scrolling down can legitimately recycle the off-screen Feedback header once the list starts cleanly below
        // the pinned filter bar; when still on screen, verify ordering directly too.
        if let headerFrame = feedbackHeader.snapshotFrame, let returnedFrame = returnedRow.snapshotFrame {
            XCTAssertGreaterThan(
                returnedFrame.minY, headerFrame.minY,
                "replied row must sit below the Feedback section header, never in Needs you"
            )
        }
        XCTAssertFalse(needsYouHeader.exists, "Needs you section must remain absent after scrolling")
        XCTAssertEqual(
            app.buttons.containing(NSPredicate(format: "label == %@", "Group daily digest notes cleanly")).count,
            1,
            "replied row must not duplicate across sections"
        )
    }

    func testReplyingToOneOfTwoNeedsYouChatsNeverShowsBuildingOrShippedInsideNeedsYou() throws {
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
        screenshot("needs-you-multi-before-ios", app: app)

        // Reply to the top Needs-you chat and return while it is Building.
        dateFormatRow.tap()
        sendReply("Use ISO-8601 dates, please.", in: app)
        XCTAssertTrue(text("Reading the app", in: app).waitForExistence(timeout: 10))
        app.navigationBars.buttons.element(boundBy: 0).tap()

        // The remaining Needs-you chat stays in Needs you (count 1); the replied chat sits right at the top of Feedback
        // with its Building badge, and no Building/Shipped badge sits inside Needs you.
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertEqual(needsYouHeader.label, "Needs you, 1")
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertGreaterThan(digestRow.frame.minY, needsYouHeader.frame.minY)
        XCTAssertLessThan(digestRow.frame.minY, feedbackHeader.frame.minY)

        XCTAssertTrue(dateFormatRow.waitForExistence(timeout: 5))
        XCTAssertGreaterThan(dateFormatRow.frame.minY, feedbackHeader.frame.minY)
        XCTAssertEqual(
            app.buttons.containing(NSPredicate(format: "label == %@", "Confirm export date format")).count,
            1
        )
        assertNoNonNeedsYouBadgesInsideNeedsYou(
            in: app,
            sectionTopY: needsYouHeader.frame.minY,
            sectionBottomY: feedbackHeader.frame.minY
        )
        screenshot("needs-you-multi-after-ios", app: app)
    }

    func testClosedNonAskingReplyStaysOutOfNeedsYouShowsUnreadDotAndClearsOnOpen() throws {
        let app = launch(extraArgs: ["-DemoClosedNonAsking", "-DemoSlowBuild"])

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let feedbackHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        let digestRow = row("Group daily digest notes cleanly", in: app)
        let closedRow = row("Closed: keeping existing sort rule", in: app)
        let unreadDot = app.descendants(matching: .any)["feedback-row-unread"].firstMatch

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
        XCTAssertFalse(unreadDot.exists, "initial load seeds baseline so historical rows stay quiet")
        screenshot("closed-non-asking-before-ios", app: app)

        // Replying triggers a fresh non-asking reply on the closed thread; it must stay out of Needs you and show the unread dot.
        digestRow.tap()
        sendReply("Group by folder, please.", in: app)
        XCTAssertTrue(text("Reading the app", in: app).waitForExistence(timeout: 10))
        app.navigationBars.buttons.element(boundBy: 0).tap()

        XCTAssertTrue(needsYouHeader.waitForNonExistence(timeout: 5))
        XCTAssertEqual(app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 0")
        XCTAssertTrue(closedRow.waitForExistence(timeout: 5))
        XCTAssertTrue(unreadDot.waitForExistence(timeout: 5), "fresh non-asking reply must show unread dot")
        screenshot("closed-non-asking-unread-ios", app: app)

        // Opening the thread marks the reply read and clears the unread dot on return.
        closedRow.tap()
        XCTAssertTrue(text("Logged the decision", in: app).waitForExistence(timeout: 5))
        app.navigationBars.buttons.element(boundBy: 0).tap()
        XCTAssertTrue(closedRow.waitForExistence(timeout: 5))
        XCTAssertTrue(unreadDot.waitForNonExistence(timeout: 5), "opening thread must clear unread dot")
        screenshot("closed-non-asking-read-ios", app: app)
    }

    private func launch(extraArgs: [String]) -> XCUIApplication {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"] + extraArgs
        app.launch()
        return app
    }

    private func sendReply(_ reply: String, in app: XCUIApplication) {
        let field = app.textViews["sessionReplyField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText(reply)
        let send = app.buttons["sessionReplySend"].firstMatch
        XCTAssertTrue(send.waitForExistence(timeout: 5))
        send.tap()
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

    private func scrollToRow(_ title: String, in app: XCUIApplication) -> XCUIElement {
        let target = row(title, in: app)
        for _ in 0..<4 {
            if target.exists, target.isHittable {
                return target
            }
            app.swipeUp()
        }
        XCTAssertTrue(target.waitForExistence(timeout: 5), "expected row '\(title)' in list")
        return target
    }

    private func row(_ title: String, in app: XCUIApplication) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }

    private func text(_ part: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    private func screenshot(_ name: String, app: XCUIApplication) {
        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            try? shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name).png"))
        }
    }
}
