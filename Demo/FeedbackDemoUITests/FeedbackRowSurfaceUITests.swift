import UIKit
import XCTest

/// Verifies the inset rounded card surfaces, warm highlighted "Needs you" top section, and selected-row contrast
/// across iPhone and iPad split layouts in Light and Dark modes, measured directly from rendered pixels.
@MainActor
final class FeedbackRowSurfaceUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() {
        continueAfterFailure = false
    }

    /// The demo in one appearance, by its own switch (`FEEDBACKKIT_DEMO_APPEARANCE`): a test's change of the
    /// simulator's appearance did not reach the app on CI.
    private func launch(appearance: String) {
        app = XCUIApplication.demo()
        // The mock, whatever the hidden setting says on this simulator, and no chat archived or selected from earlier.
        app.launchArguments += [
            "-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()", "-DemoResetSavedSelection",
        ]
        app.launchEnvironment["FEEDBACKKIT_DEMO_APPEARANCE"] = appearance
        app.launch()
    }

    /// Verifies that standard feedback rows render inside crisp inset rounded cards surrounded by page ground,
    /// that the warm "Needs you" top section stands out from both page and neutral cards, and that selected rows on
    /// regular-width split views stand out cleanly from both page ground and unselected cards in Light and Dark modes.
    func testInsetCardsAndNeedsYouSurfaceRenderCleanlyInLightAndDarkMode() async throws {
        for appearance in ["light", "dark"] {
            try await verifySurfaces(appearance: appearance)
        }
    }

    /// Verifies that the selected row, once a hardware keyboard gives it focus, draws nothing outside its rounded card:
    /// iPadOS drew its square tint-coloured focus ring round the whole full-width list cell, over the card.
    func testFocusedSelectedRowDrawsNoRingOutsideItsCard() async throws {
        try XCTSkipUnless(UIDevice.current.userInterfaceIdiom == .pad, "The split list with selection runs on iPad")
        launch(appearance: "light")
        defer { app.terminate() }

        let statusBar = app.descendants(matching: .any)["feedback-status-filter-bar"].firstMatch
        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let digestRow = row("Group daily digest notes cleanly")
        XCTAssertTrue(statusBar.waitForExistence(timeout: 10), "filter bar must be visible")
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10), "Needs you header must be visible")
        let screen = app.windows.firstMatch.frame
        try XCTSkipUnless(statusBar.frame.width < screen.width - 100, "The list must sit beside the conversation")
        // The list's own scroll view: the cell, and so the ring, spans its whole width, past the status bar.
        let header = CGPoint(x: needsYouHeader.frame.midX, y: needsYouHeader.frame.midY)
        let list = try XCTUnwrap(
            app.collectionViews.allElementsBoundByIndex.map(\.frame).first {
                $0.minX <= screen.minX + 1 && $0.width < screen.width - 100 && $0.contains(header)
            },
            "the list's collection view must hold the Needs you header"
        )

        try await open(
            digestRow, showing: "Should the digest group notes by folder or by date?", appearance: "light",
            screen: screen
        )
        // A hardware key turns on iPadOS keyboard focus, as an attached iPad keyboard does.
        app.typeKey(.downArrow, modifierFlags: [])
        app.typeKey(.upArrow, modifierFlags: [])

        let ground = try colour(
            XCUIScreen.main.screenshot(), at: CGPoint(x: list.minX + 4, y: needsYouHeader.frame.minY - 6), in: screen
        )
        let top = needsYouHeader.frame.minY
        let bottom = min(screen.maxY - 40, top + 600)
        // The focus look animates in: sample once two screenshots in a row agree.
        var previous: [String]?
        var settled: [String] = []
        let steady = await waitForUICondition(timeout: 5) {
            guard let current = try? self.gutterMarks(
                XCUIScreen.main.screenshot(), list: list, rows: top ... bottom, ground: ground, screen: screen
            ) else {
                return false
            }
            defer { previous = current }
            settled = current
            return previous == current
        }
        XCTAssertTrue(steady, "the focused list must settle")
        _ = capture("rows-focused-light")
        XCTAssertTrue(
            settled.isEmpty,
            "The list gutters must stay page ground \(ground) round the focused row; drawn at \(settled.prefix(8))"
        )
    }

    /// Every pixel down both outer edges of the list, beside the rows, that is not page ground.
    private func gutterMarks(
        _ shot: XCUIScreenshot, list: CGRect, rows: ClosedRange<CGFloat>, ground: [Int], screen: CGRect
    ) throws -> [String] {
        var found: [String] = []
        for x in [list.minX + 1.5, list.minX + 3, list.maxX - 1.5, list.maxX - 3] {
            for y in stride(from: rows.lowerBound, through: rows.upperBound, by: 3) {
                let pixel = try colour(shot, at: CGPoint(x: x, y: y), in: screen)
                if !same(pixel, ground) {
                    found.append("(\(Int(x)), \(Int(y))) \(pixel)")
                }
            }
        }
        return found
    }

    private func verifySurfaces(appearance: String) async throws {
        launch(appearance: appearance)
        defer { app.terminate() }

        let statusBar = app.descendants(matching: .any)["feedback-status-filter-bar"].firstMatch
        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        let regularRow = row("Fix swipe-to-archive animation stutter")
        XCTAssertTrue(statusBar.waitForExistence(timeout: 10), "\(appearance): filter bar must be visible")
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10), "\(appearance): Needs you header must be visible")
        XCTAssertTrue(regularRow.waitForExistence(timeout: 10), "\(appearance): regular row must be visible")
        XCTAssertLessThan(
            needsYouHeader.frame.minY,
            regularRow.frame.minY,
            "\(appearance): Needs you section must sit above regular feedback rows"
        )

        let screen = app.windows.firstMatch.frame
        let listFrame = statusBar.frame
        let isSplitLayout = listFrame.width < screen.width - 100
        if isSplitLayout {
            // A wide layout opens the most recent chat, which is the regular row. With the Needs you row open instead,
            // the regular row shows the card of a row that is not selected.
            try await open(
                row("Group daily digest notes cleanly"),
                showing: "Should the digest group notes by folder or by date?", appearance: appearance, screen: screen
            )
        }

        let shot = capture("rows-\(appearance)")

        let pageGround = try colour(shot, at: CGPoint(x: listFrame.minX + 4, y: regularRow.frame.midY), in: screen)
        let trailingMargin = try colour(shot, at: CGPoint(x: listFrame.maxX - 4, y: regularRow.frame.midY), in: screen)
        XCTAssertEqual(pageGround.reduce(0, +) < 3 * 128, appearance == "dark", "\(appearance): page ground mismatch")
        XCTAssertTrue(same(pageGround, trailingMargin), "\(appearance): outer gutters should match page ground")

        let cardGround = try cardBackgroundColour(for: regularRow, in: shot, screen: screen)
        XCTAssertFalse(same(cardGround, pageGround), "\(appearance): inset card must contrast against page ground")

        let waitingGround = try colour(
            shot, at: CGPoint(x: needsYouHeader.frame.midX, y: needsYouHeader.frame.midY), in: screen
        )
        XCTAssertFalse(same(waitingGround, pageGround), "\(appearance): Needs you card must stand out from page")
        XCTAssertFalse(same(waitingGround, cardGround), "\(appearance): Needs you warm card must differ from neutral card")

        if isSplitLayout {
            try await verifySplitSelectionSurfaces(
                appearance: appearance,
                initialShot: shot,
                screen: screen,
                pageGround: pageGround,
                unselectedCardGround: cardGround,
                regularRow: regularRow
            )
        }
    }

    private func verifySplitSelectionSurfaces(
        appearance: String,
        initialShot: XCUIScreenshot,
        screen: CGRect,
        pageGround: [Int],
        unselectedCardGround: [Int],
        regularRow: XCUIElement
    ) async throws {
        // The open Needs you row must stay distinct from both page and neutral card.
        let digestRow = row("Group daily digest notes cleanly")
        let selectedWaiting = try cardBackgroundColour(for: digestRow, in: initialShot, screen: screen)
        XCTAssertFalse(same(selectedWaiting, pageGround), "\(appearance): selected Needs you row must stand out from page")
        XCTAssertFalse(same(selectedWaiting, unselectedCardGround), "\(appearance): selected Needs you row must differ from neutral card")

        // Tapping a regular row selects it in the sidebar: selected fill must stand out from BOTH page and unselected card.
        try await open(regularRow, showing: "Swiping a note to archive drops frames", appearance: appearance, screen: screen)

        let selectedShot = capture("rows-selected-\(appearance)")
        let selectedCard = try cardBackgroundColour(for: regularRow, in: selectedShot, screen: screen)
        XCTAssertFalse(
            same(selectedCard, pageGround),
            "\(appearance): selected card \(selectedCard) must stand out clearly from page \(pageGround)"
        )
        XCTAssertFalse(
            same(selectedCard, unselectedCardGround),
            "\(appearance): selected card \(selectedCard) must differ clearly from unselected card \(unselectedCardGround)"
        )
    }

    /// Taps a row, then waits for its detail and the rendered selection fill.
    private func open(_ row: XCUIElement, showing message: String, appearance: String, screen: CGRect) async throws {
        XCTAssertTrue(row.waitForExistence(timeout: 5), "\(appearance): the row to open must be visible")
        let unselected = try cardBackgroundColour(for: row, in: XCUIScreen.main.screenshot(), screen: screen)
        row.tap()
        let detailMessage = app.descendants(matching: .any).matching(
            NSPredicate(format: "label CONTAINS %@", message)
        ).firstMatch
        XCTAssertTrue(detailMessage.waitForExistence(timeout: 5), "\(appearance): tapping row opens detail pane")
        var previous: [Int]?
        let fillSettled = await waitForUICondition(timeout: 5) {
            guard let current = try? self.cardBackgroundColour(for: row, in: XCUIScreen.main.screenshot(), screen: screen),
                  !self.same(current, unselected)
            else {
                previous = nil
                return false
            }
            defer { previous = current }
            return previous == current
        }
        XCTAssertTrue(fillSettled, "\(appearance): selection fill settles before sampling contrast")
    }

    /// Samples inside the row's 11 pt top card padding, centered horizontally so text, badges, and leading bars never interfere.
    private func cardBackgroundColour(
        for row: XCUIElement,
        in shot: XCUIScreenshot,
        screen: CGRect
    ) throws -> [Int] {
        try colour(shot, at: CGPoint(x: row.frame.midX, y: row.frame.minY - 5), in: screen)
    }

    private func row(_ title: String) -> XCUIElement {
        app.buttons.containing(NSPredicate(format: "label == %@", title)).firstMatch
    }

    private func capture(_ name: String) -> XCUIScreenshot {
        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
        if let folder = ProcessInfo.processInfo.environment["FEEDBACKDEMO_SCREENSHOTS"] {
            try? shot.pngRepresentation.write(to: URL(fileURLWithPath: folder).appending(path: "\(name).png"))
        }
        return shot
    }

    /// The screen's colour at a point of the window, as red, green and blue from 0 to 255.
    private func colour(_ shot: XCUIScreenshot, at point: CGPoint, in screen: CGRect) throws -> [Int] {
        let image = try XCTUnwrap(shot.image.cgImage)
        let scale = CGFloat(image.width) / screen.width
        var pixel = [UInt8](repeating: 0, count: 4)
        let space = try XCTUnwrap(CGColorSpace(name: CGColorSpace.sRGB))
        let context = try XCTUnwrap(CGContext(
            data: &pixel, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4,
            space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
        ))
        // Draw the screenshot so the pixel asked for lands on the context's one pixel; its origin is bottom left.
        let across = (point.x * scale).rounded(.down)
        let down = (point.y * scale).rounded(.down)
        context.draw(image, in: CGRect(x: -across, y: down - CGFloat(image.height - 1),
                                       width: CGFloat(image.width), height: CGFloat(image.height)))
        return pixel.prefix(3).map(Int.init)
    }

    private func same(_ one: [Int], _ other: [Int]) -> Bool {
        zip(one, other).allSatisfy { abs($0 - $1) <= 3 }
    }
}
