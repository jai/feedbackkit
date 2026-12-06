#if os(macOS)
import AgentChatKit
import AppKit
@testable import FeedbackKit
import SwiftUI
import Testing

@MainActor
struct FeedbackCardSurfaceRenderingTests {
    private func render<Content: View>(
        _ content: Content,
        width: CGFloat,
        height: CGFloat? = nil,
        scheme: ColorScheme
    ) throws -> NSBitmapImageRep {
        let background = scheme == .dark ? Color(red: 28 / 255, green: 28 / 255, blue: 30 / 255) : Color(red: 242 / 255, green: 242 / 255, blue: 247 / 255)
        let framed = content
            .frame(width: width, height: height, alignment: .topLeading)
            .background(background)
            .environment(\.chatTheme, ChatTheme.standard)
            .environment(\.colorScheme, scheme)
        let renderer = ImageRenderer(content: framed)
        renderer.scale = 1
        let image = try #require(renderer.cgImage)
        return NSBitmapImageRep(cgImage: image)
    }

    private func warmPixelCount(in bitmap: NSBitmapImageRep) -> Int {
        var count = 0
        for y in 0..<bitmap.pixelsHigh {
            for x in 0..<bitmap.pixelsWide {
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.sRGB) else { continue }
                if color.redComponent > color.blueComponent + 0.12 {
                    count += 1
                }
            }
        }
        return count
    }

    @Test func needsYouHeaderRendersWarmAttentionAccentInLightAndDarkMode() throws {
        for scheme in [ColorScheme.light, .dark] {
            let bitmap = try render(
                FeedbackNeedsYouSectionHeader(count: 2)
                    .padding(12)
                    .feedbackInlineCard(.waiting)
                    .padding(12),
                width: 340,
                height: 76,
                scheme: scheme
            )
            let warmPixels = warmPixelCount(in: bitmap)
            #expect(warmPixels > 200, "Needs you header in \(scheme) should render warm accent pixels (got \(warmPixels))")
        }
    }

    @Test func shippedSectionAndReleaseNoteRenderInlineCardsInLightAndDarkMode() throws {
        let repo = URL(string: "https://github.com/example/notes")!
        let release = FeedbackShipped.Release(tag: "v1.4.0", name: "Build 42", url: repo)
        let shipped = FeedbackShipped(
            commits: [
                .init(
                    sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
                    title: "fix(ui): polish cards",
                    url: repo,
                    checks: .success,
                    release: release
                ),
            ],
            prs: []
        )

        for scheme in [ColorScheme.light, .dark] {
            let shippedBitmap = try render(
                FeedbackShippedSection(shipped: shipped).padding(.vertical, 8),
                width: 380,
                height: nil,
                scheme: scheme
            )
            let releaseBitmap = try render(
                FeedbackReleaseNote(release: release).padding(.vertical, 8),
                width: 380,
                height: nil,
                scheme: scheme
            )
            #expect(shippedBitmap.pixelsHigh > 60)
            #expect(releaseBitmap.pixelsHigh > 50)
        }
    }
}
#endif
