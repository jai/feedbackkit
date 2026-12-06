import UIKit
import XCTest

/// Verifies the inset rounded card surfaces and warm highlighted "Needs you" top section on iPhone across Light and
/// Dark modes, measured directly from rendered pixels.
@MainActor
final class FeedbackRowSurfaceUITests: XCTestCase {
    private var app: XCUIApplication!

    override func setUp() async throws {
        continueAfterFailure = false
    }

    /// The demo in one appearance, by its own switch (`FEEDBACKKIT_DEMO_APPEARANCE`): a test's change of the
    /// simulator's appearance did not reach the app on CI.
    private func launch(appearance: String) {
        app = XCUIApplication()
        // The mock, whatever the hidden setting says on this simulator, and no chat archived by an earlier run.
        app.launchArguments += ["-liveWorkerEnabled", "NO", "-FeedbackKit.archivedThreads", "()"]
        app.launchEnvironment["FEEDBACKKIT_DEMO_APPEARANCE"] = appearance
        app.launch()
    }

    /// Verifies that standard feedback rows render inside crisp inset rounded cards surrounded by page ground on both
    /// outer edges and between rows, and that the highlighted "Needs you" top section renders with a distinct warm
    /// surface above standard rows in both Light and Dark mode.
    func testInsetCardsAndNeedsYouSurfaceRenderCleanlyInLightAndDarkMode() throws {
        for appearance in ["light", "dark"] {
            try verifySurfaces(appearance: appearance)
        }
    }

    private func verifySurfaces(appearance: String) throws {
        launch(appearance: appearance)
        defer { app.terminate() }

        let needsYouHeader = app.descendants(matching: .any)["feedback-needs-you-section-header"].firstMatch
        XCTAssertTrue(needsYouHeader.waitForExistence(timeout: 10), "\(appearance): Needs you header must be visible")

        let regularTitle = app.staticTexts["Fix swipe-to-archive animation stutter"].firstMatch
        XCTAssertTrue(regularTitle.waitForExistence(timeout: 10), "\(appearance): regular row must be visible")
        XCTAssertLessThan(
            needsYouHeader.frame.minY,
            regularTitle.frame.minY,
            "\(appearance): Needs you section must sit above regular feedback rows"
        )

        let shot = XCUIScreen.main.screenshot()
        let attachment = XCTAttachment(screenshot: shot)
        attachment.name = "rows-\(appearance)"
        attachment.lifetime = .keepAlways
        add(attachment)

        let screen = app.windows.firstMatch.frame
        let pageGround = try colour(shot, at: CGPoint(x: screen.minX + 2, y: regularTitle.frame.midY), in: screen)
        let trailingMargin = try colour(shot, at: CGPoint(x: screen.maxX - 2, y: regularTitle.frame.midY), in: screen)
        XCTAssertEqual(pageGround.reduce(0, +) < 3 * 128, appearance == "dark", "\(appearance): page ground mismatch")
        XCTAssertTrue(same(pageGround, trailingMargin), "\(appearance): outer gutters should match page ground")

        let cardGround = try colour(shot, at: CGPoint(x: regularTitle.frame.maxX + 4, y: regularTitle.frame.midY), in: screen)
        XCTAssertFalse(same(cardGround, pageGround), "\(appearance): inset card must contrast against page ground")

        let waitingGround = try colour(shot, at: CGPoint(x: screen.midX, y: needsYouHeader.frame.midY), in: screen)
        XCTAssertFalse(same(waitingGround, pageGround), "\(appearance): Needs you card must stand out from page")
        XCTAssertFalse(same(waitingGround, cardGround), "\(appearance): Needs you warm card must differ from neutral card")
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
