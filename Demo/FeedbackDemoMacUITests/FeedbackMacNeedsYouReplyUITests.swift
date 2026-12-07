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

    private func launch(extraArgs: [String]) -> XCUIApplication {
        let app = XCUIApplication()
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
            "feedback-status-on_main",
            "feedback-status-released",
            "feedback-status-read_only",
        ]
        for identifier in forbidden {
            let matches = app.descendants(matching: .any).matching(identifier: identifier)
            for index in 0..<matches.count {
                let badge = matches.element(boundBy: index)
                guard badge.exists, !badge.frame.isEmpty else { continue }
                let insideNeedsYou = badge.frame.midY > sectionTopY && badge.frame.midY < sectionBottomY
                XCTAssertFalse(
                    insideNeedsYou,
                    "badge \(identifier) at y=\(badge.frame.midY) must never appear inside Needs you (\(sectionTopY)...\(sectionBottomY))"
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
