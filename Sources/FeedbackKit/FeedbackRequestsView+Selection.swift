import AgentChatKit
import SwiftUI

extension FeedbackRequestsView {
    var selection: FeedbackRoute? { selectionState.selection }
    var currentResolvedThreadID: String? { selectionState.selection.flatMap(model.thread(for:)) }

    var layoutClass: FeedbackSelectionPolicy.LayoutClass {
        #if os(iOS)
        sizeClass == .regular ? .regular : .compact
        #else
        .regular
        #endif
    }

    var splitPresentation: FeedbackSelectionPolicy.SplitPresentation {
        #if os(iOS)
        FeedbackSplitMetrics.shouldDismissSidebarOnSelection(
            mode: splitOverlay.overlayMode,
            containerWidth: splitWidth
        ) ? .overlay : .beside
        #else
        .beside
        #endif
    }

    var splitColumnVisibility: Binding<NavigationSplitViewVisibility> {
        Binding(
            get: { selectionState.columnVisibility.splitVisibility },
            set: { next in
                let desired = FeedbackSelectionPolicy.ColumnVisibility(next)
                #if os(iOS)
                // Prevent UIKit from silently collapsing the sidebar to `.detailOnly` during initial mount or unfold
                // before it has been presented once; once visible, subsequent user toggles are always honored.
                if desired == .detailOnly, pendingInitialSidebarReveal, selectionState.columnVisibility == .all {
                    splitOverlay.showSidebarIfNeeded(desired: .all)
                    return
                }
                if desired == .all {
                    pendingInitialSidebarReveal = false
                }
                #endif
                applySelection(.userSetColumnVisibility(desired))
            }
        )
    }

    var splitSelection: Binding<FeedbackRoute?> {
        Binding(
            get: { selection },
            set: { next in
                guard let next else { return }
                applySelection(.userSelect(next), animation: ChatMotion.swap)
            }
        )
    }

    /// Enforces `FeedbackSelectionPolicy` as the single source of truth for selection, column visibility, compact
    /// stack navigation, persistence, and overlay sidebar choreography.
    func applySelection(
        _ action: FeedbackSelectionPolicy.Action,
        snapshot: FeedbackSelectionPolicy.ListSnapshot? = nil,
        animation: Animation? = nil
    ) {
        let targetLayout = resolvedLayoutClass(for: action)
        let previousState = selectionState
        let context = FeedbackSelectionPolicy.Context(
            sizeClass: targetLayout,
            presentation: splitPresentation,
            savedID: model.savedSelectedChatID,
            list: snapshot ?? model.selectionListSnapshot,
            pinnedOpenChatID: openRequest?.chat,
            resolvedCurrentThreadID: previousState.selection.flatMap(model.thread(for:))
        )
        let output = FeedbackSelectionPolicy.reduce(state: previousState, context: context, action: action)
        if let persistID = output.persistChatID {
            model.persistSelectedChatID(persistID)
        }
        applySelectionOutput(output, previousState: previousState, action: action, targetLayout: targetLayout, animation: animation)
    }

    private func resolvedLayoutClass(for action: FeedbackSelectionPolicy.Action) -> FeedbackSelectionPolicy.LayoutClass {
        if case let .sizeClassChanged(_, target) = action {
            return target
        }
        return layoutClass
    }

    private func applySelectionOutput(
        _ output: FeedbackSelectionPolicy.Output,
        previousState: FeedbackSelectionPolicy.State,
        action: FeedbackSelectionPolicy.Action,
        targetLayout: FeedbackSelectionPolicy.LayoutClass,
        animation: Animation?
    ) {
        let targetRoute = output.state.selection
        let isExplicitComposeOrSelect = isComposeOrSelect(action)
        let shouldFocusNew = targetRoute.map { model.thread(for: $0) == nil } ?? false

        #if os(iOS)
        if targetLayout == .regular, output.shouldDismissOverlay, let route = targetRoute {
            dismissOverlayAndFocus(
                output: output,
                previousState: previousState,
                route: route,
                shouldFocusNew: shouldFocusNew,
                isExplicitComposeOrSelect: isExplicitComposeOrSelect,
                animation: animation
            )
            return
        }
        #endif

        let reusingSameRoute = previousState.selection == targetRoute
        let cancelsPendingFocus = !reusingSameRoute
            || output.state.columnVisibility == .all
            || targetLayout == .compact
        if cancelsPendingFocus {
            pendingFocusToken = nil
            deferNewComposerFocus = false
        }
        commitState(output.state, animation: animation)
        syncCompactPath(targetLayout: targetLayout, route: targetRoute)

        #if os(iOS)
        if targetLayout == .regular, output.shouldEnsureSidebarVisible {
            revealSidebarIfNeeded()
        }
        #endif

        if isExplicitComposeOrSelect, shouldFocusNew, reusingSameRoute {
            composerFocusTrigger += 1
        }
    }

    private func isComposeOrSelect(_ action: FeedbackSelectionPolicy.Action) -> Bool {
        switch action {
        case .userCompose, .userSelect: true
        default: false
        }
    }

    private func syncCompactPath(targetLayout: FeedbackSelectionPolicy.LayoutClass, route: FeedbackRoute?) {
        // With a host's place, the host's stack shows the conversation.
        guard targetLayout == .compact, hostPlace == nil else { return }
        if let route {
            if path.last != route {
                path = [route]
            }
        } else if !path.isEmpty {
            path = []
        }
    }

    private func commitState(_ next: FeedbackSelectionPolicy.State, animation: Animation?) {
        guard selectionState != next else { return }
        if let animation {
            withAnimation(animation) {
                selectionState = next
            }
        } else {
            selectionState = next
        }
    }

    #if os(iOS)
    private func dismissOverlayAndFocus(
        output: FeedbackSelectionPolicy.Output,
        previousState: FeedbackSelectionPolicy.State,
        route: FeedbackRoute,
        shouldFocusNew: Bool,
        isExplicitComposeOrSelect: Bool,
        animation: Animation?
    ) {
        pendingInitialSidebarReveal = false
        if previousState.selection == route, !splitOverlay.isOverlayVisible, previousState.columnVisibility == .detailOnly {
            selectionState = output.state
            if shouldFocusNew, isExplicitComposeOrSelect {
                composerFocusTrigger += 1
            }
            return
        }
        let focusToken = UUID()
        pendingFocusToken = focusToken
        deferNewComposerFocus = shouldFocusNew
        commitState(output.state, animation: animation)
        splitOverlay.dismissOverlayIfNeeded {
            guard pendingFocusToken == focusToken else { return }
            deferNewComposerFocus = false
            if shouldFocusNew, selectionState.selection == route, !splitOverlay.isOverlayVisible {
                composerFocusTrigger += 1
            }
        }
    }

    func revealSidebarIfNeeded() {
        splitOverlay.showSidebarIfNeeded(desired: .all)
        guard splitOverlay.splitViewController == nil || splitOverlay.isSidebarCollapsed else {
            pendingInitialSidebarReveal = false
            return
        }
        pendingInitialSidebarReveal = true
        Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(350))
            pendingInitialSidebarReveal = false
        }
    }

    func ensureSidebarVisibleOnInitialAttach() {
        guard pendingInitialSidebarReveal, selectionState.columnVisibility == .all else { return }
        revealSidebarIfNeeded()
    }
    #endif
}

/// Standard split-view sidebar width bounds for the Feedback conversation list beside a chat detail pane.
enum FeedbackSplitMetrics {
    struct SidebarWidth: Equatable, Sendable {
        let min: CGFloat
        let ideal: CGFloat
        let max: CGFloat
    }

    enum SplitOverlayMode: Equatable, Sendable {
        case overlay
        case beside
        case unknown
    }

    /// Minimum comfortable detail column width beside the ideal iPad sidebar before `.balanced` falls back to overlay.
    static let minimumBesideDetailWidth: CGFloat = 440

    /// Standard iPad conversation-list sidebar proportions (matching iPadOS Messages at 375 pt ideal, 320 pt min) so
    /// titles, status metadata, and previews breathe without starving the detail chat column in portrait or landscape.
    static let iPadSidebar = SidebarWidth(min: 320, ideal: 375, max: 440)

    /// Standard macOS conversation-list sidebar proportions: wide enough that rows and the New feedback toolbar item
    /// never clip or overflow while remaining resizable in standalone or host windows.
    static let macSidebar = SidebarWidth(min: 280, ideal: 340, max: 440)

    static var currentPlatformSidebar: SidebarWidth {
        #if os(macOS)
        macSidebar
        #else
        iPadSidebar
        #endif
    }

    /// Whether selecting a conversation or tapping New should dismiss the sidebar so the detail pane is unobstructed.
    /// Trusts UIKit's live `UISplitViewController` mode when known and falls back to container width otherwise.
    static func shouldDismissSidebarOnSelection(
        mode: SplitOverlayMode,
        containerWidth: CGFloat?
    ) -> Bool {
        switch mode {
        case .overlay:
            return true
        case .beside:
            return false
        case .unknown:
            guard let containerWidth, containerWidth > 0 else { return false }
            return containerWidth - iPadSidebar.ideal < minimumBesideDetailWidth
        }
    }
}

extension View {
    /// A Feedback screen's title, on the phone in the bar's principal place in the app's own type.
    @ViewBuilder func featureTitle(_ title: String) -> some View {
        #if os(iOS)
        navigationTitle(title)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    FeedbackTitle(title: title)
                }
            }
        #else
        navigationTitle(title)
        #endif
    }
}

/// A Feedback screen's title in the bar, in the chat's type.
private struct FeedbackTitle: View {
    let title: String
    @Environment(\.chatTheme) private var theme

    var body: some View {
        Text(title)
            .font(theme.font(.subheadline).weight(.semibold))
            .lineLimit(1)
    }
}
