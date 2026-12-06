#if os(macOS)
import AgentChatKit
import AppKit
@testable import FeedbackKit
import SwiftUI
import Testing

@MainActor
struct FeedbackAreaRenderingTests {
    private func render<Content: View>(
        _ content: Content,
        width: CGFloat,
        height: CGFloat? = nil,
        scheme: ColorScheme
    ) throws -> NSBitmapImageRep {
        let background = scheme == .dark ? Color(red: 28 / 255, green: 28 / 255, blue: 30 / 255) : Color.white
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

    /// Returns pixels whose RGB channels differ noticeably from neutral gray (`max - min > threshold`).
    private func chromaticPoints(in bitmap: NSBitmapImageRep, minChroma: CGFloat = 0.08) -> [(x: Int, y: Int, color: NSColor)] {
        var found: [(Int, Int, NSColor)] = []
        for y in 0..<bitmap.pixelsHigh {
            for x in 0..<bitmap.pixelsWide {
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.sRGB) else { continue }
                let highest = max(color.redComponent, color.greenComponent, color.blueComponent)
                let lowest = min(color.redComponent, color.greenComponent, color.blueComponent)
                if highest - lowest > minChroma {
                    found.append((x, y, color))
                }
            }
        }
        return found
    }

    private func averageRGB(_ points: [(x: Int, y: Int, color: NSColor)]) -> (red: CGFloat, green: CGFloat, blue: CGFloat) {
        let count = CGFloat(max(points.count, 1))
        let red = points.reduce(CGFloat(0)) { $0 + $1.color.redComponent } / count
        let green = points.reduce(CGFloat(0)) { $0 + $1.color.greenComponent } / count
        let blue = points.reduce(CGFloat(0)) { $0 + $1.color.blueComponent } / count
        return (red, green, blue)
    }

    @Test func areaChipsRenderDistinctNonGrayColorsInLightAndDarkMode() throws {
        for scheme in [ColorScheme.light, .dark] {
            let names = ["Threads", "Workspaces", "Alerts", "Stability"]
            var averages: [(red: CGFloat, green: CGFloat, blue: CGFloat)] = []
            for name in names {
                let bitmap = try render(
                    FeedbackAreaChip(area: FeedbackArea(name: name)).padding(8),
                    width: 150,
                    height: 44,
                    scheme: scheme
                )
                let colored = chromaticPoints(in: bitmap)
                #expect(colored.count > 40, "\(name) in \(scheme) should render chromatic pill pixels")
                averages.append(averageRGB(colored))
            }
            for lhs in 0..<averages.count {
                for rhs in (lhs + 1)..<averages.count {
                    let deltaRed = averages[lhs].red - averages[rhs].red
                    let deltaGreen = averages[lhs].green - averages[rhs].green
                    let deltaBlue = averages[lhs].blue - averages[rhs].blue
                    let distance = sqrt(deltaRed * deltaRed + deltaGreen * deltaGreen + deltaBlue * deltaBlue)
                    #expect(distance > 0.08, "\(names[lhs]) and \(names[rhs]) in \(scheme) should look distinct (distance=\(distance))")
                }
            }
        }
    }

    @Test func collapsibleAreaSectionHeaderRendersInExpandedAndCollapsedStates() throws {
        let group = FeedbackAreaGroup(
            area: FeedbackArea(name: "Threads"),
            threads: [
                FeedbackThread(
                    id: "fb_sec_1",
                    title: "Keep section headers crisp",
                    createdAt: "2026-12-03T00:00:00Z",
                    agent: FeedbackThreadAgent(state: .working, activity: "Building"),
                    shipped: nil,
                    ended: false,
                    initialMessage: "Check disclosure chevron rendering.",
                    area: "Threads"
                ),
            ],
            activeCount: 1
        )
        for scheme in [ColorScheme.light, .dark] {
            let expanded = try render(
                FeedbackAreaSectionHeader(group: group, isCollapsed: false, toggle: {}).padding(.horizontal, 12),
                width: 320,
                height: 36,
                scheme: scheme
            )
            let collapsed = try render(
                FeedbackAreaSectionHeader(group: group, isCollapsed: true, toggle: {}).padding(.horizontal, 12),
                width: 320,
                height: 36,
                scheme: scheme
            )
            #expect(chromaticPoints(in: expanded).count > 20)
            #expect(chromaticPoints(in: collapsed).count > 20)
        }
    }

    @Test func threadRowRendersAreaPillOnTrailingHalfInLightAndDarkMode() throws {
        let thread = FeedbackThread(
            id: "fb_render_1",
            title: "Keep layout tidy",
            createdAt: "2026-12-03T00:00:00Z",
            agent: FeedbackThreadAgent(state: .idle),
            shipped: nil,
            ended: false,
            initialMessage: "Short request preview.",
            area: "Workspaces"
        )
        let row = FeedbackThreadRow(
            route: .thread(thread.id),
            title: thread.title,
            date: nil,
            isStacked: false,
            isSelected: false,
            thread: thread,
            custom: nil,
            isExpanded: false,
            open: {},
            toggleExpanded: {}
        )
        for scheme in [ColorScheme.light, .dark] {
            let bitmap = try render(row.padding(.horizontal, 12), width: 360, height: nil, scheme: scheme)
            let colored = chromaticPoints(in: bitmap)
            #expect(colored.count > 40, "Workspaces pill in \(scheme) should render chromatic pixels")
            let minX = try #require(colored.map(\.x).min())
            let maxX = try #require(colored.map(\.x).max())
            #expect(minX > 180, "Area pill in \(scheme) must sit on the trailing half (minX=\(minX), maxX=\(maxX))")
            #expect(maxX > 280, "Area pill in \(scheme) must align near the trailing edge (maxX=\(maxX))")
        }
    }
}
#endif
