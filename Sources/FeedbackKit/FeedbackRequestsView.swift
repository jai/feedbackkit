import AgentChatKit
import SwiftUI
#if os(iOS)
import UIKit
#endif

/// Feature requests ("Feedback"), to an agent that makes the change, tests it and ships a build. Conversation first, as
/// Messages is: the screen lists the conversations, New starts one, and the first message makes it a thread that goes
/// on in place. Where the screen is narrow (a phone, Slide Over) a stack: the list, a conversation pushed over it. Where
/// it is wide (an iPad, the Mac) the list beside the conversation picked. A tab of its own: it brings its navigation.
public struct FeedbackRequestsView: View {
    @Environment(\.chatTheme) private var theme
    private let externalModel: FeedbackRequestsModel?
    @State private var ownedModel: FeedbackRequestsModel?
    private let conversation: ((FeedbackConversation) -> AnyView?)?
    private var liveIdentifiers = FeedbackLiveIdentifiers()
    private var rowLabel: ((FeedbackThread) -> AnyView?)?
    private var rowActions: (FeedbackThread) -> ChatThreadActions = { _ in ChatThreadActions() }
    var configuredModelOptions: [FeedbackModelOption]?
    var configuredDefaultModelOption: FeedbackModelOption?
    /// Controls built-in vs disabled vs host-driven list search (`search(_:)`).
    var searchMode: FeedbackSearchMode = .automatic
    /// The chat the host asked for (`opening`, FeedbackPush.swift).
    var openRequest: FeedbackOpenRequest?
    /// Built-in search text scoped strictly to this Feedback screen (cleared on disappear).
    @State var localSearchQuery = ""
    #if os(iOS)
    @State var isSearchPresented = false
    #endif
    /// The wide layout's open conversation.
    @State private var selection: FeedbackRoute?
    /// Keeps the sidebar visible on initial entry when nothing is open (including overlay split mode on iPad portrait),
    /// then collapses to `.detailOnly` when selecting or composing in overlay mode.
    @State private var columnVisibility: NavigationSplitViewVisibility = .all
    /// Defers new-composer keyboard focus while an overlay sidebar is dismissing.
    @State private var deferNewComposerFocus = false
    /// Monotonic trigger passed to `FeedbackChatView` to focus an unsent composer once the overlay sidebar clears.
    @State private var composerFocusTrigger = 0
    /// Token identifying the latest deferred focus request so rapid taps cancel stale completions.
    @State private var pendingFocusToken: UUID?
    /// The narrow layout's conversations, pushed by value onto a stack of its own, so they stay open whatever is
    /// presented over them: More's controller dropped its pushes when a full-screen Files or Photos picker closed
    /// (iOS 27.2).
    @State private var path: [FeedbackRoute] = []
    /// The narrow layout's next new conversation: one route until its first message makes it a thread.
    @State private var newRoute = FeedbackRoute.new(UUID())
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var sizeClass
    /// More's way back to its list, while the tab is under More (the phone, with more tabs than the bar holds). More's
    /// own bar is hidden then, so the stack's is the only one.
    @State private var more: MoreNavigation?
    @State private var splitOverlay = SplitViewOverlayController()
    @State private var splitWidth: CGFloat?
    /// True when the sidebar was auto-collapsed for an overlay selection, so widening to side-by-side restores it.
    @State private var autoCollapsedOverlay = false
    #endif

    var model: FeedbackRequestsModel { externalModel ?? ownedModel! }

    /// A model the host keeps, so drafts and open chats outlive the screen.
    public init(model: FeedbackRequestsModel) {
        externalModel = model
        _ownedModel = State(initialValue: nil)
        conversation = nil
    }

    /// Keeps Feedback's list and first-message flow, then shows the host's coding-thread conversation once the
    /// runner names it and the host returns its view. The host moves the draft and attachments into that view's
    /// composer, and owns its delivery statuses, reply queue and Send now controls. Returning nil keeps Feedback.
    public init(
        model: FeedbackRequestsModel, conversation: @escaping (FeedbackConversation) -> AnyView?
    ) {
        externalModel = model
        _ownedModel = State(initialValue: nil)
        self.conversation = conversation
    }

    public init(client: FeedbackClient) {
        externalModel = nil
        _ownedModel = State(initialValue: FeedbackRequestsModel(client: client))
        conversation = nil
    }

    /// The same shared row as the host's other agent chats. Return nil while the host has no richer row data.
    /// Hooks define Archive/Delete for this host; FeedbackKit never deletes a coding session on its own.
    public func threadRows(
        label: @escaping (FeedbackThread) -> AnyView? = { _ in nil },
        actions: @escaping (FeedbackThread) -> ChatThreadActions = { _ in ChatThreadActions() }
    ) -> Self {
        var view = self
        view.rowLabel = label
        view.rowActions = actions
        return view
    }

    public func liveControls(identifiers: FeedbackLiveIdentifiers) -> Self {
        var view = self
        view.liveIdentifiers = identifiers
        return view
    }

    public var body: some View {
        layout
            .onChange(of: configuredModelOptions, initial: true) { _, options in
                if let options { model.modelOptions = options }
            }
            .onChange(of: configuredDefaultModelOption, initial: true) { _, option in
                if let option { model.defaultModelOption = option }
            }
            .onChange(of: activeDrivenSearchQuery, initial: true) { _, next in
                if let next { model.searchQuery = next }
            }
            .task(id: ObjectIdentifier(model)) {
                if let options = configuredModelOptions { model.modelOptions = options }
                if let option = configuredDefaultModelOption { model.defaultModelOption = option }
                if let next = activeDrivenSearchQuery { model.searchQuery = next }
                await model.refresh()
            }
            .onDisappear { clearScopedSearch() }
            .onChange(of: openRequest, initial: true) { _, request in
                guard let request else { return }
                let opened = model.open(request, stacked: path, selected: selection)
                path = opened.path
                if let target = opened.selection {
                    openInSplit(target, animation: ChatMotion.swap)
                } else {
                    selection = nil
                }
                // The chat may be newer than the list read last: its row gives the title.
                Task { await model.refresh() }
            }
    }

    @ViewBuilder private var layout: some View {
        #if os(iOS)
        if sizeClass == .regular {
            split
        } else {
            stack
                .background(MoreNavigationProbe { more = $0 })
        }
        #else
        split
        #endif
    }

    /// The list, a conversation pushed over it by its row, and New pushing an empty one: the one started and still
    /// empty, else a fresh one.
    private var stack: some View {
        NavigationStack(path: $path) {
            FeedbackListView(
                model: model, selected: nil, isStacked: true, isConversationPushed: !path.isEmpty,
                searchText: builtInSearchBinding, searchPresented: builtInSearchPresented,
                clearSearch: clearSearchFromUserAction, onLeaveScreen: clearScopedSearch, customLabel: rowLabel, actions: rowActions
            ) { path.append($0) }
                .inlineNavigationTitle()
                .featureTitle("Feedback")
                .toolbar {
                    #if os(iOS)
                    if let more {
                        ToolbarItem(placement: .topBarLeading) {
                            Button(action: more.back) {
                                Image(systemName: theme.symbols.back)
                            }
                            .accessibilityLabel("More")
                            .accessibilityIdentifier("feedback-back-to-more")
                        }
                    }
                    #endif
                    ToolbarItem(placement: .primaryAction) {
                        Button("New feedback", systemImage: theme.symbols.compose) {
                            newRoute = model.compose(reusing: newRoute)
                            path = [newRoute]
                        }
                        .accessibilityIdentifier("feedback-new")
                    }
                }
                .navigationDestination(for: FeedbackRoute.self) { route in
                    FeedbackChatView(model: model, route: route, conversation: conversation, identifiers: liveIdentifiers)
                }
        }
    }

    private var split: some View {
        NavigationSplitView(columnVisibility: $columnVisibility) {
            FeedbackListView(
                model: model, selected: selection, routeSelection: splitSelection, isStacked: false,
                searchText: builtInSearchBinding, searchPresented: builtInSearchPresented,
                clearSearch: clearSearchFromUserAction, onLeaveScreen: clearScopedSearch, customLabel: rowLabel, actions: rowActions
            ) { openInSplit($0, animation: ChatMotion.swap) }
                .environment(\.feedbackCardHorizontalInset, ChatSpace.md)
                // The app's readable width is the window's; this column is narrower than it.
                .contentMargins(.horizontal, 0, for: .scrollContent)
                // Match standard iPadOS/macOS conversation-list split proportions so titles and previews breathe on iPad
                // portrait/landscape and the Mac never collapses the list or overflows its toolbar item.
                .navigationSplitViewColumnWidth(
                    min: FeedbackSplitMetrics.currentPlatformSidebar.min,
                    ideal: FeedbackSplitMetrics.currentPlatformSidebar.ideal,
                    max: FeedbackSplitMetrics.currentPlatformSidebar.max
                )
                .navigationTitle("Feedback")
                .sidebarSurface()
                .toolbar {
                    ToolbarItem(placement: .primaryAction) {
                        Button("New feedback", systemImage: theme.symbols.compose) {
                            openInSplit(model.compose(reusing: selection), animation: ChatMotion.fold)
                        }
                        .accessibilityIdentifier("feedback-new")
                    }
                }
        } detail: {
            NavigationStack {
                ZStack {
                    if let selection {
                        FeedbackChatView(
                            model: model, route: selection, conversation: conversation, identifiers: liveIdentifiers,
                            defersInitialFocus: deferNewComposerFocus, focusTrigger: composerFocusTrigger
                        )
                        .id(selection)
                        .transition(.opacity)
                    } else {
                        ContentUnavailableView(
                            "No feedback open", systemImage: theme.symbols.conversation,
                            description: Text("Pick a conversation, or start new feedback.")
                        )
                        .transition(.opacity)
                    }
                }
                .animation(ChatMotion.swap, value: selection)
            }
            // Measured again in this column, so the conversation centres in what the column has.
            .readableContentWidth()
            #if os(iOS)
            .background(SplitViewOverlayProbe(controller: splitOverlay))
            #endif
        }
        .navigationSplitViewStyle(.balanced)
        #if os(iOS)
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width in
            guard width > 0 else { return }
            splitWidth = width
            let isOverlay = FeedbackSplitMetrics.shouldDismissSidebarOnSelection(
                mode: splitOverlay.overlayMode, containerWidth: width
            )
            if isOverlay, openRequest != nil, selection != nil, columnVisibility != .detailOnly {
                autoCollapsedOverlay = true
                columnVisibility = .detailOnly
                splitOverlay.dismissOverlayIfNeeded {}
            } else if !isOverlay, autoCollapsedOverlay, columnVisibility == .detailOnly {
                autoCollapsedOverlay = false
                columnVisibility = .all
            }
        }
        #endif
    }

    private var splitSelection: Binding<FeedbackRoute?> {
        Binding(
            get: { selection },
            set: { next in
                guard let next else {
                    selection = nil
                    return
                }
                openInSplit(next, animation: ChatMotion.swap)
            }
        )
    }
}

private extension FeedbackRequestsView {
    /// Selects a conversation or new draft in the split view. When the sidebar is an overlay drawer (iPad portrait /
    /// narrow split), dismisses the overlay first and focuses any new composer only after dismissal finishes so the
    /// keyboard never rises over a dimmed, half-occluded detail pane.
    func openInSplit(_ route: FeedbackRoute, animation: Animation) {
        let shouldFocusNew = model.thread(for: route) == nil
        #if os(iOS)
        let dismissOverlay = FeedbackSplitMetrics.shouldDismissSidebarOnSelection(
            mode: splitOverlay.overlayMode,
            containerWidth: splitWidth
        )
        if dismissOverlay {
            if selection == route, !splitOverlay.isOverlayVisible, columnVisibility == .detailOnly {
                if shouldFocusNew {
                    composerFocusTrigger += 1
                }
                return
            }
            let focusToken = UUID()
            pendingFocusToken = focusToken
            deferNewComposerFocus = shouldFocusNew
            autoCollapsedOverlay = true
            withAnimation(animation) {
                selection = route
                columnVisibility = .detailOnly
            }
            splitOverlay.dismissOverlayIfNeeded {
                guard pendingFocusToken == focusToken else { return }
                deferNewComposerFocus = false
                if shouldFocusNew, selection == route, !splitOverlay.isOverlayVisible {
                    composerFocusTrigger += 1
                }
            }
            return
        }
        #endif
        pendingFocusToken = nil
        deferNewComposerFocus = false
        let reusingSameRoute = selection == route
        withAnimation(animation) {
            selection = route
        }
        if shouldFocusNew, reusingSameRoute {
            composerFocusTrigger += 1
        }
    }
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
