import AgentChatKit
import SwiftUI

extension FeedbackListView {
    /// Area-grouped feedback list showing the highlighted "Needs you" top section above collapsible alphabetical
    /// Feature Area sections (`Other` last).
    var groupedThreads: some View {
        styledList {
            Section {
                topListHeader(
                    isEmpty: model.displayedNeedsYouThreads.isEmpty
                        && model.displayedRemainingGroupedFeedbackThreads.isEmpty
                )
            }
            needsYouSection
            ForEach(model.displayedRemainingGroupedFeedbackThreads) { group in
                let isCollapsed = model.isAreaEffectivelyCollapsed(group.id)
                Section {
                    FeedbackAreaSectionHeader(
                        group: group,
                        isCollapsed: isCollapsed,
                        toggle: {
                            withAnimation(ChatMotion.fold) {
                                model.toggleAreaCollapsed(group.id)
                            }
                        }
                    )
                    .padding(.horizontal, groupedSectionHeaderInset)
                    .padding(.top, ChatSpace.xs)
                    .padding(.bottom, 4)
                    .listRowInsets(EdgeInsets())
                    .onPage()
                    if !isCollapsed {
                        ForEach(group.threads) { thread in
                            feedbackListRow(for: thread, hideAreaChip: true, waitingPosition: nil)
                        }
                    }
                }
            }
            listFooterSection
        }
    }

    private var groupedSectionHeaderInset: CGFloat {
        #if os(macOS)
        ChatSpace.md
        #else
        cardHorizontalInset
        #endif
    }

    @ViewBuilder var deleteConfirmationButtons: some View {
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

    @ViewBuilder var pendingOrderPill: some View {
        if model.hasPendingListOrderChanges {
            FeedbackPendingOrderPill(label: model.pendingListUpdateLabel) {
                withAnimation(ChatMotion.fold) {
                    model.applyPendingListOrder()
                }
            }
        }
    }
}

extension View {
    @ViewBuilder
    func feedbackListStyle(theme: ChatTheme) -> some View {
        #if os(iOS)
        listStyle(.plain)
            .scrollContentBackground(.hidden)
            .background(theme.groundPage)
            .listSectionSeparator(.hidden)
            .listRowSeparator(.hidden)
            .environment(\.defaultMinListRowHeight, 20)
        #else
        listStyle(.plain)
            .scrollContentBackground(.hidden)
            .background(theme.groundPage)
        #endif
    }
}
