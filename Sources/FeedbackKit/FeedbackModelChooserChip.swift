import AgentChatKit
import SwiftUI

/// Compact capsule chip placed above the FeedbackKit composer so senders can choose Auto or a specific builder model.
/// Matches FeedbackKit's inset card and filter-pill visual language across iOS, macOS, Light, Dark, and Dynamic Type.
struct FeedbackModelChooserChip: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let options: [FeedbackModelOption]
    let selection: FeedbackModelOption
    var isDisabled = false
    let onSelect: (FeedbackModelOption) -> Void

    private var displayedOptions: [FeedbackModelOption] {
        if options.contains(selection) {
            return options
        }
        return [selection] + options
    }

    var body: some View {
        Menu {
            Section("Builder Model") {
                ForEach(displayedOptions) { option in
                    Button {
                        onSelect(option)
                    } label: {
                        menuItemLabel(for: option)
                    }
                    .accessibilityIdentifier("feedback-model-option-\(option.id)")
                }
            }
        } label: {
            FeedbackModelChooserChipLabel(selection: selection)
        }
        #if os(macOS)
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
        #else
        .buttonStyle(.plain)
        #endif
        .disabled(isDisabled)
        .opacity(isDisabled ? 0.55 : 1)
        .accessibilityLabel("Builder model: \(selection.label)")
        .accessibilityValue(selection.label)
        .accessibilityHint("Choose which model handles this request")
        .accessibilityIdentifier("feedback-model-chooser")
    }

    @ViewBuilder
    private func menuItemLabel(for option: FeedbackModelOption) -> some View {
        let isSelected = option.id == selection.id
        if let detail = option.detail, !detail.isEmpty {
            VStack(alignment: .leading) {
                Label(option.label, systemImage: isSelected ? "checkmark" : (option.isAuto ? "sparkles" : "cpu"))
                Text(detail)
            }
        } else {
            Label(option.label, systemImage: isSelected ? "checkmark" : (option.isAuto ? "sparkles" : "cpu"))
        }
    }
}

/// Visual capsule pill for `FeedbackModelChooserChip`, matching FeedbackKit's inset card and filter-bar surfaces.
struct FeedbackModelChooserChipLabel: View {
    @Environment(\.chatTheme) private var theme
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let selection: FeedbackModelOption

    var body: some View {
        let isPinned = !selection.isAuto
        let isDark = colorScheme == .dark
        let contrastBoost: Double = contrast == .increased ? 0.20 : 0
        HStack(spacing: 5) {
            Image(systemName: isPinned ? "cpu" : "sparkles")
                .symbolRenderingMode(.hierarchical)
                .imageScale(.small)
                .foregroundStyle(isPinned ? Color.accentColor : theme.inkQuiet)
                .accessibilityHidden(true)
            Text(selection.shortLabel)
                .font(theme.font(.caption).weight(isPinned ? .semibold : .medium))
                .lineLimit(1)
            Image(systemName: "chevron.up.chevron.down")
                .font(theme.font(.caption2).weight(.semibold))
                .foregroundStyle(isPinned ? Color.accentColor.opacity(0.85) : theme.inkQuiet.opacity(0.75))
                .accessibilityHidden(true)
        }
        .foregroundStyle(isPinned ? Color.accentColor : theme.ink)
        .padding(.horizontal, 10)
        .padding(.vertical, verticalPadding)
        .frame(minHeight: minHeight)
        .background(
            isPinned
                ? Color.accentColor.opacity(min((isDark ? 0.22 : 0.14) + contrastBoost * 0.5, 0.36))
                : theme.groundCard,
            in: .capsule
        )
        .overlay {
            Capsule()
                .strokeBorder(
                    isPinned
                        ? Color.accentColor.opacity(min((isDark ? 0.62 : 0.48) + contrastBoost, 0.90))
                        : theme.line.opacity(min((isDark ? 0.36 : 0.24) + contrastBoost, 0.80)),
                    lineWidth: FeedbackCardMetrics.borderWidth
                )
        }
        .contentShape(.capsule)
        .fixedSize(horizontal: false, vertical: true)
    }

    private var verticalPadding: CGFloat {
        #if os(macOS)
        3
        #else
        5
        #endif
    }

    private var minHeight: CGFloat {
        #if os(macOS)
        24
        #else
        30
        #endif
    }
}

extension FeedbackChatView {
    @ViewBuilder var modelChooserRow: some View {
        if !model.isIssueMode, model.showsModelChooser, !model.modelOptions.isEmpty {
            HStack(spacing: ChatSpace.xs) {
                FeedbackModelChooserChip(
                    options: model.modelOptions,
                    selection: model.selectedModel(for: route),
                    isDisabled: holdsReply
                ) { picked in
                    withAnimation(ChatMotion.fold) {
                        model.selectModel(picked, for: route)
                    }
                }
                Spacer(minLength: 0)
            }
            .chatBarWidth()
        }
    }
}

extension FeedbackRequestsView {
    /// Configures the composer Model Chooser presets and default selection for this view.
    /// Pass an empty array to hide the Model Chooser chip.
    public func modelOptions(
        _ options: [FeedbackModelOption],
        defaultOption: FeedbackModelOption = .auto
    ) -> Self {
        var view = self
        view.configuredModelOptions = options
        view.configuredDefaultModelOption = defaultOption
        return view
    }
}
