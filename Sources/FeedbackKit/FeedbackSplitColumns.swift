import AgentChatKit
import SwiftUI

/// Identifies a feedback conversation, the pinned Coordinator chat, or an unsent new-feedback draft selected inside
/// a host-managed split view (`FeedbackListColumn` and `FeedbackDetailColumn`).
public struct FeedbackSelection: Hashable, Sendable {
    let route: FeedbackRoute

    init(route: FeedbackRoute) {
        self.route = route
    }

    /// The pinned Coordinator conversation.
    public static let coordinator = FeedbackSelection(route: .coordinator)

    /// An existing feedback thread by its thread identifier.
    public static func thread(_ id: String) -> FeedbackSelection {
        FeedbackSelection(route: .thread(id))
    }

    /// An unsent new-feedback draft conversation.
    public static func new(_ id: UUID = UUID()) -> FeedbackSelection {
        FeedbackSelection(route: .new(id))
    }

    /// True when this selection represents the pinned Coordinator chat.
    public var isCoordinator: Bool {
        route == .coordinator
    }

    /// True when this selection started as an unsent new-feedback draft.
    public var isNewDraft: Bool {
        if case .new = route {
            return true
        }
        return false
    }

    /// Resolves the live thread identifier backing this selection, or `nil` while an unsent draft has no thread yet.
    @MainActor
    public func threadID(in model: FeedbackRequestsModel) -> String? {
        model.thread(for: route)
    }
}

extension FeedbackRequestsModel {
    /// Returns a selection for composing new feedback, reusing `current` if it is still an unsent draft.
    public func composeFeedback(reusing current: FeedbackSelection?) -> FeedbackSelection {
        FeedbackSelection(route: compose(reusing: current?.route))
    }

    /// Resolves an incoming open request into a `FeedbackSelection`, preserving `current` when it already tracks the
    /// requested thread's draft box.
    public func selection(for request: FeedbackOpenRequest, keeping current: FeedbackSelection?) -> FeedbackSelection? {
        open(request, stacked: [], selected: current?.route).selection.map(FeedbackSelection.init(route:))
    }
}

/// Hosts FeedbackKit's conversation list directly as a column inside a parent `NavigationSplitView` (for example, the
/// content column of a three-column macOS or iPadOS layout) without adding a nested split view or duplicate sidebar.
public struct FeedbackListColumn: View {
    @Environment(\.chatTheme) private var theme
    @Bindable private var model: FeedbackRequestsModel
    @Binding private var selection: FeedbackSelection?
    private var rowLabel: ((FeedbackThread) -> AnyView?)?
    private var rowActions: (FeedbackThread) -> ChatThreadActions = { _ in ChatThreadActions() }
    private var configuredModelOptions: [FeedbackModelOption]?
    private var configuredDefaultModelOption: FeedbackModelOption?
    private var searchMode: FeedbackSearchMode = .automatic
    private var openRequest: FeedbackOpenRequest?
    private var showsComposeButton = true
    @State private var selectionOrigin: FeedbackSelectionPolicy.SelectionOrigin = .none
    @State private var localSearchQuery = ""
    #if os(iOS)
    @State private var isSearchPresented = false
    #endif

    private var currentResolvedThreadID: String? {
        selection.flatMap { model.thread(for: $0.route) }
    }

    public init(model: FeedbackRequestsModel, selection: Binding<FeedbackSelection?>) {
        self.model = model
        _selection = selection
    }

    /// Custom row content and archive/delete hooks matching `FeedbackRequestsView.threadRows(label:actions:)`.
    public func threadRows(
        label: @escaping (FeedbackThread) -> AnyView? = { _ in nil },
        actions: @escaping (FeedbackThread) -> ChatThreadActions = { _ in ChatThreadActions() }
    ) -> Self {
        var view = self
        view.rowLabel = label
        view.rowActions = actions
        return view
    }

    /// Configures the model presets offered by the composer Model Chooser.
    public func modelOptions(
        _ options: [FeedbackModelOption],
        default defaultOption: FeedbackModelOption = .auto
    ) -> Self {
        var view = self
        view.configuredModelOptions = options
        view.configuredDefaultModelOption = defaultOption
        return view
    }

    /// Opens a pushed or deep-linked feedback chat in the bound `selection`.
    public func opening(_ request: FeedbackOpenRequest?) -> Self {
        var view = self
        view.openRequest = request
        return view
    }

    /// Controls built-in, disabled, or host-driven list search so embedded columns never show duplicate search fields.
    public func search(_ mode: FeedbackSearchMode) -> Self {
        var view = self
        view.searchMode = mode
        return view
    }

    /// Controls whether the list column adds its own "New feedback" primary toolbar button (enabled by default).
    public func showsComposeButton(_ shows: Bool) -> Self {
        var view = self
        view.showsComposeButton = shows
        return view
    }

    public var body: some View {
        FeedbackListView(
            model: model,
            selected: selection?.route,
            routeSelection: routeBinding,
            isStacked: false,
            isEmbeddedColumn: true,
            searchText: builtInSearchBinding,
            searchPresented: builtInSearchPresented,
            clearSearch: clearSearchFromUserAction,
            customLabel: rowLabel,
            actions: rowActions
        ) { route in
            applyColumnSelection(.userSelect(route), animation: ChatMotion.swap)
        }
        .environment(\.feedbackCardHorizontalInset, ChatSpace.md)
        .contentMargins(.horizontal, 0, for: .scrollContent)
        .inlineNavigationTitle()
        .navigationTitle("Feedback")
        .toolbar {
            if showsComposeButton {
                ToolbarItem(placement: .primaryAction) {
                    Button("New feedback", systemImage: theme.symbols.compose) {
                        let draft = model.composeFeedback(reusing: selection)
                        applyColumnSelection(.userCompose(draft.route), animation: ChatMotion.fold)
                    }
                    .accessibilityIdentifier("feedback-new")
                }
            }
        }
        .onChange(of: configuredModelOptions, initial: true) { _, options in
            if let options { model.modelOptions = options }
        }
        .onChange(of: configuredDefaultModelOption, initial: true) { _, option in
            if let option { model.defaultModelOption = option }
        }
        .onChange(of: activeDrivenSearchQuery, initial: true) { _, next in
            if let next { model.scheduleInteractiveSearch(next) }
        }
        .task(id: ObjectIdentifier(model)) {
            if let options = configuredModelOptions { model.modelOptions = options }
            if let option = configuredDefaultModelOption { model.defaultModelOption = option }
            if let next = activeDrivenSearchQuery { model.scheduleInteractiveSearch(next) }
            await model.refresh()
        }
        .onDisappear { clearScopedSearch() }
        .onChange(of: openRequest, initial: true) { _, request in
            guard let request else { return }
            if let resolved = model.selection(for: request, keeping: selection) {
                applyColumnSelection(.openRequest(resolved.route), animation: ChatMotion.swap)
            }
            Task { await model.refresh() }
        }
        .onChange(of: model.selectionListSnapshot, initial: true) { _, snapshot in
            applyColumnSelection(.reconcile, snapshot: snapshot)
        }
        .onChange(of: currentResolvedThreadID) { _, _ in
            applyColumnSelection(.reconcile)
        }
    }

    private var routeBinding: Binding<FeedbackRoute?> {
        Binding(
            get: { selection?.route },
            set: { next in
                guard let next else { return }
                applyColumnSelection(.userSelect(next), animation: ChatMotion.swap)
            }
        )
    }

    private func applyColumnSelection(
        _ action: FeedbackSelectionPolicy.Action,
        snapshot: FeedbackSelectionPolicy.ListSnapshot? = nil,
        animation: Animation? = nil
    ) {
        let currentRoute = selection?.route
        let inferredOrigin: FeedbackSelectionPolicy.SelectionOrigin = if currentRoute == nil {
            .none
        } else if selectionOrigin == .none {
            .user
        } else {
            selectionOrigin
        }
        let state = FeedbackSelectionPolicy.State(
            selection: currentRoute,
            origin: inferredOrigin,
            columnVisibility: .all,
            autoCollapsedOverlay: false
        )
        let context = FeedbackSelectionPolicy.Context(
            sizeClass: .regular,
            presentation: .beside,
            savedID: model.savedSelectedChatID,
            list: snapshot ?? model.selectionListSnapshot,
            pinnedOpenChatID: openRequest?.chat,
            resolvedCurrentThreadID: currentRoute.flatMap(model.thread(for:))
        )
        let output = FeedbackSelectionPolicy.reduce(state: state, context: context, action: action)
        if let persistID = output.persistChatID {
            model.persistSelectedChatID(persistID)
        }
        selectionOrigin = output.state.origin
        let nextSelection = output.state.selection.map(FeedbackSelection.init(route:))
        guard selection != nextSelection else { return }
        if let animation {
            withAnimation(animation) {
                selection = nextSelection
            }
        } else {
            selection = nextSelection
        }
    }

    private var activeDrivenSearchQuery: String? {
        switch searchMode {
        case .automatic:
            localSearchQuery
        case .disabled:
            nil
        case .external(let binding):
            binding.wrappedValue
        }
    }

    private var builtInSearchBinding: Binding<String>? {
        guard case .automatic = searchMode else { return nil }
        return $localSearchQuery
    }

    private var builtInSearchPresented: Binding<Bool>? {
        #if os(iOS)
        guard case .automatic = searchMode else { return nil }
        return $isSearchPresented
        #else
        return nil
        #endif
    }

    private func clearScopedSearch() {
        if case .automatic = searchMode {
            localSearchQuery = ""
            #if os(iOS)
            isSearchPresented = false
            #endif
        }
        model.clearSearch()
    }

    private func clearSearchFromUserAction() {
        switch searchMode {
        case .automatic:
            localSearchQuery = ""
            #if os(iOS)
            isSearchPresented = false
            #endif
        case .disabled:
            break
        case .external(let binding):
            binding.wrappedValue = ""
        }
        model.clearSearch()
    }
}

/// Hosts FeedbackKit's selected conversation (or empty placeholder) directly inside the detail column of a parent
/// `NavigationSplitView`, paired with `FeedbackListColumn`.
public struct FeedbackDetailColumn: View {
    @Environment(\.chatTheme) private var theme
    @Bindable private var model: FeedbackRequestsModel
    private let selection: FeedbackSelection?
    private let conversation: ((FeedbackConversation) -> AnyView?)?
    private var liveIdentifiers = FeedbackLiveIdentifiers()
    private var showsOfflineBanner = true

    public init(model: FeedbackRequestsModel, selection: FeedbackSelection?) {
        self.model = model
        self.selection = selection
        conversation = nil
    }

    /// Hosts FeedbackKit's first-message flow and hands off to the host's conversation view once the thread exists.
    public init(
        model: FeedbackRequestsModel,
        selection: FeedbackSelection?,
        conversation: @escaping (FeedbackConversation) -> AnyView?
    ) {
        self.model = model
        self.selection = selection
        self.conversation = conversation
    }

    /// Accessibility identifiers forwarded to live conversation controls.
    public func liveControls(identifiers: FeedbackLiveIdentifiers) -> Self {
        var view = self
        view.liveIdentifiers = identifiers
        return view
    }

    /// Controls whether the detail pane renders the builder-offline banner (enabled by default). Side-by-side hosts
    /// whose `FeedbackListColumn` already displays the offline banner can pass `false` to avoid repeating it.
    public func showsBuilderOfflineBanner(_ shows: Bool) -> Self {
        var view = self
        view.showsOfflineBanner = shows
        return view
    }

    public var body: some View {
        ZStack {
            if let selection {
                FeedbackChatView(
                    model: model,
                    route: selection.route,
                    conversation: conversation,
                    identifiers: liveIdentifiers,
                    showsOfflineBanner: showsOfflineBanner
                )
                .id(selection.route)
                .transition(.opacity)
            } else {
                ContentUnavailableView(
                    "No feedback open",
                    systemImage: theme.symbols.conversation,
                    description: Text("Pick a conversation, or start new feedback.")
                )
                .transition(.opacity)
            }
        }
        .animation(ChatMotion.swap, value: selection)
        .readableContentWidth()
    }
}
