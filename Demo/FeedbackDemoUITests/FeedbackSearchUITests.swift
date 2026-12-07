import XCTest

/// Verifies client-side search in the iOS feedback list: instant filtering by title/area/preview, composition with
/// collapsed Feature Area sections and Needs you, distinct no-results state, screen-leave clearing, and host-driven
/// search embedding.
@MainActor
final class FeedbackSearchUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
        app = XCUIApplication()
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
    }

    func testSearchFiltersRowsRevealsCollapsedSectionsAndShowsNoResultsState() throws {
        app.launch()

        let searchField = app.searchFields.firstMatch
        XCTAssertTrue(searchField.waitForExistence(timeout: 10), "built-in search field renders on iOS")

        let darkRow = row("Settings should follow dark mode")
        let syncRow = row("Increase sync button tap target")
        let digestRow = row("Group daily digest notes cleanly")
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))

        // Type query matching message preview ("44 pt") -> matching row only.
        searchField.tap()
        searchField.typeText("44 pt\n")
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
        XCTAssertTrue(darkRow.waitForNonExistence(timeout: 5))
        XCTAssertTrue(digestRow.waitForNonExistence(timeout: 5))
        screenshot("ios-search-matching-rows")

        // Clear search -> full list restored.
        clearSearchField(searchField)
        XCTAssertTrue(digestRow.waitForExistence(timeout: 5))
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))

        // Switch to By area mode, collapse Settings, then search for its row -> visible during search, collapsed after clear.
        let groupToggle = app.buttons["feedback-group-by-area"].firstMatch
        XCTAssertTrue(groupToggle.waitForExistence(timeout: 5))
        groupToggle.tap()

        let settingsSection = app.buttons["feedback-area-section-settings"].firstMatch
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        settingsSection.tap()
        XCTAssertEqual(settingsSection.value as? String, "Collapsed")
        XCTAssertTrue(darkRow.waitForNonExistence(timeout: 5))

        searchField.tap()
        searchField.typeText("dark mode\n")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5), "matching row inside collapsed section must be visible")
        XCTAssertFalse(syncRow.exists)
        screenshot("ios-search-collapsed-section-match")

        clearSearchField(searchField)
        XCTAssertTrue(settingsSection.waitForExistence(timeout: 5))
        XCTAssertEqual(settingsSection.value as? String, "Collapsed", "clearing search restores section collapse state")
        XCTAssertTrue(darkRow.waitForNonExistence(timeout: 5))

        // Switch back to flat mode and verify distinct no-results state.
        groupToggle.tap()
        searchField.tap()
        searchField.typeText("zzznomatch\n")

        let noResults = app.descendants(matching: .any)["feedback-search-empty"].firstMatch
        XCTAssertTrue(noResults.waitForExistence(timeout: 5), "no-results state shows distinct from empty/loading")
        XCTAssertFalse(app.descendants(matching: .any)["feedback-empty"].firstMatch.exists)
        XCTAssertFalse(app.descendants(matching: .any)["feedback-list-loading"].firstMatch.exists)
        screenshot("ios-search-no-results")

        let clearButton = app.buttons["feedback-search-clear"].firstMatch
        XCTAssertTrue(clearButton.waitForExistence(timeout: 5))
        clearButton.tap()
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))
        XCTAssertTrue(noResults.waitForNonExistence(timeout: 5))
    }

    func testLeavingFeedbackScreenClearsSearchQueryOnReturn() throws {
        app.launchArguments += ["-DemoSearchHostShell"]
        app.launch()

        let searchField = app.searchFields.firstMatch
        XCTAssertTrue(searchField.waitForExistence(timeout: 10))

        let darkRow = row("Settings should follow dark mode")
        let syncRow = row("Increase sync button tap target")
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))

        searchField.tap()
        searchField.typeText("dark mode\n")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
        XCTAssertTrue(syncRow.waitForNonExistence(timeout: 5))

        // Leave Feedback tab for Home and return -> query cleared, full list visible.
        app.tabBars.buttons["Home"].firstMatch.tap()
        XCTAssertTrue(app.descendants(matching: .any)["demo-home-screen"].firstMatch.waitForExistence(timeout: 5))

        app.tabBars.buttons["Feedback"].firstMatch.tap()
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5), "returning to Feedback must clear previous search query")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
    }

    func testExternalHostSearchDrivesListWithoutDuplicateSearchField() throws {
        app.launchArguments += ["-DemoSearchHostShell", "-DemoSearchExternal"]
        app.launch()

        let hostField = app.textFields["demo-host-search-field"].firstMatch
        XCTAssertTrue(hostField.waitForExistence(timeout: 10))
        XCTAssertEqual(app.searchFields.count, 0, "external search mode must not attach a second built-in search field")

        let darkRow = row("Settings should follow dark mode")
        let syncRow = row("Increase sync button tap target")
        XCTAssertTrue(syncRow.waitForExistence(timeout: 5))

        hostField.tap()
        hostField.typeText("dark mode")
        XCTAssertTrue(darkRow.waitForExistence(timeout: 5))
        XCTAssertTrue(syncRow.waitForNonExistence(timeout: 5))
    }

    private func clearSearchField(_ searchField: XCUIElement) {
        let clear = searchField.buttons["Clear text"].firstMatch
        if clear.waitForExistence(timeout: 2), clear.isHittable {
            clear.tap()
        } else {
            let cancel = app.buttons["Cancel"].firstMatch
            if cancel.waitForExistence(timeout: 2), cancel.isHittable {
                cancel.tap()
                return
            }
            searchField.tap()
            if let text = searchField.value as? String, !text.isEmpty {
                searchField.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: text.count))
            }
        }
        let cancel = app.buttons["Cancel"].firstMatch
        if cancel.exists, cancel.isHittable {
            cancel.tap()
        }
    }

    private func row(_ title: String) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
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
