#if os(macOS)
import AgentChatKit
import AppKit
@testable import FeedbackKit
import SwiftUI
import Testing

@MainActor
struct FeedbackModelChooserRenderingTests {
    private func render<Content: View>(
        _ content: Content,
        width: CGFloat,
        height: CGFloat? = nil,
        scheme: ColorScheme,
        dynamicType: DynamicTypeSize = .large
    ) throws -> NSBitmapImageRep {
        let background = scheme == .dark
            ? Color(red: 28 / 255, green: 28 / 255, blue: 30 / 255)
            : Color(red: 242 / 255, green: 242 / 255, blue: 247 / 255)
        let framed = content
            .padding(12)
            .frame(width: width, height: height, alignment: .leading)
            .background(background)
            .environment(\.chatTheme, ChatTheme.standard)
            .environment(\.colorScheme, scheme)
            .environment(\.dynamicTypeSize, dynamicType)
        let renderer = ImageRenderer(content: framed)
        renderer.scale = 2
        let image = try #require(renderer.cgImage)
        return NSBitmapImageRep(cgImage: image)
    }

    private func nonNeutralPixelCount(in bitmap: NSBitmapImageRep) -> Int {
        var count = 0
        for y in 0..<bitmap.pixelsHigh {
            for x in 0..<bitmap.pixelsWide {
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.sRGB) else { continue }
                let spread = max(color.redComponent, color.greenComponent, color.blueComponent)
                    - min(color.redComponent, color.greenComponent, color.blueComponent)
                if spread > 0.12 {
                    count += 1
                }
            }
        }
        return count
    }

    private func writeProofIfRequested(_ bitmap: NSBitmapImageRep, name: String) throws {
        guard let folder = ProcessInfo.processInfo.environment["FEEDBACKKIT_RENDER_PROOFS"], !folder.isEmpty else {
            return
        }
        let png = try #require(bitmap.representation(using: .png, properties: [:]))
        let url = URL(fileURLWithPath: folder).appending(path: "\(name).png")
        try png.write(to: url)
    }

    private func composerProofCard(selection: FeedbackModelOption, scheme: ColorScheme) -> some View {
        let surface = scheme == .dark
            ? Color(red: 36 / 255, green: 37 / 255, blue: 41 / 255)
            : Color(red: 255 / 255, green: 255 / 255, blue: 255 / 255)
        let stroke = scheme == .dark ? Color.white.opacity(0.14) : Color.black.opacity(0.12)
        return VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("New feedback")
                    .font(.headline)
                Spacer()
                Text("macOS · \(scheme == .dark ? "Dark" : "Light")")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Divider()
            Text("Say what to change in the app. An agent makes the change, tests it and ships a build.")
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .padding(.vertical, 14)
            HStack(spacing: 8) {
                FeedbackModelChooserChipLabel(selection: selection)
                Spacer(minLength: 0)
            }
            HStack(spacing: 10) {
                Image(systemName: "paperclip")
                    .foregroundStyle(.secondary)
                Text("What should change?")
                    .foregroundStyle(.tertiary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                Image(systemName: "arrow.up.circle.fill")
                    .font(.title2)
                    .foregroundStyle(selection.isAuto ? Color.secondary.opacity(0.5) : Color.accentColor)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .background(surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(stroke, lineWidth: 1)
            }
        }
        .padding(16)
        .background(surface.opacity(scheme == .dark ? 0.65 : 0.92), in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(stroke, lineWidth: 1)
        }
    }

    @Test func modelChooserChipRendersCleanlyInLightDarkAndAccessibilitySizes() throws {
        let opus = try #require(FeedbackModelOption.defaultOptions.first { $0.id == "claude-opus-4-6" })

        for scheme in [ColorScheme.light, .dark] {
            let suffix = scheme == .dark ? "dark" : "light"
            let autoBitmap = try render(
                FeedbackModelChooserChipLabel(selection: .auto),
                width: 220,
                height: nil,
                scheme: scheme
            )
            let pinnedBitmap = try render(
                FeedbackModelChooserChipLabel(selection: opus),
                width: 220,
                height: nil,
                scheme: scheme
            )
            let largeTypeBitmap = try render(
                FeedbackModelChooserChipLabel(selection: opus),
                width: 320,
                height: nil,
                scheme: scheme,
                dynamicType: .accessibility3
            )
            let autoCard = try render(
                composerProofCard(selection: .auto, scheme: scheme),
                width: 520,
                height: nil,
                scheme: scheme
            )
            let pinnedCard = try render(
                composerProofCard(selection: opus, scheme: scheme),
                width: 520,
                height: nil,
                scheme: scheme
            )
            try writeProofIfRequested(autoCard, name: "macos-model-chooser-auto-\(suffix)")
            try writeProofIfRequested(pinnedCard, name: "macos-model-chooser-pinned-\(suffix)")
            #expect(autoBitmap.pixelsWide == 440)
            #expect(autoBitmap.pixelsHigh >= 48)
            #expect(pinnedBitmap.pixelsWide == 440)
            #expect(pinnedBitmap.pixelsHigh >= 48)
            #expect(largeTypeBitmap.pixelsHigh >= autoBitmap.pixelsHigh)
            #expect(nonNeutralPixelCount(in: pinnedBitmap) > nonNeutralPixelCount(in: autoBitmap))
        }
    }
}
#endif
