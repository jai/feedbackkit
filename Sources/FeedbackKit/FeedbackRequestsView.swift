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
    /// Incremented only on screen leave so built-in search state stays isolated inside `FeedbackSearchModifier`.
    @State var searchResetRevision = 0
    /// Where the person is, when the host keeps it (`place(_:)`, FeedbackPlace.swift).
    var hostPlace: Binding<FeedbackPlace>?
    /// The selection and split-column state, read and written through `selectionState`.
    @State var ownSelectionState = FeedbackSelectionPolicy.State.initial
    /// Defers new-composer keyboard focus while an overlay sidebar is dismissing.
    @State var deferNewComposerFocus = false
    /// Monotonic trigger passed to `FeedbackChatView` to focus an unsent composer once the overlay sidebar clears.
    @State var composerFocusTrigger = 0
    /// Token identifying the latest deferred focus request so rapid taps cancel stale completions.
    @State var pendingFocusToken: UUID?
    /// The narrow layout's conversations, pushed by value onto a stack of its own, so they stay open whatever is
    /// presented over them: More's controller dropped its pushes when a full-screen Files or Photos picker closed.
    @State var path: [FeedbackRoute] = []
    /// The narrow layout's next new conversation: one route until its first message makes it a thread.
    @State private var newRoute = FeedbackRoute.new(UUID())
    #if os(iOS)
    @Environment(\.horizontalSizeClass) var sizeClass
    /// More's way back to its list, while the tab is under More (the phone, with more tabs than the bar holds). More's
    /// own bar is hidden then, so the stack's is the only one.
    @State private var more: MoreNavigation?
    @State var splitOverlay = SplitViewOverlayController()
    @State var splitWidth: CGFloat?
    /// Last observed compact/regular layout class so fold/unfold transitions run once through the state table.
    @State private var lastLayoutClass: FeedbackSelectionPolicy.LayoutClass?
    /// One-shot reveal guard ensuring UIKit never leaves the sidebar collapsed on initial entry or unfold.
    @State var pendingInitialSidebarReveal = true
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
            .task(id: model.connection) {
                if let options = configuredModelOptions { model.modelOptions = options }
                if let option = configuredDefaultModelOption { model.defaultModelOption = option }
                await model.refresh()
            }
            .onDisappear {
                // Under a conversation on the host's stack the list is covered, not left.
                if hostPlace == nil || !isConversationPushed {
                    clearScopedSearch()
                }
            }
            .onChange(of: openRequest, initial: true) { _, request in
                guard let request else { return }
                let opened = model.open(request, stacked: path, selected: selection)
                if let target = opened.selection ?? opened.path.last {
                    applySelection(.openRequest(target), animation: ChatMotion.swap)
                }
                // The chat may be newer than the list read last: its row gives the title.
                Task { await model.refresh() }
            }
            .onChange(of: model.selectionListSnapshot, initial: true) { _, snapshot in
                applySelection(.reconcile, snapshot: snapshot)
            }
            .onChange(of: currentResolvedThreadID) { _, next in
                guard next != nil else { return }
                applySelection(.reconcile)
            }
            #if os(iOS)
            .onChange(of: layoutClass, initial: true) { _, next in
                if let previous = lastLayoutClass, previous != next {
                    lastLayoutClass = next
                    applySelection(.sizeClassChanged(from: previous, target: next))
                } else {
                    lastLayoutClass = next
                }
            }
            #endif
            .onChange(of: path) { _, next in
                if layoutClass == .compact, next.isEmpty, selectionState.selection != nil {
                    applySelection(.compactPopToList)
                }
            }
    }

    @ViewBuilder private var layout: some View {
        #if os(iOS)
        if sizeClass == .regular {
            split
        } else if hostPlace != nil {
            stackedList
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
            stackedList
                .navigationDestination(for: FeedbackRoute.self) { route in
                    FeedbackChatView(model: model, route: route, conversation: conversation, identifiers: liveIdentifiers)
                }
        }
    }

    /// The narrow layout's list, at the root of a stack: this view's own, or the host's.
    private var stackedList: some View {
        FeedbackListView(
            model: model, selected: nil, isStacked: true, isConversationPushed: isConversationPushed,
            searchMode: searchMode, searchResetRevision: searchResetRevision,
            onLeaveScreen: clearScopedSearch, customLabel: rowLabel, actions: rowActions
        ) { applySelection(.userSelect($0)) }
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
                        applySelection(.userCompose(newRoute))
                    }
                    .accessibilityIdentifier("feedback-new")
                }
            }
    }

    private var split: some View {
        NavigationSplitView(columnVisibility: splitColumnVisibility) {
            FeedbackListView(
                model: model, selected: selection, routeSelection: splitSelection, isStacked: false,
                searchMode: searchMode, searchResetRevision: searchResetRevision,
                onLeaveScreen: clearScopedSearch, customLabel: rowLabel, actions: rowActions
            ) { applySelection(.userSelect($0), animation: ChatMotion.swap) }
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
                .inlineNavigationTitle()
                .navigationTitle("Feedback")
                .sidebarSurface()
                .toolbar {
                    ToolbarItem(placement: .primaryAction) {
                        Button("New feedback", systemImage: theme.symbols.compose) {
                            applySelection(.userCompose(model.compose(reusing: selection)), animation: ChatMotion.fold)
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
            .background(SplitViewOverlayProbe(controller: splitOverlay) {
                ensureSidebarVisibleOnInitialAttach()
            })
            #endif
        }
        .navigationSplitViewStyle(.balanced)
        #if os(iOS)
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width in
            guard width > 0 else { return }
            splitWidth = width
            applySelection(.presentationChanged)
        }
        #endif
    }
}
