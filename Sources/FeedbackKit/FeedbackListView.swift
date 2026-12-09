import AgentChatKit
import SwiftUI

/// The conversations, newest first; on a wide screen the open one is marked, and a new one not sent yet sits on top.
struct FeedbackListView: View {
    struct ActionFailure: Identifiable {
        let id = UUID()
        let title: String
        let message: String
    }

    @Environment(\.chatTheme) var theme
    @Environment(\.accessibilityReduceMotion) var reduceMotion
    @Environment(\.feedbackCardHorizontalInset) var cardHorizontalInset
    @Bindable var model: FeedbackRequestsModel
    let selected: FeedbackRoute?
    var routeSelection: Binding<FeedbackRoute?>? = nil
    /// Pushed rows carry a chevron; rows beside their conversation are marked instead.
    let isStacked: Bool
    /// True while a conversation is pushed above this list in a `NavigationStack`, so background refreshes keep row
    /// order and scroll position anchored for pop-back.
    var isConversationPushed = false
    /// True when hosted inside a parent split view's content column rather than FeedbackKit's own sidebar column.
    var isEmbeddedColumn = false
    /// Non-nil when FeedbackKit attaches its built-in `.searchable` field.
    var searchText: Binding<String>? = nil
    /// Non-nil on iOS when FeedbackKit tracks search presentation so leaving the screen dismisses focus cleanly.
    var searchPresented: Binding<Bool>? = nil
    /// Clears the active search query (local, external host binding, and model state).
    var clearSearch: () -> Void = {}
    /// Clears FeedbackKit-scoped search state when leaving the Feedback screen (without mutating host bindings).
    var onLeaveScreen: () -> Void = {}
    let customLabel: ((FeedbackThread) -> AnyView?)?
    let actions: (FeedbackThread) -> ChatThreadActions
    let open: (FeedbackRoute) -> Void
    @State var showsArchived = false
    @State var isScrolling = false
    @State var pendingDeleteThread: FeedbackThread?
    @State var actionFailure: ActionFailure?
    @State var pendingActionIDs: Set<String> = []

    var unsent: FeedbackRoute? {
        guard let selected, case .new = selected, model.thread(for: selected) == nil else {
            return nil
        }
        return selected
    }

    var selectedThread: String? { selected.flatMap(model.thread(for:)) }

    var isCoordinatorSelected: Bool {
        selected == .coordinator || (selectedThread != nil && selectedThread == model.coordinatorThread?.id)
    }

    private var showsFilterBar: Bool {
        !model.isIssueMode && (!model.feedbackThreads.isEmpty || model.statusFilter != .all || model.areaFilter != nil)
    }

    private var showsAreaBar: Bool {
        showsFilterBar && !model.displayedAvailableAreas.isEmpty
    }

    var threadSelection: Binding<String?>? {
        guard let routeSelection else { return nil }
        return Binding(
            get: {
                guard let route = routeSelection.wrappedValue, route != .coordinator else { return nil }
                guard let id = model.thread(for: route), id != model.coordinatorThread?.id else { return nil }
                return id
            },
            set: { next in
                if next == nil, let current = routeSelection.wrappedValue {
                    if case .coordinator = current { return }
                    if let id = model.thread(for: current),
                       !model.displayedFeedbackThreads.contains(where: { $0.id == id }) {
                        return
                    }
                }
                routeSelection.wrappedValue = model.route(for: next, keeping: routeSelection.wrappedValue)
            }
        )
    }

    var body: some View {
        // Pin the filter bars as a top safe-area inset on the list rather than stacking horizontal ScrollViews above
        // the list in a VStack: a top-edge horizontal ScrollView in a NavigationStack absorbs the navigation bar's top
        // safe area and can shift its pills out of view after pushing and popping a conversation on iOS.
        // Do not animate the List container on background `model.list` mutations: implicit spring transactions over
        // UICollectionView trigger animated cell re-measurements that shift scroll position mid-read.
        listContent
            .modifier(FeedbackSearchModifier(
                text: searchText,
                isPresented: searchPresented,
                isStacked: isStacked,
                isEmbeddedColumn: isEmbeddedColumn
            ))
            .overlay(alignment: .top) {
                pendingOrderPill
                    .animation(reduceMotion ? nil : ChatMotion.fold, value: model.hasPendingListOrderChanges)
            }
            .safeAreaInset(edge: .top, spacing: 0) {
                filterHeader
            }
            .task(id: ObjectIdentifier(model)) {
                await model.ensureInitialLoad()
            }
            .onDisappear {
                model.isListScrolledDown = false
                model.isListScrolling = false
                if !isConversationPushed {
                    onLeaveScreen()
                }
            }
            .onChange(of: isConversationPushed, initial: true) { wasPushed, pushed in
                model.isConversationPushed = pushed
                if wasPushed, !pushed {
                    Task { await model.refresh() }
                }
            }
            .animation(reduceMotion ? nil : ChatMotion.fold, value: model.archived)
            .animation(reduceMotion ? nil : ChatMotion.fold, value: model.groupByArea)
            .animation(reduceMotion ? nil : ChatMotion.fold, value: unsent)
            .animation(
                FeedbackNeedsYouMotion.animation(reduceMotion: reduceMotion),
                value: model.needsYouLiveTransitionRevision
            )
    }

    @ViewBuilder private var listContent: some View {
        Group {
            if model.groupByArea {
                groupedThreads
            } else {
                threads
            }
        }
        .confirmationDialog(
            pendingDeleteThread.map { "Delete \($0.title)?" } ?? "",
            isPresented: Binding(
                get: { pendingDeleteThread != nil },
                set: { if !$0 { pendingDeleteThread = nil } }
            ),
            titleVisibility: .visible
        ) {
            deleteConfirmationButtons
        }
        .alert(
            actionFailure.map { "Couldn’t update \($0.title)" } ?? "",
            isPresented: Binding(
                get: { actionFailure != nil },
                set: { if !$0 { actionFailure = nil } }
            )
        ) {
            Button("OK") { actionFailure = nil }
                .chatTextStyle(.control)
        } message: {
            Text(actionFailure?.message ?? "")
        }
        .refreshable { await model.refresh(applyingOrder: true) }
        .onScrollGeometryChange(for: Bool.self) { geometry in
            geometry.contentOffset.y + geometry.contentInsets.top > 8
        } action: { _, scrolled in
            model.isListScrolledDown = scrolled
        }
        .onScrollPhaseChange { _, phase in
            let active = phase != .idle
            model.isListScrolling = active
            if isScrolling != active {
                isScrolling = active
            }
        }
    }

    @ViewBuilder private var deleteConfirmationButtons: some View {
        if let target = pendingDeleteThread {
            let hooks = rowActions(target)
            Button("Delete", role: .destructive) {
                pendingDeleteThread = nil
                if let delete = hooks.delete {
                    performAction(delete, on: target)
                }
            }
            .chatTextStyle(.control)
            .accessibilityIdentifier(hooks.identifiers.confirmDelete ?? "")
            Button("Cancel", role: .cancel) {
                pendingDeleteThread = nil
            }
            .chatTextStyle(.control)
            .accessibilityIdentifier(hooks.identifiers.cancelDelete ?? "")
        }
    }

    @ViewBuilder private var pendingOrderPill: some View {
        if model.hasPendingListOrderChanges {
            FeedbackPendingOrderPill(label: model.pendingListUpdateLabel) {
                withAnimation(ChatMotion.fold) {
                    model.applyPendingListOrder()
                }
            }
        }
    }

    @ViewBuilder private var filterHeader: some View {
        if showsFilterBar {
            VStack(spacing: 0) {
                FeedbackStatusFilterBar(
                    selection: $model.statusFilter,
                    count: model.count(for:),
                    showsBottomDivider: !showsAreaBar,
                    onReselect: { model.applyPendingListOrder() }
                )
                if showsAreaBar {
                    FeedbackAreaFilterBar(
                        areas: model.displayedAvailableAreas,
                        selectedArea: $model.areaFilter,
                        groupByArea: $model.groupByArea
                    )
                }
            }
            .frame(maxWidth: .infinity)
        }
    }

    /// Flat/status feedback list: pinned Coordinator card, highlighted "Needs you" top section, and inset feedback cards.
    private var threads: some View {
        styledList {
            Section {
                topListHeader(isEmpty: model.displayedFeedbackThreads.isEmpty)
            }
            needsYouSection
            if !model.displayedRemainingFeedbackThreads.isEmpty {
                Section {
                    if !model.isIssueMode {
                        remainingSectionHeader(count: model.displayedRemainingFeedbackThreads.count)
                    }
                    ForEach(model.displayedRemainingFeedbackThreads) { thread in
                        feedbackListRow(for: thread, hideAreaChip: false, waitingPosition: nil)
                    }
                }
            }
            listFooterSection
        }
    }
}

extension FeedbackListView {
    /// Native `List` wrapper preserving macOS keyboard navigation, sidebar selection, and iOS scroll stability.
    @ViewBuilder
    func styledList<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        let base = Group {
            if let threadSelection {
                List(selection: threadSelection) {
                    content()
                }
                .feedbackListStyle(theme: theme)
            } else {
                List {
                    content()
                }
                .feedbackListStyle(theme: theme)
            }
        }
        #if os(iOS)
        base
            .feedbackKeyboardDismissal()
            .background(
                FeedbackListScrollStabilizer(
                    contentRevision: model.listContentRevision,
                    resetRevision: model.listOrderResetRevision,
                    isCovered: isConversationPushed,
                    isScrolling: isScrolling,
                    sectionLayout: listSectionLayout
                )
            )
        #else
        base
            .feedbackKeyboardDismissal()
            .onKeyPress(.return) {
                guard let id = selectedThread,
                      let thread = model.displayedFeedbackThreads.first(where: { $0.id == id }),
                      !pendingActionIDs.contains(thread.id)
                else {
                    return .ignored
                }
                open(.thread(thread.id))
                return .handled
            }
            .onDeleteCommand(perform: macDeleteSelected)
        #endif
    }

    #if os(macOS)
    private var macDeleteSelected: (() -> Void)? {
        guard let id = selectedThread,
              let thread = model.displayedFeedbackThreads.first(where: { $0.id == id }),
              !pendingActionIDs.contains(thread.id),
              rowActions(thread).delete != nil
        else {
            return nil
        }
        return { pendingDeleteThread = thread }
    }
    #endif

    @ViewBuilder
    func topListHeader(isEmpty: Bool) -> some View {
        // Only once this launch has read it: a kept list, or none yet, does not know.
        if model.hasReadList, !model.list.builderOnline {
            BuilderNote()
                .padding(.horizontal, cardHorizontalInset)
                .padding(.top, ChatSpace.sm)
                .padding(.bottom, ChatSpace.xs)
                .listRowInsets(EdgeInsets())
                .onPage()
        }
        if !model.isIssueMode, !model.hasActiveSearchQuery {
            FeedbackCoordinatorRow(
                thread: model.coordinatorThread,
                isStacked: isStacked,
                isSelected: isCoordinatorSelected,
                open: { open(.coordinator) }
            )
        }
        if let unsent {
            FeedbackThreadRow(
                route: unsent, title: "New feedback", date: nil, isStacked: isStacked, isSelected: true,
                thread: nil, custom: nil, isExpanded: false, showsAreaChip: false,
                open: { open(unsent) }, toggleExpanded: {}
            )
            .feedbackListCard(
                .item,
                insets: FeedbackCardMetrics.rowInsets,
                isSelected: true,
                topSpacing: model.isIssueMode ? ChatSpace.sm : 0,
                bottomSpacing: FeedbackCardMetrics.cardSpacing
            )
            .transition(.opacity)
        }
        if isEmpty, unsent == nil {
            if showsInitialLoading {
                loadingState
            } else if showsInitialError, let error = model.listError {
                initialErrorState(error)
            } else if model.hasActiveSearchQuery {
                searchEmptyState
            } else {
                emptyState
            }
        }
    }

    /// True during a cold first entry before the initial list read has completed (or while retrying after an initial
    /// failure) with no cached rows to display yet.
    var showsInitialLoading: Bool {
        !model.hasReadList && model.feedbackThreads.isEmpty && (model.isLoadingList || model.listError == nil)
    }

    /// True when the first fetch failed with no rows loaded yet and no retry is currently in flight.
    var showsInitialError: Bool {
        !model.hasReadList && model.feedbackThreads.isEmpty && !model.isLoadingList && model.listError != nil
    }

    /// Prominent warm-amber "Needs you" top section placed above all remaining sections in both flat and area modes.
    @ViewBuilder
    var needsYouSection: some View {
        if model.showsNeedsYouSection {
            let items = model.displayedNeedsYouThreads
            let lastID = items.last?.id
            let sectionTransition = FeedbackNeedsYouMotion.sectionTransition(reduceMotion: reduceMotion)
            Section {
                FeedbackNeedsYouSectionHeader(count: items.count)
                    .feedbackListCardSegment(
                        .top,
                        tone: .waiting,
                        insets: FeedbackCardMetrics.headerInsets,
                        topSpacing: ChatSpace.xs,
                        bottomSpacing: 0
                    )
                    .id("feedback-needs-you-header")
                    .transition(sectionTransition)
                ForEach(items) { thread in
                    let position: FeedbackCardPosition = thread.id == lastID ? .bottom : .middle
                    feedbackListRow(for: thread, hideAreaChip: false, waitingPosition: position)
                        .transition(sectionTransition)
                }
            }
        }
    }
}
