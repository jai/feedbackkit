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
