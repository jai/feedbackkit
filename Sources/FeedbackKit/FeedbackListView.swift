import AgentChatKit
import SwiftUI

/// The conversations, newest first; on a wide screen the open one is marked, and a new one not sent yet sits on top.
struct FeedbackListView: View {
    @Environment(\.chatTheme) var theme
    @Bindable var model: FeedbackRequestsModel
    let selected: FeedbackRoute?
    var routeSelection: Binding<FeedbackRoute?>? = nil
    /// Pushed rows carry a chevron; rows beside their conversation are marked instead.
    let isStacked: Bool
    /// True while a conversation is pushed above this list in a `NavigationStack`, so background refreshes keep row
    /// order and scroll position anchored for pop-back.
    var isConversationPushed = false
    let customLabel: ((FeedbackThread) -> AnyView?)?
    let actions: (FeedbackThread) -> ChatThreadActions
    let open: (FeedbackRoute) -> Void
    @State var showsArchived = false
    @State var isScrolling = false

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
            .overlay(alignment: .top) {
                pendingOrderPill
                    .animation(ChatMotion.fold, value: model.hasPendingListOrderChanges)
            }
            .safeAreaInset(edge: .top, spacing: 0) {
                filterHeader
            }
            .onChange(of: isConversationPushed, initial: true) { _, pushed in
                model.isConversationPushed = pushed
            }
            .animation(ChatMotion.fold, value: model.archived)
            .animation(ChatMotion.fold, value: model.statusFilter)
            .animation(ChatMotion.fold, value: model.areaFilter)
            .animation(ChatMotion.fold, value: model.groupByArea)
            .animation(ChatMotion.fold, value: unsent)
    }

    @ViewBuilder private var listContent: some View {
        Group {
            if model.groupByArea {
                groupedThreads
            } else {
                threads
            }
        }
        .refreshable { await model.refresh(applyingOrder: true) }
        .onScrollGeometryChange(for: Bool.self) { geometry in
            geometry.contentOffset.y + geometry.contentInsets.top > 12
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

    /// The rows, each on its card across the list's width on the phone and the iPad; the Mac's list draws its own.
    private var threads: some View {
        let list = ChatThreadList(items: model.displayedFeedbackThreads, title: \.title, actions: rowActions,
                                  selection: threadSelection, open: { open(.thread($0.id)) }) { thread in
            row(
                route: .thread(thread.id), title: thread.title,
                date: try? Date(thread.createdAt, strategy: .iso8601), isSelected: selectedThread == thread.id,
                thread: thread, custom: customLabel?(thread)
            )
        } header: {
            listHeader
        } footer: {
            archivedSection.onPage()
            if let error = model.listError {
                Text(error)
                    .accessibilityIdentifier("feedback-list-error")
                    .font(theme.font(.footnote))
                    .foregroundStyle(theme.toneBad)
                    .padding(.horizontal, ChatSpace.lg)
                    .onPage()
            }
        }
        #if os(iOS)
        return list.rowBackground { thread in
            FeedbackRowCard(isSelected: !isStacked && selectedThread == thread.id)
        }
        .environment(\.defaultMinListRowHeight, 24)
        .background(
            FeedbackListScrollStabilizer(
                contentRevision: model.listContentRevision,
                resetRevision: model.listOrderResetRevision,
                isCovered: isConversationPushed,
                isScrolling: isScrolling
            )
        )
        #else
        return list
        #endif
    }

    @ViewBuilder private var listHeader: some View {
        // Only once this launch has read it: a kept list, or none yet, does not know.
        if model.hasReadList, !model.list.builderOnline {
            BuilderNote().padding(.bottom, ChatSpace.xs).onPage()
        }
        if !model.isIssueMode {
            FeedbackCoordinatorRow(
                thread: model.coordinatorThread,
                isStacked: isStacked,
                isSelected: isCoordinatorSelected,
                open: { open(.coordinator) }
            )
        }
        if !model.isIssueMode, !model.displayedFeedbackThreads.isEmpty || unsent != nil {
            Text("Feedback")
                .chatTextStyle(.meta)
                .fontWeight(.semibold)
                .foregroundStyle(theme.inkQuiet)
                .listRowInsets(EdgeInsets(
                    top: 6, leading: theme.spacing.rowInsets.leading,
                    bottom: 2, trailing: theme.spacing.rowInsets.trailing
                ))
                .onPage()
                .accessibilityIdentifier("feedback-threads-section-label")
        }
        if let unsent {
            row(route: unsent, title: "New feedback", date: nil, isSelected: true)
                .unsentRow()
                .transition(.opacity)
        }
        if model.displayedFeedbackThreads.isEmpty, unsent == nil {
            emptyState
        }
    }

    @ViewBuilder
    private func row(
        route: FeedbackRoute, title: String, date: Date?, isSelected: Bool, thread: FeedbackThread? = nil,
        custom: AnyView? = nil
    ) -> some View {
        FeedbackThreadRow(
            route: route, title: title, date: date, isStacked: isStacked, isSelected: isSelected,
            thread: thread, custom: custom,
            isExpanded: thread.map { model.isExpanded($0.id) } ?? false,
            open: { open(route) },
            toggleExpanded: {
                guard let id = thread?.id else { return }
                withAnimation(ChatMotion.fold) { model.toggleExpanded(id) }
            }
        )
    }
}

extension FeedbackListView {
    @ViewBuilder var emptyState: some View {
        if !model.feedbackThreads.isEmpty, model.statusFilter != .all || model.areaFilter != nil {
            VStack(alignment: .leading, spacing: ChatSpace.xs) {
                Text(emptyFilterMessage)
                    .font(theme.font(.footnote))
                    .foregroundStyle(theme.inkQuiet)
                Button("Show all") {
                    withAnimation(ChatMotion.fold) {
                        model.statusFilter = .all
                        model.areaFilter = nil
                    }
                }
                .chatTextStyle(.control)
                .accessibilityIdentifier("feedback-filter-reset")
            }
            .padding(.horizontal, ChatSpace.lg)
            .padding(.vertical, ChatSpace.sm)
            .accessibilityIdentifier("feedback-filter-empty")
            .onPage()
        } else {
            Text(model.list.notice ?? FeedbackList.agentNotice)
                .font(theme.font(.footnote))
                .foregroundStyle(theme.inkQuiet)
                .padding(.horizontal, ChatSpace.lg)
                .accessibilityIdentifier("feedback-empty")
                .onPage()
        }
    }

    private var emptyFilterMessage: String {
        if let area = FeedbackArea.normalized(model.areaFilter) {
            return model.statusFilter == .all
                ? "No feedback in \(area) right now."
                : "No \(model.statusFilter.label.lowercased()) feedback in \(area)."
        }
        return model.statusFilter.emptyMessage
    }

    /// The host's actions, with Archive on this device when the host brings none.
    func rowActions(_ thread: FeedbackThread) -> ChatThreadActions {
        var actions = actions(thread)
        if actions.archive == nil {
            actions.archive = { [model] in
                model.archive(thread.id)
                return .success(())
            }
        }
        return actions
    }

    /// "Show archived (N)", and when open each archived chat with Unarchive.
    @ViewBuilder var archivedSection: some View {
        let archived = model.archivedThreads
        if !archived.isEmpty {
            VStack(alignment: .leading, spacing: ChatSpace.xs) {
                Button(showsArchived ? "Hide archived" : "Show archived (\(archived.count))") {
                    withAnimation(ChatMotion.fold) { showsArchived.toggle() }
                }
                .chatTextStyle(.control)
                .accessibilityIdentifier("feedback-show-archived")
                if showsArchived {
                    ForEach(archived) { thread in
                        HStack(spacing: ChatSpace.sm) {
                            Text(thread.title)
                                .font(theme.font(.subheadline))
                                .foregroundStyle(theme.inkQuiet)
                                .lineLimit(1)
                            Spacer(minLength: ChatSpace.sm)
                            Button("Unarchive") {
                                withAnimation(ChatMotion.fold) { model.unarchive(thread.id) }
                            }
                            .chatTextStyle(.control)
                            .accessibilityIdentifier("feedback-unarchive")
                        }
                        .accessibilityElement(children: .contain)
                        .accessibilityIdentifier("feedback-archived-thread")
                    }
                }
            }
            .padding(.horizontal, ChatSpace.lg)
            .padding(.vertical, ChatSpace.sm)
        }
    }
}
