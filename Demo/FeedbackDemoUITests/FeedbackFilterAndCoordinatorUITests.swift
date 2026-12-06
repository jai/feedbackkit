import XCTest

/// Verifies the native status filter bar (with live counts) and the pinned Coordinator chat on iOS.
@MainActor
final class FeedbackFilterAndCoordinatorUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
        app = XCUIApplication()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launch()
    }

    func testStatusFilterBarFiltersByLiveStatusWithCounts() throws {
        let bar = app.descendants(matching: .any)["feedback-status-filter-bar"].firstMatch
        XCTAssertTrue(bar.waitForExistence(timeout: 10), "status filter bar shows for agent-backed feedback")

        let all = app.buttons["feedback-filter-all"].firstMatch
        let needsYou = app.buttons["feedback-filter-needs_you"].firstMatch
        let working = app.buttons["feedback-filter-working"].firstMatch
        let shipped = app.buttons["feedback-filter-shipped"].firstMatch

        XCTAssertEqual(all.label, "All, 6")
        XCTAssertEqual(needsYou.label, "Needs you, 1")
        XCTAssertEqual(working.label, "Working, 2")
        XCTAssertEqual(shipped.label, "Shipped, 2")

        // Highlighted "Needs you" top section surfaces asks==true items above regular feedback without duplication.
        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let feedbackHeader = app.descendants(matching: .any)["feedback-threads-section-label"].firstMatch
        let digestRow = row("Group daily digest notes cleanly")
        let queuedRow = row("Fix swipe-to-archive animation stutter")
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 5), "Needs you top section renders above Feedback")
        XCTAssertTrue(feedbackHeader.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertTrue(queuedRow.waitForExistence(timeout: 5))
        XCTAssertLessThan(needsYouHeader.frame.minY, feedbackHeader.frame.minY)
        XCTAssertLessThan(digestRow.frame.minY, queuedRow.frame.minY)
        XCTAssertEqual(
            app.buttons.containing(NSPredicate(format: "label == %@", "Group daily digest notes cleanly")).count,
            1,
            "Needs you item must not duplicate in the lower section"
        )

        needsYou.tap()
        XCTAssertTrue(row("Group daily digest notes cleanly").waitForExistence(timeout: 5))
        XCTAssertFalse(row("Increase sync button tap target").exists)
        screenshot("filter-needs-you")

        working.tap()
        XCTAssertTrue(row("Increase sync button tap target").waitForExistence(timeout: 5))
        XCTAssertFalse(row("Settings should follow dark mode").exists)

        shipped.tap()
        XCTAssertTrue(row("Settings should follow dark mode").waitForExistence(timeout: 5))
        XCTAssertFalse(row("Group daily digest notes cleanly").exists)

        all.tap()
        let csvRow = row("Export my notes as CSV")
        if !csvRow.waitForExistence(timeout: 3) {
            app.swipeUp()
        }
        XCTAssertTrue(csvRow.waitForExistence(timeout: 5))
        app.swipeDown()

        // Feature Area chips sit on the trailing side of each row, connect visually to the area filter bar, and filter cleanly.
        verifyAreaFiltersAndTrailingChips()

        // Public issue users have no coding agent or coordinator, so both stay hidden.
        app.segmentedControls["demo-role"].buttons["Everyone else"].tap()
        XCTAssertTrue(bar.waitForNonExistence(timeout: 5))
        XCTAssertFalse(app.descendants(matching: .any)["feedback-coordinator-row"].firstMatch.exists)
    }

    private func verifyAreaFiltersAndTrailingChips() {
        let areaBar = app.descendants(matching: .any)["feedback-area-filter-bar"].firstMatch
        XCTAssertTrue(areaBar.waitForExistence(timeout: 5), "area filter bar shows when threads have areas")
        XCTAssertTrue(app.descendants(matching: .any)["feedback-row-sent-marker"].firstMatch.exists,
                      "sent-message marker icon distinguishes user text under agent-updated titles")
        let areaChip = app.descendants(matching: .any)["feedback-area-chip"].firstMatch
        XCTAssertTrue(areaChip.waitForExistence(timeout: 5), "area chip renders on tagged feedback rows")
        let screen = app.windows.firstMatch.frame
        XCTAssertGreaterThan(areaChip.frame.midX, screen.midX,
                             "area chip must sit on the trailing half of the row (chip=\(areaChip.frame), screen=\(screen))")

        // Coarse area filter bar puts All first, then buckets alphabetically, with Other last.
        let allArea = app.buttons["feedback-area-filter-all"].firstMatch
        let alertsArea = app.buttons["feedback-area-filter-alerts"].firstMatch
        let settingsArea = app.buttons["feedback-area-filter-settings"].firstMatch
        let stabilityArea = app.buttons["feedback-area-filter-stability"].firstMatch
        let threadsArea = app.buttons["feedback-area-filter-threads"].firstMatch
        let otherArea = app.buttons["feedback-area-filter-other"].firstMatch
        XCTAssertTrue(allArea.waitForExistence(timeout: 5))
        XCTAssertTrue(alertsArea.exists)
        XCTAssertTrue(settingsArea.exists)
        XCTAssertTrue(stabilityArea.exists)
        XCTAssertTrue(threadsArea.exists)
        XCTAssertTrue(otherArea.exists)
        XCTAssertLessThan(allArea.frame.minX, alertsArea.frame.minX)
        XCTAssertLessThan(alertsArea.frame.minX, settingsArea.frame.minX)
        XCTAssertLessThan(settingsArea.frame.minX, stabilityArea.frame.minX)
        XCTAssertLessThan(stabilityArea.frame.minX, threadsArea.frame.minX)
        XCTAssertLessThan(threadsArea.frame.minX, otherArea.frame.minX)
        screenshot("area-filter-bar-coarse")

        stabilityArea.tap()
        XCTAssertTrue(row("Increase sync button tap target").waitForExistence(timeout: 5))
        XCTAssertFalse(row("Settings should follow dark mode").exists)
        screenshot("area-filter-stability")
        allArea.tap()
        let settingsRow = row("Settings should follow dark mode")
        if !settingsRow.waitForExistence(timeout: 2) {
            app.swipeUp()
        }
        XCTAssertTrue(settingsRow.waitForExistence(timeout: 5))
        app.swipeDown()

        verifyCollapsibleAlphabeticalAreaSections()
    }

    private func verifyCollapsibleAlphabeticalAreaSections() {
        let groupToggle = app.buttons["feedback-group-by-area"].firstMatch
        XCTAssertTrue(groupToggle.waitForExistence(timeout: 5))
        groupToggle.tap()

        // Highlighted "Needs you" top section sits above all collapsible alphabetical Area sections (Other last),
        // and Alerts (whose sole item is asking) does not duplicate as a lower Area section.
        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let settingsSection = app.buttons["feedback-area-section-settings"].firstMatch
        let stabilitySection = app.buttons["feedback-area-section-stability"].firstMatch
        let threadsSection = app.buttons["feedback-area-section-threads"].firstMatch
        let otherSection = app.buttons["feedback-area-section-other"].firstMatch
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 5), "Needs you top section stays above Area sections")
        XCTAssertFalse(
            app.buttons["feedback-area-section-alerts"].firstMatch.exists,
            "Alerts held only the Needs you item, so it must not duplicate as a lower Area section"
        )
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        XCTAssertTrue(stabilitySection.waitForExistence(timeout: 5))
        XCTAssertLessThan(needsYouHeader.frame.minY, settingsSection.frame.minY)
        XCTAssertLessThan(settingsSection.frame.minY, stabilitySection.frame.minY)
        screenshot("group-by-area-expanded")

        // Collapse Settings and Stability so collapsed headers sit cleanly alongside expanded Threads while Needs you stays pinned above.
        XCTAssertEqual(settingsSection.value as? String, "Expanded")
        settingsSection.tap()
        XCTAssertEqual(settingsSection.value as? String, "Collapsed")
        XCTAssertTrue(row("Settings should follow dark mode").waitForNonExistence(timeout: 5))

        stabilitySection.tap()
        XCTAssertEqual(stabilitySection.value as? String, "Collapsed")
        XCTAssertTrue(row("Increase sync button tap target").waitForNonExistence(timeout: 5))

        XCTAssertTrue(threadsSection.waitForExistence(timeout: 5))
        XCTAssertLessThan(stabilitySection.frame.minY, threadsSection.frame.minY)
        screenshot("group-by-area-collapsed")

        let didScrollForOther = !otherSection.waitForExistence(timeout: 1)
        if didScrollForOther {
            app.swipeUp()
        }
        XCTAssertTrue(otherSection.waitForExistence(timeout: 5))
        XCTAssertLessThan(threadsSection.frame.minY, otherSection.frame.minY)
        screenshot("group-by-area-trailing-other")

        if didScrollForOther {
            app.swipeDown()
        }
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        settingsSection.tap()
        XCTAssertEqual(settingsSection.value as? String, "Expanded")
        XCTAssertTrue(row("Settings should follow dark mode").waitForExistence(timeout: 5))
        stabilitySection.tap()
        XCTAssertEqual(stabilitySection.value as? String, "Expanded")

        groupToggle.tap()
    }

    func testPinnedCoordinatorChatStartsAndPersistsAtTopOfList() throws {
        let pinned = app.buttons["feedback-coordinator-row"].firstMatch
        XCTAssertTrue(pinned.waitForExistence(timeout: 10), "pinned Coordinator row sits at top of the feedback list")
        screenshot("pinned-coordinator-list")
        pinned.tap()

        let field = app.textViews["sessionReplyField"]
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText("What is queued for the next release?")
        app.buttons["sessionReplySend"].tap()
        XCTAssertTrue(text("build 58 is on TestFlight").waitForExistence(timeout: 60))
        app.navigationBars.buttons.element(boundBy: 0).tap()

        XCTAssertTrue(pinned.waitForExistence(timeout: 5))
        XCTAssertEqual(app.buttons.matching(identifier: "feedback-coordinator-row").count, 1)
        let duplicateInThreads = app.buttons.matching(identifier: "feedback-thread")
            .containing(NSPredicate(format: "label == %@", "Coordinator")).firstMatch
        XCTAssertFalse(duplicateInThreads.exists, "Coordinator stays pinned and never duplicates in feedback rows")
        screenshot("pinned-coordinator-active")
        pinned.tap()
        XCTAssertTrue(text("What is queued for the next release?").waitForExistence(timeout: 5))
    }

    func testFilterBarStaysVisibleAfterPushAndPopUnderMoreTab() throws {
        app.terminate()
        app.launchArguments += ["-DemoMoreTab"]
        app.launch()

        // Navigate into More -> Feedback (same container as host apps with >5 tabs).
        let moreTab = app.tabBars.buttons["More"].firstMatch
        XCTAssertTrue(moreTab.waitForExistence(timeout: 10), "More tab exists in 6-tab shell")
        moreTab.tap()

        let feedbackCell = app.cells.containing(.staticText, identifier: "Feedback").firstMatch
        let feedbackText = app.staticTexts["Feedback"].firstMatch
        if feedbackCell.waitForExistence(timeout: 5) {
            feedbackCell.tap()
        } else {
            XCTAssertTrue(feedbackText.waitForExistence(timeout: 5))
            feedbackText.tap()
        }

        let bar = app.descendants(matching: .any)["feedback-status-filter-bar"].firstMatch
        let areaBar = app.descendants(matching: .any)["feedback-area-filter-bar"].firstMatch
        let all = app.buttons["feedback-filter-all"].firstMatch
        let needsYou = app.buttons["feedback-filter-needs_you"].firstMatch
        XCTAssertTrue(needsYou.waitForExistence(timeout: 10), "Needs you pill shows before push")
        XCTAssertTrue(areaBar.exists, "area filter bar shows before push")
        let beforeFrame = needsYou.frame

        needsYou.tap()
        let digestRow = row("Group daily digest notes cleanly")
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5), "filtered row appears")
        XCTAssertFalse(row("Increase sync button tap target").exists)
        screenshot("more-filtered-before-push")

        digestRow.tap()
        XCTAssertTrue(text("Should the digest group notes by folder or by date?").waitForExistence(timeout: 5))

        // Focus composer before popping back to exercise keyboard/safe-area changes too.
        let replyField = app.textViews["sessionReplyField"]
        if replyField.waitForExistence(timeout: 3) {
            replyField.tap()
        }
        app.navigationBars.buttons.element(boundBy: 0).tap()

        XCTAssertTrue(digestRow.waitForExistence(timeout: 5), "returned to filtered list")
        XCTAssertFalse(row("Increase sync button tap target").exists, "active Needs you filter stays applied")
        screenshot("more-filtered-after-pop")

        let afterFrame = needsYou.frame
        XCTAssertTrue(bar.exists, "status filter bar stays mounted after pop")
        XCTAssertTrue(areaBar.exists, "area filter bar stays mounted after pop")
        XCTAssertTrue(needsYou.exists && needsYou.isHittable,
                      "Needs you pill must remain visible and hittable after pop (before=\(beforeFrame), after=\(afterFrame))")
        XCTAssertEqual(afterFrame.minY, beforeFrame.minY, accuracy: 2.0,
                       "filter bar pills must keep their vertical position after pop")
        XCTAssertTrue(all.exists && all.isHittable, "All pill must remain interactive after pop")

        // Verify filter bar remains interactive after popping back.
        all.tap()
        XCTAssertTrue(row("Increase sync button tap target").waitForExistence(timeout: 5),
                      "tapping All after pop restores unfiltered threads")
        screenshot("more-restored-all-after-pop")
    }

    private func row(_ title: String) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }

    private func text(_ part: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    private func screenshot(_ name: String) {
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
