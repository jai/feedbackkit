import AgentChatKit
import SwiftUI

/// Standardizes a `List` row into an inset continuous-corner rounded card on iOS/iPadOS while preserving macOS's native
/// sidebar list chrome.
private struct FeedbackListCardModifier: ViewModifier {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.feedbackCardHorizontalInset) private var horizontalInset
    let tone: FeedbackCardTone
    let insets: EdgeInsets
    let isSelected: Bool
    let topSpacing: CGFloat
    let bottomSpacing: CGFloat

    func body(content: Content) -> some View {
        #if os(iOS)
        let radius = FeedbackCardPalette.cornerRadius(for: tone)
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        content
            .padding(insets)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background {
                FeedbackCardBackdrop(tone: tone, position: .only, isSelected: isSelected)
            }
            .overlay {
                shape.strokeBorder(
                    FeedbackCardPalette.borderColor(
                        for: tone, theme: theme, colorScheme: colorScheme, contrast: contrast, isSelected: isSelected
                    ),
                    lineWidth: isSelected ? 1.5 : FeedbackCardMetrics.borderWidth
                )
            }
            .clipShape(shape)
            .padding(.horizontal, horizontalInset)
            .padding(.top, topSpacing)
            .padding(.bottom, bottomSpacing)
            .listRowInsets(EdgeInsets())
            .listRowBackground(Color.clear)
            .listRowSeparator(.hidden)
            .feedbackCardOwnsFocusLook()
        #else
        content
            .listRowInsets(FeedbackCardMetrics.macRowInsets)
            .listRowBackground(macBackground)
        #endif
    }

    #if os(macOS)
    @ViewBuilder private var macBackground: some View {
        if isSelected {
            FeedbackCardPalette.selectionFill(for: tone, theme: theme, colorScheme: colorScheme, contrast: contrast)
        } else if tone == .coordinator {
            Color.accentColor.opacity(colorScheme == .dark ? 0.08 : 0.04)
        } else {
            Color.clear
        }
    }
    #endif
}

/// Standardizes a `List` row into one segment of a unified multi-row container (such as the highlighted "Needs you"
/// section) on iOS/iPadOS, and applies a tasteful warm-amber attention tint on macOS while keeping native selection.
private struct FeedbackListCardSegmentModifier: ViewModifier {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.feedbackCardHorizontalInset) private var horizontalInset
    let position: FeedbackCardPosition
    let tone: FeedbackCardTone
    let insets: EdgeInsets
    let isSelected: Bool
    let topSpacing: CGFloat
    let bottomSpacing: CGFloat

    func body(content: Content) -> some View {
        #if os(iOS)
        iosSegment(content)
        #else
        macSegment(content)
        #endif
    }

    #if os(iOS)
    private func iosSegment(_ content: Content) -> some View {
        let radius = FeedbackCardPalette.cornerRadius(for: tone)
        let shape = UnevenRoundedRectangle(
            topLeadingRadius: position.roundsTop ? radius : 0,
            bottomLeadingRadius: position.roundsBottom ? radius : 0,
            bottomTrailingRadius: position.roundsBottom ? radius : 0,
            topTrailingRadius: position.roundsTop ? radius : 0,
            style: .continuous
        )
        return content
            .padding(insets)
            .frame(maxWidth: .infinity, alignment: .leading)
            .overlay(alignment: .bottom) {
                if position.showsBottomDivider {
                    FeedbackCardPalette.dividerColor(for: tone, theme: theme, colorScheme: colorScheme)
                        .frame(height: FeedbackCardMetrics.hairline)
                        .padding(.horizontal, insets.leading)
                }
            }
            .background { FeedbackCardBackdrop(tone: tone, position: position, isSelected: isSelected) }
            .overlay(alignment: .leading) {
                if isSelected {
                    Capsule()
                        .fill(tone == .waiting ? theme.toneWaiting : Color.accentColor)
                        .frame(width: FeedbackCardMetrics.accentBarWidth)
                        .padding(.leading, 4)
                        .padding(.vertical, 8)
                        .accessibilityHidden(true)
                }
            }
            .overlay {
                FeedbackOpenCardBorderShape(radius: radius, roundsTop: position.roundsTop, roundsBottom: position.roundsBottom)
                    .stroke(
                        FeedbackCardPalette.borderColor(for: tone, theme: theme, colorScheme: colorScheme, contrast: contrast),
                        lineWidth: FeedbackCardMetrics.borderWidth
                    )
            }
            .clipShape(shape)
            .padding(.horizontal, horizontalInset)
            .padding(.top, position.roundsTop ? topSpacing : 0)
            .padding(.bottom, position.roundsBottom ? bottomSpacing : 0)
            .listRowInsets(EdgeInsets())
            .listRowBackground(Color.clear)
            .listRowSeparator(.hidden)
            .feedbackCardOwnsFocusLook()
    }
    #endif

    #if os(macOS)
    private func macSegment(_ content: Content) -> some View {
        let drawsBar = FeedbackCardMetrics.macSegmentDrawsAccentBar(tone: tone, position: position)
        return content
            .padding(.leading, FeedbackCardMetrics.macSegmentLeadingPadding(tone: tone, position: position))
            .overlay(alignment: .leading) {
                if drawsBar {
                    Capsule()
                        .fill(theme.toneWaiting.opacity(colorScheme == .dark ? 0.78 : 0.68))
                        .frame(width: FeedbackCardMetrics.accentBarWidth)
                        .padding(.vertical, 4)
                        .accessibilityHidden(true)
                }
            }
            .listRowInsets(FeedbackCardMetrics.macRowInsets)
            .listRowBackground(macSegmentBackground)
            .listRowSeparator(.hidden)
    }

    @ViewBuilder private var macSegmentBackground: some View {
        if isSelected {
            FeedbackCardPalette.selectionFill(for: tone, theme: theme, colorScheme: colorScheme, contrast: contrast)
        } else if tone == .waiting {
            theme.toneWaiting.opacity(colorScheme == .dark ? 0.14 : 0.08)
        } else {
            Color.clear
        }
    }
    #endif
}

/// Strokes and fills an inline detail card (inside conversations or notices) on both iOS and macOS.
private struct FeedbackInlineCardModifier: ViewModifier {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let tone: FeedbackCardTone

    func body(content: Content) -> some View {
        let radius = FeedbackCardPalette.cornerRadius(for: tone)
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        content
            .background {
                FeedbackCardBackdrop(tone: tone, position: .only)
            }
            .overlay {
                shape.strokeBorder(
                    FeedbackCardPalette.borderColor(
                        for: tone, theme: theme, colorScheme: colorScheme, contrast: contrast
                    ),
                    lineWidth: FeedbackCardMetrics.borderWidth
                )
            }
            .clipShape(shape)
    }
}

#if os(iOS)
private extension View {
    /// The card shows its own selection (fill and leading bar), and keyboard focus follows selection in the list. With
    /// a hardware keyboard, iPadOS also drew its square tint-coloured focus ring round the whole full-width cell, over
    /// the inset rounded card; the card's look is the one the row keeps.
    func feedbackCardOwnsFocusLook() -> some View {
        focusEffectDisabled()
    }
}
#endif

extension View {
    /// Styles a `List` row as an inset continuous-corner card on iOS/iPadOS while preserving native macOS list chrome.
    func feedbackListCard(
        _ tone: FeedbackCardTone = .item,
        insets: EdgeInsets = FeedbackCardMetrics.rowInsets,
        isSelected: Bool = false,
        topSpacing: CGFloat = 0,
        bottomSpacing: CGFloat = FeedbackCardMetrics.cardSpacing
    ) -> some View {
        modifier(FeedbackListCardModifier(
            tone: tone,
            insets: insets,
            isSelected: isSelected,
            topSpacing: topSpacing,
            bottomSpacing: bottomSpacing
        ))
    }

    /// Styles a `List` row as one segment of a unified multi-row container (such as the warm "Needs you" card) on
    /// iOS/iPadOS and a warm attention accent row on macOS.
    func feedbackListCardSegment(
        _ position: FeedbackCardPosition,
        tone: FeedbackCardTone = .waiting,
        insets: EdgeInsets = FeedbackCardMetrics.rowInsets,
        isSelected: Bool = false,
        topSpacing: CGFloat = 0,
        bottomSpacing: CGFloat = FeedbackCardMetrics.sectionGap
    ) -> some View {
        modifier(FeedbackListCardSegmentModifier(
            position: position,
            tone: tone,
            insets: insets,
            isSelected: isSelected,
            topSpacing: topSpacing,
            bottomSpacing: bottomSpacing
        ))
    }

    /// Styles an inline conversation card (`FeedbackShippedSection`, `FeedbackReleaseNote`, `BuilderNote`) on both iOS
    /// and macOS with continuous rounded corners and an adaptive hairline border.
    func feedbackInlineCard(_ tone: FeedbackCardTone = .inline) -> some View {
        modifier(FeedbackInlineCardModifier(tone: tone))
    }
}
