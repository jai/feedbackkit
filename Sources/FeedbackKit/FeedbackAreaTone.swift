import SwiftUI
#if canImport(UIKit)
import UIKit
#elseif canImport(AppKit)
import AppKit
#endif

/// A deterministic, WCAG-AA readable accent tone assigned to a `FeedbackArea` so row pills, filter chips, and grouped
/// section headers visually connect without colliding with status tones (green shipped, orange waiting, red error).
public enum FeedbackAreaTone: String, CaseIterable, Equatable, Hashable, Sendable {
    case blue
    case purple
    case teal
    case amber
    case pink
    case indigo
    case emerald
    case coral
    case plum

    /// Normalized sRGB triplet in `[0, 1]`, kept pure so unit tests can assert WCAG-AA contrast without UI frameworks.
    struct RGB: Equatable, Sendable {
        let red: Double
        let green: Double
        let blue: Double

        init(_ red: Int, _ green: Int, _ blue: Int) {
            self.red = Double(red) / 255.0
            self.green = Double(green) / 255.0
            self.blue = Double(blue) / 255.0
        }

        init(red: Double, green: Double, blue: Double) {
            self.red = red
            self.green = green
            self.blue = blue
        }

        var swiftUIColor: Color {
            Color(.sRGB, red: red, green: green, blue: blue, opacity: 1)
        }

        /// Alpha-blends this foreground color over `background` at `alpha` in sRGB space.
        func blended(over background: RGB, alpha: Double) -> RGB {
            RGB(
                red: red * alpha + background.red * (1 - alpha),
                green: green * alpha + background.green * (1 - alpha),
                blue: blue * alpha + background.blue * (1 - alpha)
            )
        }

        /// Mixes this color toward `target` by `fraction` (`0...1`), used for Increased Contrast mode.
        func mixed(toward target: RGB, by fraction: Double) -> RGB {
            blended(over: target, alpha: 1 - fraction)
        }

        /// WCAG 2.1 relative luminance in `[0, 1]`.
        var relativeLuminance: Double {
            func linear(_ channel: Double) -> Double {
                channel <= 0.04045 ? channel / 12.92 : pow((channel + 0.055) / 1.055, 2.4)
            }
            return 0.2126 * linear(red) + 0.7152 * linear(green) + 0.0722 * linear(blue)
        }

        /// WCAG 2.1 contrast ratio between two sRGB colors (`1.0...21.0`).
        static func contrastRatio(between lhs: RGB, and rhs: RGB) -> Double {
            let lhsLuminance = lhs.relativeLuminance
            let rhsLuminance = rhs.relativeLuminance
            let lighter = max(lhsLuminance, rhsLuminance)
            let darker = min(lhsLuminance, rhsLuminance)
            return (lighter + 0.05) / (darker + 0.05)
        }
    }

    var lightForegroundRGB: RGB {
        switch self {
        case .blue: RGB(20, 88, 196)
        case .purple: RGB(114, 48, 194)
        case .teal: RGB(8, 106, 112)
        case .amber: RGB(144, 82, 4)
        case .pink: RGB(170, 32, 98)
        case .indigo: RGB(62, 64, 192)
        case .emerald: RGB(10, 110, 68)
        case .coral: RGB(168, 54, 20)
        case .plum: RGB(148, 38, 154)
        }
    }

    var lightTintRGB: RGB {
        switch self {
        case .blue: RGB(37, 118, 235)
        case .purple: RGB(147, 78, 224)
        case .teal: RGB(20, 152, 160)
        case .amber: RGB(217, 142, 16)
        case .pink: RGB(219, 68, 136)
        case .indigo: RGB(94, 96, 224)
        case .emerald: RGB(28, 158, 104)
        case .coral: RGB(224, 94, 54)
        case .plum: RGB(188, 68, 194)
        }
    }

    var darkForegroundRGB: RGB {
        switch self {
        case .blue: RGB(118, 188, 255)
        case .purple: RGB(208, 162, 255)
        case .teal: RGB(98, 218, 220)
        case .amber: RGB(250, 200, 84)
        case .pink: RGB(255, 144, 194)
        case .indigo: RGB(166, 172, 255)
        case .emerald: RGB(102, 220, 166)
        case .coral: RGB(255, 158, 124)
        case .plum: RGB(234, 148, 240)
        }
    }

    var darkTintRGB: RGB {
        switch self {
        case .blue: RGB(64, 156, 255)
        case .purple: RGB(168, 108, 255)
        case .teal: RGB(48, 192, 198)
        case .amber: RGB(245, 176, 36)
        case .pink: RGB(242, 86, 158)
        case .indigo: RGB(118, 124, 255)
        case .emerald: RGB(52, 196, 134)
        case .coral: RGB(244, 114, 74)
        case .plum: RGB(206, 98, 214)
        }
    }

    func foregroundRGB(isDark: Bool, highContrast: Bool) -> RGB {
        let base = isDark ? darkForegroundRGB : lightForegroundRGB
        guard highContrast else { return base }
        return base.mixed(toward: isDark ? RGB(255, 255, 255) : RGB(0, 0, 0), by: 0.2)
    }

    /// Adaptive foreground color for area icons and pill text across Light, Dark, and Increased Contrast appearances.
    public var foreground: Color {
        Self.dynamicColor(
            light: lightForegroundRGB,
            lightHighContrast: foregroundRGB(isDark: false, highContrast: true),
            dark: darkForegroundRGB,
            darkHighContrast: foregroundRGB(isDark: true, highContrast: true)
        )
    }

    /// Adaptive base tint used at soft opacities for capsule washes and hairline borders.
    public var tint: Color {
        Self.dynamicColor(
            light: lightTintRGB,
            lightHighContrast: lightForegroundRGB,
            dark: darkTintRGB,
            darkHighContrast: darkForegroundRGB
        )
    }

    /// Foreground color resolved directly for a SwiftUI `ColorScheme` and contrast setting.
    public func foreground(for colorScheme: ColorScheme, contrast: ColorSchemeContrast = .standard) -> Color {
        foregroundRGB(isDark: colorScheme == .dark, highContrast: contrast == .increased).swiftUIColor
    }

    /// Tint color resolved directly for a SwiftUI `ColorScheme`.
    public func tint(for colorScheme: ColorScheme) -> Color {
        (colorScheme == .dark ? darkTintRGB : lightTintRGB).swiftUIColor
    }

    func pillBackground(for colorScheme: ColorScheme) -> Color {
        tint(for: colorScheme).opacity(colorScheme == .dark ? 0.18 : 0.12)
    }

    func pillBorder(for colorScheme: ColorScheme, contrast: ColorSchemeContrast = .standard) -> Color {
        let base: Double = colorScheme == .dark ? 0.36 : 0.28
        return tint(for: colorScheme).opacity(contrast == .increased ? min(base + 0.24, 0.75) : base)
    }

    func filterBorder(for colorScheme: ColorScheme, contrast: ColorSchemeContrast = .standard) -> Color {
        let base: Double = colorScheme == .dark ? 0.30 : 0.24
        return tint(for: colorScheme).opacity(contrast == .increased ? min(base + 0.24, 0.70) : base)
    }

    func selectedPillBackground(for colorScheme: ColorScheme) -> Color {
        tint(for: colorScheme).opacity(colorScheme == .dark ? 0.22 : 0.16)
    }

    func selectedPillBorder(for colorScheme: ColorScheme, contrast: ColorSchemeContrast = .standard) -> Color {
        let base: Double = colorScheme == .dark ? 0.65 : 0.55
        return tint(for: colorScheme).opacity(contrast == .increased ? min(base + 0.20, 0.90) : base)
    }

    private static func dynamicColor(
        light: RGB, lightHighContrast: RGB, dark: RGB, darkHighContrast: RGB
    ) -> Color {
        #if canImport(UIKit)
        Color(uiColor: UIColor { traits in
            let isDark = traits.userInterfaceStyle == .dark
            let isHighContrast = traits.accessibilityContrast == .high
            let rgb = isDark
                ? (isHighContrast ? darkHighContrast : dark)
                : (isHighContrast ? lightHighContrast : light)
            return UIColor(red: rgb.red, green: rgb.green, blue: rgb.blue, alpha: 1)
        })
        #elseif canImport(AppKit)
        Color(nsColor: NSColor(name: nil) { appearance in
            let match = appearance.bestMatch(from: [
                .aqua, .darkAqua, .accessibilityHighContrastAqua, .accessibilityHighContrastDarkAqua,
            ])
            let isDark = match == .darkAqua || match == .accessibilityHighContrastDarkAqua
            let isHighContrast = match == .accessibilityHighContrastAqua || match == .accessibilityHighContrastDarkAqua
            let rgb = isDark
                ? (isHighContrast ? darkHighContrast : dark)
                : (isHighContrast ? lightHighContrast : light)
            return NSColor(srgbRed: rgb.red, green: rgb.green, blue: rgb.blue, alpha: 1)
        })
        #else
        light.swiftUIColor
        #endif
    }
}
