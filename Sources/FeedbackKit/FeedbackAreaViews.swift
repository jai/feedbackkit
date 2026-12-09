import AgentChatKit
import SwiftUI

/// Compact native capsule showing a thread's Feature Area icon and label in its deterministic accent tone
/// (`axiom: design/sf-symbols`).
struct FeedbackAreaChip: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let area: FeedbackArea
    var isMuted = false

    var body: some View {
        let tone = area.tone
        HStack(spacing: 4) {
            Image(systemName: area.symbolName)
                .symbolRenderingMode(.hierarchical)
                .imageScale(.small)
                .accessibilityHidden(true)
            Text(area.name)
                .lineLimit(1)
        }
        .font(theme.font(.caption2).weight(.semibold))
        .foregroundStyle(isMuted ? theme.inkQuiet : tone.foreground(for: colorScheme, contrast: contrast))
        .padding(.horizontal, 7)
        .padding(.vertical, 2.5)
        .background(isMuted ? theme.groundFill : tone.pillBackground(for: colorScheme), in: .capsule)
        .overlay {
            Capsule()
                .strokeBorder(
                    isMuted ? theme.line.opacity(0.6) : tone.pillBorder(for: colorScheme, contrast: contrast),
                    lineWidth: 1
                )
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("Area: \(area.name)")
        .accessibilityIdentifier("feedback-area-chip")
    }
}

/// Compact horizontal Feature Area filter strip and group-by-area toggle shown below the status filter bar whenever
/// threads carry Feature Area tags. Shows `All` first followed by coarse buckets alphabetically with `Other` last.
struct FeedbackAreaFilterBar: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.feedbackCardHorizontalInset) private var horizontalInset
    let areas: [FeedbackAreaSummary]
    @Binding var selectedArea: String?
    @Binding var groupByArea: Bool

    private var normalizedSelectedAreaID: String? {
        FeedbackArea.normalized(selectedArea)?.lowercased()
    }

    var body: some View {
        ScrollView(.horizontal) {
            HStack(spacing: 6) {
                groupToggle
                allAreaPill
                ForEach(areas) { summary in
                    areaPill(for: summary)
                }
            }
            .animation(reduceMotion ? nil : ChatMotion.swap, value: normalizedSelectedAreaID)
            .padding(.horizontal, barHorizontalPadding)
            #if os(iOS)
            .feedbackHorizontalScrollSafeAreaGuard()
            #endif
        }
        .scrollIndicators(.hidden)
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .fixedSize(horizontal: false, vertical: true)
        .padding(.top, 2)
        .padding(.bottom, verticalPadding)
        .background(theme.groundPage, ignoresSafeAreaEdges: [])
        .overlay(alignment: .bottom) {
            theme.line
                .opacity(colorScheme == .dark ? 0.30 : 0.22)
                .frame(height: FeedbackCardMetrics.hairline)
        }
        .feedbackKeyboardDismissExcluded()
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("feedback-area-filter-bar")
    }

    private var barHorizontalPadding: CGFloat {
        #if os(macOS)
        ChatSpace.md
        #else
        horizontalInset
        #endif
    }

    private var groupToggle: some View {
        let isDark = colorScheme == .dark
        return Button {
            withAnimation(ChatMotion.fold) {
                groupByArea.toggle()
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: groupByArea ? "rectangle.3.group.fill" : "rectangle.3.group")
                    .symbolRenderingMode(.hierarchical)
                    .imageScale(.small)
                Text("By area")
                    .font(theme.font(.caption).weight(groupByArea ? .semibold : .medium))
            }
            .foregroundStyle(groupByArea ? Color.accentColor : theme.ink)
            .padding(.horizontal, 10)
            .padding(.vertical, pillVerticalPadding)
            .frame(minHeight: pillMinHeight)
            .background(groupByArea ? Color.accentColor.opacity(isDark ? 0.22 : 0.14) : theme.groundCard, in: .capsule)
            .overlay {
                Capsule()
                    .strokeBorder(
                        groupByArea
                            ? Color.accentColor.opacity(isDark ? 0.62 : 0.48)
                            : theme.line.opacity(isDark ? 0.34 : 0.22),
                        lineWidth: 1
                    )
            }
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("Group by area")
        .accessibilityAddTraits(groupByArea ? .isSelected : [])
        .accessibilityIdentifier("feedback-group-by-area")
    }

    private var allAreaPill: some View {
        let isSelected = normalizedSelectedAreaID == nil
        let isDark = colorScheme == .dark
        return Button {
            selectedArea = nil
        } label: {
            Text("All")
                .font(theme.font(.caption).weight(isSelected ? .semibold : .medium))
                .lineLimit(1)
                .foregroundStyle(isSelected ? Color.accentColor : theme.ink)
                .padding(.horizontal, 10)
                .padding(.vertical, pillVerticalPadding)
                .frame(minHeight: pillMinHeight)
                .background(isSelected ? Color.accentColor.opacity(isDark ? 0.22 : 0.14) : theme.groundCard, in: .capsule)
                .overlay {
                    Capsule()
                        .strokeBorder(
                            isSelected
                                ? Color.accentColor.opacity(isDark ? 0.62 : 0.48)
                                : theme.line.opacity(isDark ? 0.34 : 0.22),
                            lineWidth: 1
                        )
                }
                .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("All areas")
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .accessibilityIdentifier("feedback-area-filter-all")
    }

    private func areaPill(for summary: FeedbackAreaSummary) -> some View {
        let isSelected = normalizedSelectedAreaID == summary.area.id
        let tone = summary.area.tone
        let accent = tone.foreground(for: colorScheme, contrast: contrast)
        return Button {
            selectedArea = isSelected ? nil : summary.area.name
        } label: {
            HStack(spacing: 4) {
                Image(systemName: summary.area.symbolName)
                    .symbolRenderingMode(.hierarchical)
                    .imageScale(.small)
                    .foregroundStyle(accent)
                Text(summary.area.name)
                    .font(theme.font(.caption).weight(isSelected ? .semibold : .medium))
                    .lineLimit(1)
                areaPillCount(for: summary, isSelected: isSelected, accent: accent)
            }
            .foregroundStyle(isSelected ? accent : theme.ink)
            .padding(.horizontal, ChatSpace.sm)
            .padding(.vertical, pillVerticalPadding)
            .frame(minHeight: pillMinHeight)
            .background(
                isSelected ? tone.selectedPillBackground(for: colorScheme) : theme.groundCard,
                in: .capsule
            )
            .overlay {
                Capsule()
                    .strokeBorder(
                        isSelected
                            ? tone.selectedPillBorder(for: colorScheme, contrast: contrast)
                            : tone.filterBorder(for: colorScheme, contrast: contrast),
                        lineWidth: 1
                    )
            }
            .contentShape(.capsule)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(accessibilityLabel(for: summary))
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .accessibilityIdentifier("feedback-area-filter-\(summary.area.accessibilityKey)")
    }

    @ViewBuilder
    private func areaPillCount(for summary: FeedbackAreaSummary, isSelected: Bool, accent: Color) -> some View {
        if summary.activeCount > 0 {
            Circle()
                .fill(theme.toneGood)
                .frame(width: 6, height: 6)
                .accessibilityHidden(true)
            Text("\(summary.activeCount)")
                .font(theme.font(.caption2).weight(.semibold))
                .monospacedDigit()
                .foregroundStyle(isSelected ? accent : theme.toneGood)
        } else {
            Text("\(summary.totalCount)")
                .font(theme.font(.caption2).weight(.semibold))
                .monospacedDigit()
                .foregroundStyle(isSelected ? accent : theme.inkQuiet)
        }
    }

    private func accessibilityLabel(for summary: FeedbackAreaSummary) -> String {
        if summary.activeCount > 0 {
            return "\(summary.area.name), \(summary.activeCount) active, \(summary.totalCount) total"
        }
        return "\(summary.area.name), \(summary.totalCount)"
    }

    private var verticalPadding: CGFloat {
        #if os(macOS)
        4
        #else
        6
        #endif
    }

    private var pillVerticalPadding: CGFloat {
        #if os(macOS)
        3
        #else
        5
        #endif
    }

    private var pillMinHeight: CGFloat {
        #if os(macOS)
        24
        #else
        28
        #endif
    }
}

/// Collapsible section header shown for each Feature Area group when group-by-area is enabled.
struct FeedbackAreaSectionHeader: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let group: FeedbackAreaGroup
    var isCollapsed = false
    var toggle: (() -> Void)? = nil

    var body: some View {
        if let toggle {
            Button(action: toggle) {
                headerContent
            }
            .buttonStyle(.plain)
            .feedbackKeyboardDismissExcluded()
            .accessibilityElement(children: .combine)
            .accessibilityLabel(accessibilityLabel)
            .accessibilityValue(isCollapsed ? "Collapsed" : "Expanded")
            .accessibilityHint(isCollapsed ? "Expands section" : "Collapses section")
            .accessibilityIdentifier("feedback-area-section-\(group.accessibilityKey)")
        } else {
            headerContent
                .accessibilityElement(children: .combine)
                .accessibilityLabel(accessibilityLabel)
                .accessibilityAddTraits(.isHeader)
                .accessibilityIdentifier("feedback-area-section-\(group.accessibilityKey)")
        }
    }

    private var headerContent: some View {
        HStack(spacing: ChatSpace.sm) {
            if toggle != nil {
                Image(systemName: "chevron.right")
                    .font(theme.font(.caption2).weight(.semibold))
                    .foregroundStyle(theme.inkQuiet)
                    .rotationEffect(.degrees(isCollapsed ? 0 : 90))
                    .frame(width: 12, height: 12)
                    .accessibilityHidden(true)
            }
            Image(systemName: group.symbolName)
                .symbolRenderingMode(.hierarchical)
                .font(theme.font(.caption2).weight(.semibold))
                .foregroundStyle(iconColor)
                .frame(width: 22, height: 22)
                .background(badgeBackground, in: .circle)
                .accessibilityHidden(true)
            Text(group.title)
                .font(theme.font(.subheadline).weight(.semibold))
                .foregroundStyle(theme.ink)
            if group.activeCount > 0 {
                Text("\(group.activeCount) active")
                    .font(theme.font(.caption2).weight(.semibold))
                    .foregroundStyle(theme.toneGood)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(theme.toneGood.opacity(colorScheme == .dark ? 0.22 : 0.14), in: .capsule)
            }
            Spacer(minLength: ChatSpace.xs)
            FeedbackCountBadge(count: group.threads.count, tone: .muted)
        }
        .textCase(nil)
        .padding(.vertical, verticalPadding)
        .frame(maxWidth: .infinity, minHeight: minHeight, alignment: .leading)
        .contentShape(Rectangle())
    }

    private var iconColor: Color {
        guard let area = group.area, !area.isOther else {
            return theme.inkQuiet
        }
        return area.tone.foreground(for: colorScheme, contrast: contrast)
    }

    private var badgeBackground: Color {
        guard let area = group.area, !area.isOther else {
            return theme.groundFill
        }
        return area.tone.pillBackground(for: colorScheme)
    }

    private var accessibilityLabel: String {
        let countLabel = group.threads.count == 1 ? "1 item" : "\(group.threads.count) items"
        if group.activeCount > 0 {
            return "\(group.title), \(group.activeCount) active, \(countLabel)"
        }
        return "\(group.title), \(countLabel)"
    }

    private var verticalPadding: CGFloat {
        #if os(macOS)
        2
        #else
        4
        #endif
    }

    private var minHeight: CGFloat {
        #if os(macOS)
        24
        #else
        34
        #endif
    }
}
