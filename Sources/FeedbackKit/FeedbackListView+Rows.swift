import AgentChatKit
import SwiftUI

extension FeedbackListView {
    @ViewBuilder
    func remainingSectionHeader(count: Int) -> some View {
        HStack(spacing: ChatSpace.xs) {
            Text("Feedback")
                .chatTextStyle(.meta)
                .fontWeight(.semibold)
                .foregroundStyle(theme.inkQuiet)
            FeedbackCountBadge(count: count, tone: .muted)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, sectionHeaderHorizontalInset)
        .padding(.top, ChatSpace.xs)
        .padding(.bottom, 6)
        .listRowInsets(EdgeInsets())
        .onPage()
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
        .accessibilityIdentifier("feedback-threads-section-label")
    }

    private var sectionHeaderHorizontalInset: CGFloat {
        #if os(macOS)
        ChatSpace.md
        #else
        cardHorizontalInset
        #endif
    }

    @ViewBuilder
    var listFooterSection: some View {
        Section {
            archivedSection
            if let error = model.listError, !showsInitialError {
                VStack(alignment: .leading, spacing: ChatSpace.xs) {
                    Text(error)
                        .accessibilityIdentifier("feedback-list-error")
                        .font(theme.font(.footnote))
                        .foregroundStyle(theme.toneBad)
                    Button("Try again") {
                        Task { await model.refresh(applyingOrder: true) }
                    }
                    .buttonStyle(.borderless)
                    .chatTextStyle(.control)
                    .disabled(model.isLoadingList)
                    .feedbackKeyboardDismissExcluded()
                    .accessibilityIdentifier("feedback-list-retry")
                }
                .padding(.horizontal, cardHorizontalInset)
                .padding(.vertical, ChatSpace.sm)
                .listRowInsets(EdgeInsets())
                .onPage()
            }
        }
    }

    @ViewBuilder
    func feedbackListRow(
        for thread: FeedbackThread,
        hideAreaChip: Bool,
        waitingPosition: FeedbackCardPosition?
    ) -> some View {
        let isRowSelected = !isStacked && selectedThread == thread.id
        let baseRow = configuredThreadRow(
            for: thread,
            hideAreaChip: hideAreaChip,
            isSelected: isRowSelected
        )

        if let waitingPosition {
            baseRow.feedbackListCardSegment(
                waitingPosition,
                tone: .waiting,
                insets: FeedbackCardMetrics.rowInsets,
                isSelected: isRowSelected,
                bottomSpacing: FeedbackCardMetrics.sectionGap
            )
        } else {
            baseRow.feedbackListCard(
                .item,
                insets: FeedbackCardMetrics.rowInsets,
                isSelected: isRowSelected,
                topSpacing: model.isIssueMode ? ChatSpace.xs : 0,
                bottomSpacing: FeedbackCardMetrics.cardSpacing
            )
        }
    }

    private func configuredThreadRow(
        for thread: FeedbackThread,
        hideAreaChip: Bool,
        isSelected: Bool
    ) -> some View {
        let hooks = rowActions(thread)
        let isPending = pendingActionIDs.contains(thread.id)
        return FeedbackThreadRow(
            route: .thread(thread.id),
            title: thread.title,
            date: try? Date(thread.createdAt, strategy: .iso8601),
            isStacked: isStacked,
            isSelected: isSelected,
            thread: thread,
            custom: customLabel?(thread),
            isExpanded: model.isExpanded(thread.id),
            showsAreaChip: !hideAreaChip,
            isUnread: !isSelected && model.isUnread(thread),
            open: { open(.thread(thread.id)) },
            toggleExpanded: {
                withAnimation(ChatMotion.fold) { model.toggleExpanded(thread.id) }
            }
        )
        .disabled(isPending)
        .overlay(alignment: .trailing) {
            if isPending {
                ProgressView()
                    .padding(theme.spacing.sm)
                    .accessibilityLabel("Updating thread")
            }
        }
        .tag(thread.id)
        .modifier(FeedbackRowActionsModifier(
            hooks: hooks,
            isPending: isPending,
            onArchive: { action in performAction(action, on: thread) },
            onRequestDelete: { pendingDeleteThread = thread },
            onRename: model.canRename(thread) ? { renaming = RenamePrompt(thread: thread) } : nil
        ))
    }

    func performAction(_ action: @escaping ChatThreadActions.Action, on thread: FeedbackThread) {
        guard !pendingActionIDs.contains(thread.id) else { return }
        pendingActionIDs.insert(thread.id)
        Task {
            let result = await action()
            pendingActionIDs.remove(thread.id)
            if case let .failure(error) = result {
                actionFailure = ActionFailure(title: thread.title, message: error.message)
            }
        }
    }

    var loadingState: some View {
        HStack(spacing: ChatSpace.sm) {
            ProgressView()
                #if os(macOS)
                .controlSize(.small)
                #endif
            Text("Loading feedback…")
                .font(theme.font(.footnote))
                .foregroundStyle(theme.inkQuiet)
        }
        .padding(FeedbackCardMetrics.inlineInsets)
        .frame(maxWidth: .infinity, alignment: .leading)
        .feedbackInlineCard(.inline)
        .padding(.horizontal, cardHorizontalInset)
        .padding(.vertical, ChatSpace.sm)
        .listRowInsets(EdgeInsets())
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("feedback-list-loading")
        .onPage()
    }

    func initialErrorState(_ error: String) -> some View {
        VStack(alignment: .leading, spacing: ChatSpace.sm) {
            Text(error)
                .font(theme.font(.footnote))
                .foregroundStyle(theme.toneBad)
                .accessibilityIdentifier("feedback-list-error")
            Button("Try again") {
                Task { await model.refresh(applyingOrder: true) }
            }
            .buttonStyle(.borderless)
            .chatTextStyle(.control)
            .disabled(model.isLoadingList)
            .feedbackKeyboardDismissExcluded()
            .accessibilityIdentifier("feedback-list-retry")
        }
        .padding(FeedbackCardMetrics.inlineInsets)
        .frame(maxWidth: .infinity, alignment: .leading)
        .feedbackInlineCard(.inline)
        .padding(.horizontal, cardHorizontalInset)
        .padding(.vertical, ChatSpace.sm)
        .listRowInsets(EdgeInsets())
        .onPage()
    }

    var searchEmptyState: some View {
        VStack(alignment: .leading, spacing: ChatSpace.sm) {
            Label {
                Text(searchEmptyMessage)
                    .font(theme.font(.footnote))
                    .foregroundStyle(theme.inkQuiet)
            } icon: {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(theme.inkQuiet)
            }
            HStack(spacing: ChatSpace.md) {
                Button("Clear search") {
                    clearSearchFromUserAction()
                }
                .buttonStyle(.borderless)
                .chatTextStyle(.control)
                .accessibilityIdentifier("feedback-search-clear")
                if model.statusFilter != .all || model.areaFilter != nil {
                    Button("Show all") {
                        clearSearchFromUserAction()
                        model.statusFilter = .all
                        model.areaFilter = nil
                    }
                    .buttonStyle(.borderless)
                    .chatTextStyle(.control)
                    .accessibilityIdentifier("feedback-search-reset-all")
                }
            }
            .feedbackKeyboardDismissExcluded()
        }
        .padding(FeedbackCardMetrics.inlineInsets)
        .frame(maxWidth: .infinity, alignment: .leading)
        .feedbackInlineCard(.inline)
        .padding(.horizontal, cardHorizontalInset)
        .padding(.vertical, ChatSpace.sm)
        .listRowInsets(EdgeInsets())
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("feedback-search-empty")
        .onPage()
    }

    private func clearSearchFromUserAction() {
        if case .external(let binding) = searchMode {
            binding.wrappedValue = ""
        }
        model.clearSearch()
    }

    private var searchEmptyMessage: String {
        let query = FeedbackSearch.normalizedQuery(model.searchQuery)
        if model.statusFilter != .all || model.areaFilter != nil {
            return "No matching feedback for “\(query)” with the current filters."
        }
        return "No feedback matching “\(query)”."
    }

    @ViewBuilder var emptyState: some View {
        if !model.feedbackThreads.isEmpty, model.statusFilter != .all || model.areaFilter != nil {
            VStack(alignment: .leading, spacing: ChatSpace.sm) {
                Text(emptyFilterMessage)
                    .font(theme.font(.footnote))
                    .foregroundStyle(theme.inkQuiet)
                Button("Show all") {
                    model.statusFilter = .all
                    model.areaFilter = nil
                }
                .chatTextStyle(.control)
                .feedbackKeyboardDismissExcluded()
                .accessibilityIdentifier("feedback-filter-reset")
            }
            .padding(FeedbackCardMetrics.inlineInsets)
            .frame(maxWidth: .infinity, alignment: .leading)
            .feedbackInlineCard(.inline)
            .padding(.horizontal, cardHorizontalInset)
            .padding(.vertical, ChatSpace.sm)
            .listRowInsets(EdgeInsets())
            .accessibilityIdentifier("feedback-filter-empty")
            .onPage()
        } else {
            Text(model.list.notice ?? FeedbackList.agentNotice)
                .font(theme.font(.footnote))
                .foregroundStyle(theme.inkQuiet)
                .padding(.horizontal, cardHorizontalInset)
                .padding(.vertical, ChatSpace.sm)
                .listRowInsets(EdgeInsets())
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
        if !archived.isEmpty, !model.hasActiveSearchQuery {
            Button(showsArchived ? "Hide archived" : "Show archived (\(archived.count))") {
                withAnimation(ChatMotion.fold) { showsArchived.toggle() }
            }
            .buttonStyle(.borderless)
            .chatTextStyle(.control)
            .feedbackKeyboardDismissExcluded()
            .padding(.horizontal, cardHorizontalInset)
            .padding(.vertical, ChatSpace.sm)
            .listRowInsets(EdgeInsets())
            .onPage()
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
                        .buttonStyle(.borderless)
                        .chatTextStyle(.control)
                        .feedbackKeyboardDismissExcluded()
                        .accessibilityIdentifier("feedback-unarchive")
                    }
                    .padding(.horizontal, cardHorizontalInset)
                    .padding(.vertical, ChatSpace.xs)
                    .listRowInsets(EdgeInsets())
                    .onPage()
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("feedback-archived-thread")
                }
            }
        }
    }
}

private struct FeedbackRowActionsModifier: ViewModifier {
    @Environment(\.chatTheme) private var theme
    let hooks: ChatThreadActions
    let isPending: Bool
    let onArchive: (@escaping ChatThreadActions.Action) -> Void
    let onRequestDelete: () -> Void
    /// Rename…, in the row's menu: nil where the chat keeps its name (an issue chat, the Coordinator).
    var onRename: (() -> Void)?

    func body(content: Content) -> some View {
        let withMenu = Group {
            if hooks.archive != nil || hooks.delete != nil || onRename != nil {
                content.contextMenu {
                    if let onRename {
                        Button("Rename…", systemImage: "pencil", action: onRename)
                            .chatTextStyle(.control)
                            .disabled(isPending)
                    }
                    actionButtons
                }
            } else {
                content
            }
        }
        #if os(iOS)
        if hooks.archive != nil || hooks.delete != nil {
            withMenu.swipeActions(edge: .trailing, allowsFullSwipe: false) {
                actionButtons
            }
        } else {
            withMenu
        }
        #else
        withMenu
        #endif
    }

    @ViewBuilder private var actionButtons: some View {
        if let archive = hooks.archive {
            Button("Archive", systemImage: theme.symbols.archive) {
                onArchive(archive)
            }
            .chatTextStyle(.control)
            .disabled(isPending)
        }
        if hooks.delete != nil {
            Button("Delete", systemImage: theme.symbols.delete, role: .destructive) {
                onRequestDelete()
            }
            .chatTextStyle(.control)
            .disabled(isPending)
        }
    }
}
