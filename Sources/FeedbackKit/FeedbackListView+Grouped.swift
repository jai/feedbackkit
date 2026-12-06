import AgentChatKit
import SwiftUI

extension FeedbackListView {
    /// Area-grouped feedback list showing each Feature Area as a section header with active-agent counts.
    @ViewBuilder
    var groupedThreads: some View {
        let grouped = Group {
            if let threadSelection {
                List(selection: threadSelection) {
                    groupedListContent
                }
                .groupedListStyle(theme: theme)
            } else {
                List {
                    groupedListContent
                }
                .groupedListStyle(theme: theme)
            }
        }
        #if os(iOS)
        grouped.background(
            FeedbackListScrollStabilizer(
                contentRevision: model.listContentRevision,
                resetRevision: model.listOrderResetRevision,
                isCovered: isConversationPushed,
                isScrolling: isScrolling
            )
        )
        #else
        grouped
        #endif
    }

    @ViewBuilder
    private var groupedListContent: some View {
        Section {
            groupedTopHeader
        }
        ForEach(model.displayedGroupedFeedbackThreads) { group in
            let isCollapsed = model.isAreaCollapsed(group.id)
            Section {
                if !isCollapsed {
                    ForEach(group.threads) { thread in
                        groupedRow(for: thread, hideAreaChip: true)
                    }
                }
            } header: {
                FeedbackAreaSectionHeader(
                    group: group,
                    isCollapsed: isCollapsed,
                    toggle: {
                        withAnimation(ChatMotion.fold) {
                            model.toggleAreaCollapsed(group.id)
                        }
                    }
                )
            }
        }
        Section {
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
    }

    @ViewBuilder
    private var groupedTopHeader: some View {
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
        if let unsent {
            FeedbackThreadRow(
                route: unsent, title: "New feedback", date: nil, isStacked: isStacked, isSelected: true,
                thread: nil, custom: nil, isExpanded: false, showsAreaChip: false,
                open: { open(unsent) }, toggleExpanded: {}
            )
            .unsentRow()
            .transition(.opacity)
        }
        if model.displayedGroupedFeedbackThreads.isEmpty, unsent == nil {
            emptyState
        }
    }

    @ViewBuilder
    private func groupedRow(for thread: FeedbackThread, hideAreaChip: Bool) -> some View {
        let content = FeedbackThreadRow(
            route: .thread(thread.id), title: thread.title,
            date: try? Date(thread.createdAt, strategy: .iso8601),
            isStacked: isStacked, isSelected: selectedThread == thread.id,
            thread: thread, custom: customLabel?(thread),
            isExpanded: model.isExpanded(thread.id),
            showsAreaChip: !hideAreaChip,
            open: { open(.thread(thread.id)) },
            toggleExpanded: {
                withAnimation(ChatMotion.fold) { model.toggleExpanded(thread.id) }
            }
        )
        .tag(thread.id)
        .contextMenu {
            if let archive = rowActions(thread).archive {
                Button("Archive", systemImage: "archivebox") {
                    Task { _ = await archive() }
                }
            }
        }
        .swipeActions(edge: .trailing) {
            if let archive = rowActions(thread).archive {
                Button("Archive", systemImage: "archivebox") {
                    Task { _ = await archive() }
                }
            }
        }
        #if os(iOS)
        content
            .listRowInsets(theme.spacing.rowInsets)
            .listRowBackground(FeedbackRowCard(isSelected: !isStacked && selectedThread == thread.id))
            .listRowSeparator(.hidden)
        #else
        content
        #endif
    }
}

private extension View {
    @ViewBuilder
    func groupedListStyle(theme: ChatTheme) -> some View {
        #if os(iOS)
        listStyle(.plain)
            .scrollContentBackground(.hidden)
            .background(theme.groundPage)
            .environment(\.defaultMinListRowHeight, 24)
        #else
        listStyle(.sidebar)
            .scrollContentBackground(.hidden)
            .background(theme.groundPage)
        #endif
    }
}
