#if os(macOS)
import AgentChatKit
import AppKit
@testable import FeedbackKit
import SwiftUI
import Testing

@MainActor
struct FeedbackMacAlignmentRenderingTests {
    private func render<Content: View>(
        _ content: Content,
        width: CGFloat,
        height: CGFloat,
        scheme: ColorScheme
    ) throws -> NSBitmapImageRep {
        let background = scheme == .dark
            ? Color(red: 28 / 255, green: 28 / 255, blue: 30 / 255)
            : Color(red: 242 / 255, green: 242 / 255, blue: 247 / 255)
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

    private func firstMatchingX(
        in bitmap: NSBitmapImageRep,
        xRange: Range<Int>,
        matching: (NSColor) -> Bool
    ) -> Int? {
        for xCoord in xRange {
            for yCoord in 0..<bitmap.pixelsHigh {
                guard let color = bitmap.colorAt(x: xCoord, y: yCoord)?.usingColorSpace(.sRGB) else { continue }
                if matching(color) { return xCoord }
            }
        }
        return nil
    }

    private func lastMatchingX(
        in bitmap: NSBitmapImageRep,
        xRange: Range<Int>,
        matching: (NSColor) -> Bool
    ) -> Int? {
        for xCoord in xRange.reversed() {
            for yCoord in 0..<bitmap.pixelsHigh {
                guard let color = bitmap.colorAt(x: xCoord, y: yCoord)?.usingColorSpace(.sRGB) else { continue }
                if matching(color) { return xCoord }
            }
        }
        return nil
    }

    private func isStrongAmber(_ color: NSColor) -> Bool {
        color.redComponent - color.blueComponent > 0.35
    }

    private func isTextInk(_ color: NSColor, against background: NSColor) -> Bool {
        let colorLuma = 0.2126 * color.redComponent + 0.7152 * color.greenComponent + 0.0722 * color.blueComponent
        let bgLuma = 0.2126 * background.redComponent + 0.7152 * background.greenComponent + 0.0722 * background.blueComponent
        let neutral = abs(color.redComponent - color.blueComponent) < 0.12
        return neutral && abs(colorLuma - bgLuma) > 0.12
    }

    private func renderWaitingRow(_ thread: FeedbackThread, scheme: ColorScheme) throws -> NSBitmapImageRep {
        try render(
            FeedbackThreadRow(
                route: .thread(thread.id), title: thread.title, date: nil, isStacked: false, isSelected: false,
                thread: thread, custom: nil, isExpanded: false, open: {}, toggleExpanded: {}
            )
            .padding(.leading, FeedbackCardMetrics.macSegmentLeadingPadding(tone: .waiting, position: .bottom))
            .overlay(alignment: .leading) {
                Capsule()
                    .fill(ChatTheme.standard.toneWaiting.opacity(scheme == .dark ? 0.78 : 0.68))
                    .frame(width: FeedbackCardMetrics.accentBarWidth)
                    .padding(.vertical, 4)
            }
            .padding(FeedbackCardMetrics.macRowInsets),
            width: 300,
            height: 52,
            scheme: scheme
        )
    }

    private func renderRegularRow(
        _ thread: FeedbackThread,
        isUnread: Bool,
        width: CGFloat = 300,
        scheme: ColorScheme
    ) throws -> NSBitmapImageRep {
        try render(
            FeedbackThreadRow(
                route: .thread(thread.id), title: thread.title, date: nil, isStacked: false, isSelected: false,
                thread: thread, custom: nil, isExpanded: false, isUnread: isUnread, open: {}, toggleExpanded: {}
            )
            .padding(FeedbackCardMetrics.macRowInsets),
            width: width,
            height: 52,
            scheme: scheme
        )
    }

    private func renderSectionHeader(scheme: ColorScheme) throws -> NSBitmapImageRep {
        try render(
            HStack(spacing: ChatSpace.xs) {
                Text("Feedback").chatTextStyle(.meta).fontWeight(.semibold).foregroundStyle(ChatTheme.standard.inkQuiet)
                FeedbackCountBadge(count: 1, tone: .muted)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, ChatSpace.md)
            .padding(.vertical, 6),
            width: 300,
            height: 32,
            scheme: scheme
        )
    }

    @Test func macOSSidebarWaitingBarsSectionHeaderAndRowsShareUnifiedLeadingRailAndCleanBarGap() throws {
        let waitingThread = FeedbackThread(
            id: "t-wait", title: "Confirm export date format", createdAt: "2026-12-09T07:00:00Z",
            agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true), area: "Settings"
        )
        let regularThread = FeedbackThread(
            id: "t-regular", title: "Closed: keeping existing sort rule", createdAt: "2026-12-09T07:30:00Z",
            agent: FeedbackThreadAgent(state: .idle), area: "Threads",
            lastAgentAt: "2026-12-09T07:33:54Z", lastSentAt: nil
        )

        for scheme in [ColorScheme.light, .dark] {
            let headerBitmap = try render(
                FeedbackNeedsYouSectionHeader(count: 1)
                    .padding(.leading, FeedbackCardMetrics.macSegmentLeadingPadding(tone: .waiting, position: .top))
                    .padding(FeedbackCardMetrics.macRowInsets),
                width: 300,
                height: 36,
                scheme: scheme
            )
            let waitingBitmap = try renderWaitingRow(waitingThread, scheme: scheme)
            let sectionBitmap = try renderSectionHeader(scheme: scheme)
            let regularBitmap = try renderRegularRow(regularThread, isUnread: true, scheme: scheme)

            let waitingBg = try #require(waitingBitmap.colorAt(x: 1, y: 1)?.usingColorSpace(.sRGB))
            let sectionBg = try #require(sectionBitmap.colorAt(x: 1, y: 1)?.usingColorSpace(.sRGB))
            let regularBg = try #require(regularBitmap.colorAt(x: 1, y: 1)?.usingColorSpace(.sRGB))

            let headerBarMinX = try #require(firstMatchingX(in: headerBitmap, xRange: 0..<30, matching: isStrongAmber))
            let rowBarMinX = try #require(firstMatchingX(in: waitingBitmap, xRange: 0..<30, matching: isStrongAmber))
            let rowBarMaxX = try #require(lastMatchingX(in: waitingBitmap, xRange: 0..<30, matching: isStrongAmber))
            let waitingTextMinX = try #require(firstMatchingX(
                in: waitingBitmap, xRange: (rowBarMaxX + 1)..<60, matching: { isTextInk($0, against: waitingBg) }
            ))
            let sectionMinX = try #require(firstMatchingX(
                in: sectionBitmap, xRange: 0..<40, matching: { isTextInk($0, against: sectionBg) }
            ))
            let regularMinX = try #require(firstMatchingX(
                in: regularBitmap, xRange: 0..<40, matching: { isTextInk($0, against: regularBg) }
            ))

            #expect(abs(headerBarMinX - rowBarMinX) <= 1)
            #expect(abs(rowBarMinX - sectionMinX) <= 2)
            #expect(abs(regularMinX - sectionMinX) <= 2)
            #expect(waitingTextMinX - rowBarMaxX - 1 >= 7)
        }
    }

    @Test func unreadNonAskingReplyRowRendersVisibleAccentDotInLightAndDarkMode() throws {
        let regularThread = FeedbackThread(
            id: "t-unread", title: "Closed: keeping existing sort rule", createdAt: "2026-12-09T07:30:00Z",
            agent: FeedbackThreadAgent(state: .idle), area: "Threads",
            lastAgentAt: "2026-12-09T07:33:54Z", lastSentAt: nil
        )
        for scheme in [ColorScheme.light, .dark] {
            let unreadBitmap = try renderRegularRow(regularThread, isUnread: true, width: 320, scheme: scheme)
            let readBitmap = try renderRegularRow(regularThread, isUnread: false, width: 320, scheme: scheme)
            let diffPixels = changedPixelCount(between: unreadBitmap, and: readBitmap)
            #expect(diffPixels >= 20, "unread dot must render visibly in \(scheme) (diff=\(diffPixels))")
        }
    }

    private func changedPixelCount(between first: NSBitmapImageRep, and second: NSBitmapImageRep) -> Int {
        var count = 0
        for yCoord in 0..<min(first.pixelsHigh, second.pixelsHigh) {
            for xCoord in 0..<min(first.pixelsWide, second.pixelsWide) {
                guard let firstColor = first.colorAt(x: xCoord, y: yCoord)?.usingColorSpace(.sRGB),
                      let secondColor = second.colorAt(x: xCoord, y: yCoord)?.usingColorSpace(.sRGB)
                else { continue }
                let delta = abs(firstColor.redComponent - secondColor.redComponent)
                    + abs(firstColor.greenComponent - secondColor.greenComponent)
                    + abs(firstColor.blueComponent - secondColor.blueComponent)
                if delta > 0.25 { count += 1 }
            }
        }
        return count
    }
}
#endif
