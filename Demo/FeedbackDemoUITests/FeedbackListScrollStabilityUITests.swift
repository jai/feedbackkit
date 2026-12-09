import XCTest

/// Verifies that live background status changes, server reorders, Feature Area active-count flips, and popping back
/// from a pushed conversation never unexpectedly rearrange visible rows or jump the list's scroll position.
@MainActor
final class FeedbackListScrollStabilityUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
        app = XCUIApplication()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoScrollStability"]
        app.launch()
    }

    func testMidScrollLiveStatusChangeUpdatesInPlaceWithoutScrollJump() throws {
        let anchorTitle = "Refine keyboard shortcut hints"
        let anchor = scrollUntilCentered(title: anchorTitle)
        let beforeFrame = anchor.frame
        let needsYouFilter = app.buttons["feedback-filter-needs_you"].firstMatch
        XCTAssertEqual(needsYouFilter.label, "Needs you, 1")
        screenshot("scroll-stability-before-live-update")

        // Trigger a live background refresh that mutates rows above the viewport (promoting stab-01 and stab-04 into
        // Needs you while stab-02 demotes to Merged and adds shipped chips), updates the visible anchor row's status
        // Building -> Merged in place, reorders a row upward, and prepends a brand-new feedback thread.
        app.buttons["demo-trigger-live-update"].firstMatch.tap()

        // Wait for the live refresh to land: Needs you count updates (stab-01 & stab-04 promote to Needs you while
        // stab-02 merges) and the floating update pill appears.
        let pill = app.buttons["feedback-list-order-update"].firstMatch
        XCTAssertTrue(pill.waitForExistence(timeout: 5), "floating update pill surfaces deferred reorder and new thread")
        XCTAssertEqual(needsYouFilter.label, "Needs you, 2", "status filter counts update live immediately")

        // Anchor row stays at the exact same vertical position with its updated status badge in place.
        let afterFrame = anchor.frame
        XCTAssertTrue(anchor.exists && anchor.isHittable, "anchor row stays visible and interactive")
        XCTAssertEqual(
            afterFrame.minY, beforeFrame.minY, accuracy: 2.5,
            "mid-scroll live refresh must not jump the viewport (before=\(beforeFrame), after=\(afterFrame))"
        )
        XCTAssertTrue(
            app.descendants(matching: .any)["feedback-status-on_main"].firstMatch.exists,
            "updated Merged badge renders live in place on the visible row"
        )
        screenshot("scroll-stability-after-live-update")

        // Tapping the floating update pill commits the canonical order and clears the pill cleanly.
        pill.tap()
        XCTAssertTrue(pill.waitForNonExistence(timeout: 5), "tapping update pill applies deferred order")
        screenshot("scroll-stability-after-apply-pill")
    }

    func testPopBackAfterBackgroundStatusChangesPreservesScrollPosition() throws {
        let anchorTitle = "Refine keyboard shortcut hints"
        let anchor = scrollUntilCentered(title: anchorTitle)
        let beforePushFrame = anchor.frame
        screenshot("scroll-stability-before-push")

        // Push into the mid-list conversation.
        anchor.tap()
        XCTAssertTrue(
            text("Keyboard shortcuts should show hints on long press.").waitForExistence(timeout: 5),
            "pushed into the selected feedback conversation"
        )

        // While inside the conversation, trigger a live background refresh mutating statuses, heights, and sort order.
        app.buttons["demo-trigger-live-update"].firstMatch.tap()
        let liveTrigger = app.buttons["demo-trigger-live-update"].firstMatch
        XCTAssertTrue(liveTrigger.waitForExistence(timeout: 2))
        RunLoop.current.run(until: Date().addingTimeInterval(0.6))
        screenshot("scroll-stability-inside-chat-after-bg-update")

        // Pop back to the list: scroll position must stay locked on the anchor row with 0 unexpected jump.
        app.navigationBars.buttons.element(boundBy: 0).tap()

        XCTAssertTrue(anchor.waitForExistence(timeout: 5), "anchor row is immediately visible on pop-back")
        RunLoop.current.run(until: Date().addingTimeInterval(0.6))
        let afterPopFrame = anchor.frame
        XCTAssertTrue(anchor.isHittable, "anchor row remains hittable after pop-back")
        XCTAssertEqual(
            afterPopFrame.minY, beforePushFrame.minY, accuracy: 2.5,
            "popping back after background status changes must preserve scroll position (before=\(beforePushFrame), after=\(afterPopFrame))"
        )
        XCTAssertEqual(
            app.buttons["feedback-filter-needs_you"].firstMatch.label, "Needs you, 2",
            "live counts reflect background updates on pop-back"
        )
        screenshot("scroll-stability-after-pop-back")
    }

    func testGroupedByAreaKeepsSectionsSteadyWhenActiveBuildersFlip() throws {
        let groupToggle = app.buttons["feedback-group-by-area"].firstMatch
        XCTAssertTrue(groupToggle.waitForExistence(timeout: 10))
        groupToggle.tap()

        let anchorTitle = "Refine keyboard shortcut hints"
        let anchor = scrollUntilCentered(title: anchorTitle)
        let beforeFrame = anchor.frame
        screenshot("scroll-stability-grouped-before")

        // Flip active counts so Sync drops to 0 active and Settings jumps to 1+ active (would leapfrog sections!).
        app.buttons["demo-trigger-live-update"].firstMatch.tap()

        let pill = app.buttons["feedback-list-order-update"].firstMatch
        XCTAssertTrue(pill.waitForExistence(timeout: 5), "deferred section reorder surfaces floating update pill")

        let afterFrame = anchor.frame
        NSLog("scroll-stability grouped promote frames: before=%.2f after=%.2f", beforeFrame.minY, afterFrame.minY)
        XCTAssertTrue(anchor.exists && anchor.isHittable)
        XCTAssertEqual(
            afterFrame.minY, beforeFrame.minY, accuracy: 2.5,
            "By area active-count flip must not leapfrog sections mid-scroll (before=\(beforeFrame), after=\(afterFrame))"
        )
        screenshot("scroll-stability-grouped-after")

        // Mirror case: demote every Needs you row (stab-01 -> Sync, stab-04 -> Alerts) so the entire Needs you
        // section header disappears above the viewport while stab-04 returns to Alerts; anchor row must stay steady.
        app.buttons["demo-trigger-live-update"].firstMatch.tap()
        let needsYouFilter = app.buttons["feedback-filter-needs_you"].firstMatch
        let cleared = NSPredicate(format: "label == %@", "Needs you, 0")
        let clearedExpectation = XCTNSPredicateExpectation(predicate: cleared, object: needsYouFilter)
        XCTAssertEqual(XCTWaiter.wait(for: [clearedExpectation], timeout: 5), .completed)
        RunLoop.current.run(until: Date().addingTimeInterval(0.6))

        let afterDemoteFrame = anchor.frame
        NSLog("scroll-stability grouped demote frames: before=%.2f after=%.2f", beforeFrame.minY, afterDemoteFrame.minY)
        XCTAssertTrue(anchor.exists && anchor.isHittable)
        XCTAssertEqual(
            afterDemoteFrame.minY, beforeFrame.minY, accuracy: 2.5,
            "By area demotion removing Needs you header must not jump viewport (before=\(beforeFrame), after=\(afterDemoteFrame))"
        )
        screenshot("scroll-stability-grouped-after-demote")
    }

    /// Scrolls the feedback list until `title` sits comfortably in the middle half of the screen so both rows above
    /// and rows below exist to test viewport stability.
    private func scrollUntilCentered(title: String) -> XCUIElement {
        let screen = app.windows.firstMatch.frame
        let target = row(title)
        XCTAssertTrue(app.buttons["feedback-filter-all"].firstMatch.waitForExistence(timeout: 10))

        let areaBar = app.descendants(matching: .any)["feedback-area-filter-bar"].firstMatch
        let headerBottom = areaBar.snapshotFrame?.maxY ?? screen.height * 0.38
        let topClearance = max(screen.height * 0.42, headerBottom + 20)

        for _ in 0..<8 {
            if let targetFrame = target.snapshotFrame {
                if target.isHittable, targetFrame.minY > topClearance, targetFrame.maxY < screen.height * 0.80 {
                    break
                }
                if targetFrame.minY <= topClearance {
                    dragList(fromY: 0.52, toY: 0.64, velocity: .slow)
                } else if targetFrame.maxY >= screen.height * 0.80 {
                    dragList(fromY: 0.64, toY: 0.52, velocity: .slow)
                } else {
                    dragList(fromY: 0.76, toY: 0.44, velocity: .default)
                }
            } else {
                dragList(fromY: 0.76, toY: 0.44, velocity: .default)
            }
        }
        XCTAssertTrue(target.waitForExistence(timeout: 5), "expected anchor row '\(title)' to be visible mid-list")
        // Allow deceleration to settle completely before recording baseline frame.
        RunLoop.current.run(until: Date().addingTimeInterval(0.6))
        return target
    }

    private func dragList(fromY: CGFloat, toY: CGFloat, velocity: XCUIGestureVelocity = .default) {
        let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: fromY))
        let end = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: toY))
        start.press(forDuration: 0.05, thenDragTo: end, withVelocity: velocity, thenHoldForDuration: 0.05)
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
