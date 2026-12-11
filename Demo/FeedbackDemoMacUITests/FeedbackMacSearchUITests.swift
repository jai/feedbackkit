import XCTest

/// Verifies client-side search in the macOS Feedback sidebar: instant filtering by title/area/preview, composition
/// with collapsed Feature Area sections, distinct no-results state, screen-leave clearing, and host-driven search.
@MainActor
final class FeedbackMacSearchUITests: XCTestCase {
    func testSearchFiltersRowsRevealsCollapsedSectionsAndShowsNoResultsState() {
        let app = launch(extraArgs: [])

        let searchField = app.searchFields.firstMatch
        XCTAssertTrue(searchField.waitForExistence(timeout: 10), "built-in search field renders in macOS sidebar")

        let darkRow = row("Settings should follow dark mode", in: app)
        let syncRow = row("Increase sync button tap target", in: app)
        let digestRow = row("Group daily digest notes cleanly", in: app)
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))

        // Type query matching initial message preview ("44 pt") -> matching row only.
        searchField.click()
        searchField.typeText("44 pt")
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
        XCTAssertTrue(darkRow.waitForNonExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForNonExistence(timeout: 5))
        screenshot("mac-search-matching-rows", app: app)

        clearMacSearchField(searchField)
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))

        // Switch to By area, collapse Settings, then search for its row -> visible during search, collapsed after clear.
        let groupToggle = app.buttons["feedback-group-by-area"].firstMatch
        XCTAssertTrue(groupToggle.waitForExistence(timeout: 5))
        groupToggle.click()

        let settingsSection = app.buttons["feedback-area-section-settings"].firstMatch
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        settingsSection.click()
        XCTAssertTrue(darkRow.waitForNonExistence(timeout: 5))

        searchField.click()
        searchField.typeText("dark mode")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5), "matching row inside collapsed section must be visible")
        XCTAssertFalse(syncRow.exists)
        screenshot("mac-search-collapsed-section-match", app: app)

        clearMacSearchField(searchField)
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        XCTAssertTrue(darkRow.waitForNonExistence(timeout: 5), "clearing search restores section collapse state")

        // Verify distinct no-results state and Clear search recovery.
        groupToggle.click()
        searchField.click()
        searchField.typeText("zzznomatch")

        let noResults = app.descendants(matching: .any)["feedback-search-empty"].firstMatch
        XCTAssertTrue(noResults.waitForExistence(timeout: 5), "no-results state shows distinct from empty/loading")
        XCTAssertFalse(app.descendants(matching: .any)["feedback-empty"].firstMatch.exists)
        XCTAssertFalse(app.descendants(matching: .any)["feedback-list-loading"].firstMatch.exists)
        screenshot("mac-search-no-results", app: app)

        let clearButton = app.buttons["feedback-search-clear"].firstMatch
        XCTAssertTrue(clearButton.waitForExistence(timeout: 5))
        clearButton.click()
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
        XCTAssertTrue(noResults.waitForNonExistence(timeout: 5))
    }

    func testLeavingFeedbackSectionClearsSearchQueryOnReturn() {
        let app = launch(extraArgs: ["-DemoSearchHostShell"])

        let searchField = app.searchFields.firstMatch
        XCTAssertTrue(searchField.waitForExistence(timeout: 10))

        let darkRow = row("Settings should follow dark mode", in: app)
        let syncRow = row("Increase sync button tap target", in: app)
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))

        searchField.click()
        searchField.typeText("dark mode")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
        XCTAssertTrue(syncRow.waitForNonExistence(timeout: 5))

        app.descendants(matching: .any)["demo-sidebar-home"].firstMatch.click()
        XCTAssertTrue(app.descendants(matching: .any)["demo-home-screen"].firstMatch.waitForExistence(timeout: 5))

        app.descendants(matching: .any)["demo-sidebar-feedback"].firstMatch.click()
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5), "returning to Feedback must clear previous search query")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
    }

    func testExternalHostSearchDrivesListWithoutDuplicateSearchField() {
        let app = launch(extraArgs: ["-DemoSearchHostShell", "-DemoSearchExternal"])

        let hostField = app.textFields["demo-host-search-field"].firstMatch
        XCTAssertTrue(hostField.waitForExistence(timeout: 10))
        XCTAssertEqual(app.searchFields.count, 0, "external search mode must not attach a second built-in search field")

        let darkRow = row("Settings should follow dark mode", in: app)
        let syncRow = row("Increase sync button tap target", in: app)
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))

        hostField.click()
        hostField.typeText("dark mode")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
        XCTAssertTrue(syncRow.waitForNonExistence(timeout: 5))
    }

    private func launch(extraArgs: [String]) -> XCUIApplication {
        let app = XCUIApplication.demo()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"] + extraArgs
        app.launch()
        return app
    }

    private func clearMacSearchField(_ searchField: XCUIElement) {
        let cancel = searchField.buttons["cancel"].firstMatch
        if cancel.exists, cancel.isHittable {
            cancel.click()
            if (searchField.value as? String ?? "").isEmpty {
                return
            }
        }
        searchField.click()
        searchField.typeKey("a", modifierFlags: .command)
        searchField.typeKey(.delete, modifierFlags: [])
    }

    private func row(_ title: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: "feedback-thread")
            .matching(NSPredicate(format: "label CONTAINS %@", title)).firstMatch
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
