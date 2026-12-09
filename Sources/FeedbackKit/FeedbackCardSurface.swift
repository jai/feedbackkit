import AgentChatKit
import SwiftUI

/// Visual surface tone for inset continuous-corner cards across FeedbackKit views.
enum FeedbackCardTone: Equatable {
    /// Standard inset content card for individual feedback rows on iOS and iPadOS.
    case item
    /// Unified warm-amber attention container for the highlighted "Needs you" top section.
    case waiting
    /// Elevated pinned card for the persistent Coordinator entry.
    case coordinator
    /// Inline detail card inside conversations (`FeedbackShippedSection`, `FeedbackReleaseNote`).
    case inline
}

/// Which edge of a unified multi-row card container a `List` row occupies, so adjacent rows share one continuous outer
/// hairline border, smooth surface gradient, and subtle internal dividers while keeping native swipes and menus.
enum FeedbackCardPosition: Equatable {
    case only
    case top
    case middle
    case bottom

    var roundsTop: Bool {
        self == .only || self == .top
    }

    var roundsBottom: Bool {
        self == .only || self == .bottom
    }

    var showsBottomDivider: Bool {
        self == .top || self == .middle
    }
}

/// Shared geometry and adaptive spacing tokens for FeedbackKit's card surfaces.
enum FeedbackCardMetrics {
    static let waitingRadius: CGFloat = 18
    static let itemRadius: CGFloat = 16
    static let inlineRadius: CGFloat = 14
    static let borderWidth: CGFloat = 1
    static let hairline: CGFloat = 0.5
    static let accentBarWidth: CGFloat = 3
    static let cardSpacing: CGFloat = ChatSpace.sm
    static let sectionGap: CGFloat = ChatSpace.md
    static let rowInsets = EdgeInsets(top: 11, leading: 14, bottom: 11, trailing: 14)
    static let headerInsets = EdgeInsets(top: 11, leading: 14, bottom: 10, trailing: 14)
    static let inlineInsets = EdgeInsets(top: 12, leading: 14, bottom: 12, trailing: 14)
    /// Unified macOS sidebar leading/trailing inset (`ChatSpace.md` = 12 pt) matching filter bars, section headers,
    /// area headers, and empty states on one vertical rail.
    static let macRowHorizontalInset: CGFloat = ChatSpace.md
    static let macRowVerticalInset: CGFloat = 5
    static let macRowInsets = EdgeInsets(
        top: macRowVerticalInset,
        leading: macRowHorizontalInset,
        bottom: macRowVerticalInset,
        trailing: macRowHorizontalInset
    )
    /// Leading content offset for macOS waiting-accent rows (`accentBarWidth` + `ChatSpace.sm` = 11 pt), keeping a
    /// clean `ChatSpace.sm` (8 pt) gap between the 3 pt amber bar and row text — matching the header's `HStack` spacing.
    static let macWaitingContentLeadingPadding: CGFloat = accentBarWidth + ChatSpace.sm

    static func macSegmentDrawsAccentBar(tone: FeedbackCardTone, position: FeedbackCardPosition) -> Bool {
        tone == .waiting && (!position.roundsTop || position == .only)
    }

    static func macSegmentLeadingPadding(tone: FeedbackCardTone, position: FeedbackCardPosition) -> CGFloat {
        macSegmentDrawsAccentBar(tone: tone, position: position) ? macWaitingContentLeadingPadding : 0
    }
}

extension EnvironmentValues {
    /// Outer horizontal margin applied by `.feedbackListCard` / `.feedbackListCardSegment` on iOS. Narrower split-view
    /// sidebars set this to `ChatSpace.md` (12 pt) while stacked phone lists use `ChatSpace.lg` (16 pt).
    @Entry var feedbackCardHorizontalInset: CGFloat = ChatSpace.lg
}

/// Adaptive fills, borders, and internal dividers for `FeedbackCardTone`, tuned for WCAG contrast in Light, Dark, and
/// Increased Contrast modes.
enum FeedbackCardPalette {
    static func cornerRadius(for tone: FeedbackCardTone) -> CGFloat {
        switch tone {
        case .waiting:
            FeedbackCardMetrics.waitingRadius
        case .item, .coordinator:
            FeedbackCardMetrics.itemRadius
        case .inline:
            FeedbackCardMetrics.inlineRadius
        }
    }

    static func selectionFill(
        for tone: FeedbackCardTone,
        theme: ChatTheme,
        colorScheme: ColorScheme,
        contrast: ColorSchemeContrast = .standard
    ) -> Color {
        let isDark = colorScheme == .dark
        let boost: Double = contrast == .increased ? 0.08 : 0
        switch tone {
        case .waiting:
            return theme.toneWaiting.opacity(min((isDark ? 0.24 : 0.16) + boost, 0.45))
        case .item, .coordinator, .inline:
            return Color.accentColor.opacity(min((isDark ? 0.22 : 0.14) + boost, 0.40))
        }
    }

    static func borderColor(
        for tone: FeedbackCardTone,
        theme: ChatTheme,
        colorScheme: ColorScheme,
        contrast: ColorSchemeContrast = .standard,
        isSelected: Bool = false
    ) -> Color {
        let isDark = colorScheme == .dark
        let boost: Double = contrast == .increased ? 0.20 : 0
        if isSelected {
            switch tone {
            case .waiting:
                return theme.toneWaiting.opacity(min((isDark ? 0.68 : 0.56) + boost, 0.92))
            case .item, .coordinator, .inline:
                return Color.accentColor.opacity(min((isDark ? 0.62 : 0.48) + boost, 0.90))
            }
        }
        switch tone {
        case .item, .inline:
            return theme.line.opacity(min((isDark ? 0.34 : 0.22) + boost, 0.80))
        case .coordinator:
            return Color.accentColor.opacity(min((isDark ? 0.36 : 0.24) + boost, 0.78))
        case .waiting:
            return theme.toneWaiting.opacity(min((isDark ? 0.48 : 0.36) + boost, 0.85))
        }
    }

    static func dividerColor(
        for tone: FeedbackCardTone,
        theme: ChatTheme,
        colorScheme: ColorScheme
    ) -> Color {
        let isDark = colorScheme == .dark
        switch tone {
        case .waiting:
            return theme.toneWaiting.opacity(isDark ? 0.26 : 0.20)
        case .coordinator:
            return Color.accentColor.opacity(isDark ? 0.24 : 0.18)
        case .item, .inline:
            return theme.line.opacity(isDark ? 0.28 : 0.20)
        }
    }
}

/// Adaptive card background layer for any `FeedbackCardTone` and multi-row `FeedbackCardPosition`.
struct FeedbackCardBackdrop: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let tone: FeedbackCardTone
    var position: FeedbackCardPosition = .only
    var isSelected = false

    var body: some View {
        ZStack {
            theme.groundCard
            toneOverlay
            if isSelected {
                FeedbackCardPalette.selectionFill(
                    for: tone, theme: theme, colorScheme: colorScheme, contrast: contrast
                )
                .transition(.opacity)
            }
        }
        .animation(ChatMotion.swap, value: isSelected)
    }

    @ViewBuilder private var toneOverlay: some View {
        let isDark = colorScheme == .dark
        switch tone {
        case .item, .inline:
            if isDark {
                theme.groundFill.opacity(0.18)
            }
        case .coordinator:
            LinearGradient(
                colors: [
                    Color.accentColor.opacity(isDark ? 0.12 : 0.06),
                    Color.accentColor.opacity(isDark ? 0.04 : 0.015),
                ],
                startPoint: .top,
                endPoint: .bottom
            )
        case .waiting:
            let (topOpacity, bottomOpacity): (Double, Double) = switch (isDark, position) {
            case (true, .only): (0.24, 0.14)
            case (true, .top): (0.25, 0.18)
            case (true, .middle): (0.18, 0.14)
            case (true, .bottom): (0.18, 0.11)
            case (false, .only): (0.12, 0.06)
            case (false, .top): (0.12, 0.08)
            case (false, .middle): (0.08, 0.06)
            case (false, .bottom): (0.08, 0.05)
            }
            LinearGradient(
                colors: [
                    theme.toneWaiting.opacity(topOpacity),
                    theme.toneWaiting.opacity(bottomOpacity),
                ],
                startPoint: .top,
                endPoint: .bottom
            )
        }
    }
}

/// Strokes only the outer edges of a multi-row card segment so adjacent rows inside one unified container never draw
/// a double horizontal seam.
struct FeedbackOpenCardBorderShape: Shape {
    let radius: CGFloat
    let roundsTop: Bool
    let roundsBottom: Bool

    func path(in rect: CGRect) -> Path {
        let insetRect = rect.insetBy(dx: 0.5, dy: 0.5)
        let corner = min(radius, min(insetRect.width, insetRect.height) / 2)
        if roundsTop, roundsBottom {
            return Path(roundedRect: insetRect, cornerRadius: corner, style: .continuous)
        }
        var path = Path()
        if roundsTop {
            path.move(to: CGPoint(x: insetRect.minX, y: rect.maxY))
            path.addLine(to: CGPoint(x: insetRect.minX, y: insetRect.minY + corner))
            path.addQuadCurve(
                to: CGPoint(x: insetRect.minX + corner, y: insetRect.minY),
                control: CGPoint(x: insetRect.minX, y: insetRect.minY)
            )
            path.addLine(to: CGPoint(x: insetRect.maxX - corner, y: insetRect.minY))
            path.addQuadCurve(
                to: CGPoint(x: insetRect.maxX, y: insetRect.minY + corner),
                control: CGPoint(x: insetRect.maxX, y: insetRect.minY)
            )
            path.addLine(to: CGPoint(x: insetRect.maxX, y: rect.maxY))
        } else if roundsBottom {
            path.move(to: CGPoint(x: insetRect.minX, y: rect.minY))
            path.addLine(to: CGPoint(x: insetRect.minX, y: insetRect.maxY - corner))
            path.addQuadCurve(
                to: CGPoint(x: insetRect.minX + corner, y: insetRect.maxY),
                control: CGPoint(x: insetRect.minX, y: insetRect.maxY)
            )
            path.addLine(to: CGPoint(x: insetRect.maxX - corner, y: insetRect.maxY))
            path.addQuadCurve(
                to: CGPoint(x: insetRect.maxX, y: insetRect.maxY - corner),
                control: CGPoint(x: insetRect.maxX, y: insetRect.maxY)
            )
            path.addLine(to: CGPoint(x: insetRect.maxX, y: rect.minY))
        } else {
            path.move(to: CGPoint(x: insetRect.minX, y: rect.minY))
            path.addLine(to: CGPoint(x: insetRect.minX, y: rect.maxY))
            path.move(to: CGPoint(x: insetRect.maxX, y: rect.minY))
            path.addLine(to: CGPoint(x: insetRect.maxX, y: rect.maxY))
        }
        return path
    }
}

/// Compact capsule count pill shared across section headers ("Needs you", "Feedback", and Feature Areas).
struct FeedbackCountBadge: View {
    enum Tone {
        case waiting
        case active
        case muted
    }

    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    let count: Int
    var tone: Tone = .muted
    #if os(iOS)
    @ScaledMetric(relativeTo: .caption2) private var minWidth = 22.0
    #else
    private let minWidth: CGFloat = 20
    #endif

    var body: some View {
        Text("\(count)")
            .font(theme.font(.caption2).weight(.semibold))
            .monospacedDigit()
            .contentTransition(.numericText(value: Double(count)))
            .foregroundStyle(textColor)
            .frame(minWidth: minWidth)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(fillColor, in: .capsule)
    }

    private var textColor: Color {
        switch tone {
        case .waiting: theme.toneWaiting
        case .active: theme.toneGood
        case .muted: theme.inkQuiet
        }
    }

    private var fillColor: Color {
        let isDark = colorScheme == .dark
        return switch tone {
        case .waiting: theme.toneWaiting.opacity(isDark ? 0.24 : 0.16)
        case .active: theme.toneGood.opacity(isDark ? 0.22 : 0.15)
        case .muted: theme.groundFill
        }
    }
}

/// Subtle trailing disclosure chevron rendered inside stacked iOS inset cards so cards keep crisp edges without a
/// detached system accessory column.
struct FeedbackCardChevron: View {
    @Environment(\.chatTheme) private var theme

    var body: some View {
        Image(systemName: theme.symbols.drillIn)
            .font(theme.font(.caption2).weight(.semibold))
            .foregroundStyle(theme.inkQuiet.opacity(0.65))
            .accessibilityHidden(true)
    }
}
