@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Table-driven unit tests for `FeedbackSelectionPolicy` restoration, fallback, compact landing, fold/unfold
/// transitions, per-app scoping, and composition with list presentation pinning, Area collapse, and scoped search.
@MainActor
struct FeedbackSelectionPolicyTests {
    struct RestoreCase: Sendable, CustomTestStringConvertible {
        let testDescription: String
        let savedID: String?
        let list: FeedbackSelectionPolicy.ListSnapshot
        let expected: FeedbackRoute?
    }

    @Test(arguments: [
        RestoreCase(
            testDescription: "saved user chat ID present restores saved chat over Needs you",
            savedID: "t2",
            list: .init(
                displayedNeedsYouIDs: ["t1"],
                displayedVisibleUserIDs: ["t2", "t3"],
                allUserThreadIDs: ["t1", "t2", "t3"],
                coordinatorThreadID: "coord"
            ),
            expected: .thread("t2")
        ),
        RestoreCase(
            testDescription: "saved Coordinator thread ID present restores Coordinator",
            savedID: "coord",
            list: .init(
                displayedNeedsYouIDs: ["t1"],
                displayedVisibleUserIDs: ["t2"],
                allUserThreadIDs: ["t1", "t2"],
                coordinatorThreadID: "coord"
            ),
            expected: .coordinator
        ),
        RestoreCase(
            testDescription: "saved ID missing falls back to the most recent chat, not the top Needs you",
            savedID: "gone",
            list: .init(
                displayedNeedsYouIDs: ["ny1", "ny2"],
                displayedVisibleUserIDs: ["t1", "t2"],
                allUserThreadIDs: ["ny1", "ny2", "t1", "t2"],
                coordinatorThreadID: "coord",
                mostRecentID: "t2"
            ),
            expected: .thread("t2")
        ),
        RestoreCase(
            testDescription: "saved ID missing without Needs you falls back to top visible chat",
            savedID: "gone",
            list: .init(
                displayedNeedsYouIDs: [],
                displayedVisibleUserIDs: ["t1", "t2"],
                allUserThreadIDs: ["t1", "t2"],
                coordinatorThreadID: "coord"
            ),
            expected: .thread("t1")
        ),
        RestoreCase(
            testDescription: "nothing saved selects the most recent chat, not the top Needs you",
            savedID: nil,
            list: .init(
                displayedNeedsYouIDs: ["ny1"],
                displayedVisibleUserIDs: ["t1", "t2"],
                allUserThreadIDs: ["ny1", "t1", "t2"],
                coordinatorThreadID: nil,
                mostRecentID: "t1"
            ),
            expected: .thread("t1")
        ),
        RestoreCase(
            testDescription: "nothing saved with no user chats selects Coordinator when present",
            savedID: nil,
            list: .init(
                displayedNeedsYouIDs: [],
                displayedVisibleUserIDs: [],
                allUserThreadIDs: [],
                coordinatorThreadID: "coord"
            ),
            expected: .coordinator
        ),
        RestoreCase(
            testDescription: "issue mode with no user chats never selects Coordinator",
            savedID: "coord",
            list: .init(
                displayedNeedsYouIDs: [],
                displayedVisibleUserIDs: [],
                allUserThreadIDs: [],
                coordinatorThreadID: "coord",
                isIssueMode: true
            ),
            expected: nil
        ),
        RestoreCase(
            testDescription: "empty list yields nil empty state",
            savedID: nil,
            list: .init(
                displayedNeedsYouIDs: [],
                displayedVisibleUserIDs: [],
                allUserThreadIDs: [],
                coordinatorThreadID: nil
            ),
            expected: nil
        ),
        RestoreCase(
            testDescription: "saved ID missing on empty list yields nil empty state",
            savedID: "stale",
            list: .init(
                displayedNeedsYouIDs: [],
                displayedVisibleUserIDs: [],
                allUserThreadIDs: [],
                coordinatorThreadID: nil
            ),
            expected: nil
        ),
    ])
    func regularInitialReconcileRestoresOrFallsBackAndKeepsSidebarVisible(testCase: RestoreCase) {
        for presentation: FeedbackSelectionPolicy.SplitPresentation in [.beside, .overlay] {
            let output = FeedbackSelectionPolicy.reduce(
                state: .initial,
                context: .init(
                    sizeClass: .regular,
                    presentation: presentation,
                    savedID: testCase.savedID,
                    list: testCase.list
                ),
                action: .reconcile
            )
            #expect(output.state.selection == testCase.expected)
            #expect(output.state.columnVisibility == .all)
            #expect(output.shouldEnsureSidebarVisible)
            #expect(!output.shouldDismissOverlay)
            #expect(output.state.origin == (testCase.expected == nil ? .none : .automatic))
        }
    }

    @Test func compactNeverAutoSelectsAndPopReturnsToListWithoutErasingSavedID() {
        let list = FeedbackSelectionPolicy.ListSnapshot(
            displayedNeedsYouIDs: ["ny1"],
            displayedVisibleUserIDs: ["t1", "t2"],
            allUserThreadIDs: ["ny1", "t1", "t2"],
            coordinatorThreadID: "coord"
        )
        for saved in [nil, "t2", "ny1", "coord"] {
            let output = FeedbackSelectionPolicy.reduce(
                state: .initial,
                context: .init(sizeClass: .compact, presentation: .beside, savedID: saved, list: list),
                action: .reconcile
            )
            #expect(output.state.selection == nil)
            #expect(output.state.origin == .none)
            #expect(output.persistChatID == nil)
        }

        let selected = FeedbackSelectionPolicy.reduce(
            state: .initial,
            context: .init(sizeClass: .compact, presentation: .beside, savedID: nil, list: list),
            action: .userSelect(.thread("t2"))
        )
        #expect(selected.state.selection == .thread("t2"))
        #expect(selected.persistChatID == "t2")

        let popped = FeedbackSelectionPolicy.reduce(
            state: selected.state,
            context: .init(sizeClass: .compact, presentation: .beside, savedID: "t2", list: list),
            action: .compactPopToList
        )
        #expect(popped.state.selection == nil)
        #expect(popped.persistChatID == nil)
    }
}

/// Table-driven tests for fold/unfold size-class transitions and overlay split presentation choreography.
@MainActor
struct FeedbackSelectionTransitionTests {
    struct TransitionCase: Sendable, CustomTestStringConvertible {
        let testDescription: String
        let from: FeedbackSelectionPolicy.LayoutClass
        let target: FeedbackSelectionPolicy.LayoutClass
        let presentation: FeedbackSelectionPolicy.SplitPresentation
        let initial: FeedbackSelectionPolicy.State
        let savedID: String?
        let expectedSelection: FeedbackRoute?
        let expectedOrigin: FeedbackSelectionPolicy.SelectionOrigin
        let expectedVisibility: FeedbackSelectionPolicy.ColumnVisibility
    }

    @Test(arguments: [
        TransitionCase(
            testDescription: "unfold from compact list with saved ID restores saved chat with sidebar visible",
            from: .compact,
            target: .regular,
            presentation: .overlay,
            initial: .initial,
            savedID: "t2",
            expectedSelection: .thread("t2"),
            expectedOrigin: .automatic,
            expectedVisibility: .all
        ),
        TransitionCase(
            testDescription: "unfold from compact list with no saved ID selects the most recent chat with sidebar visible",
            from: .compact,
            target: .regular,
            presentation: .beside,
            initial: .initial,
            savedID: nil,
            expectedSelection: .thread("t1"),
            expectedOrigin: .automatic,
            expectedVisibility: .all
        ),
        TransitionCase(
            testDescription: "unfold with user-opened chat keeps it side-by-side in beside presentation",
            from: .compact,
            target: .regular,
            presentation: .beside,
            initial: .init(selection: .thread("t2"), origin: .user, columnVisibility: .all, autoCollapsedOverlay: false),
            savedID: "t2",
            expectedSelection: .thread("t2"),
            expectedOrigin: .user,
            expectedVisibility: .all
        ),
        TransitionCase(
            testDescription: "unfold with user-opened chat keeps it unobstructed in overlay presentation",
            from: .compact,
            target: .regular,
            presentation: .overlay,
            initial: .init(selection: .thread("t2"), origin: .user, columnVisibility: .all, autoCollapsedOverlay: false),
            savedID: "t2",
            expectedSelection: .thread("t2"),
            expectedOrigin: .user,
            expectedVisibility: .detailOnly
        ),
        TransitionCase(
            testDescription: "fold with automatic selection clears to list so user is never trapped",
            from: .regular,
            target: .compact,
            presentation: .overlay,
            initial: .init(selection: .thread("ny1"), origin: .automatic, columnVisibility: .all, autoCollapsedOverlay: false),
            savedID: "ny1",
            expectedSelection: nil,
            expectedOrigin: .none,
            expectedVisibility: .all
        ),
        TransitionCase(
            testDescription: "fold with user-opened chat preserves active chat",
            from: .regular,
            target: .compact,
            presentation: .beside,
            initial: .init(selection: .thread("t2"), origin: .user, columnVisibility: .all, autoCollapsedOverlay: false),
            savedID: "t2",
            expectedSelection: .thread("t2"),
            expectedOrigin: .user,
            expectedVisibility: .all
        ),
    ])
    func foldAndUnfoldTransitionsFollowPlatformConvention(testCase: TransitionCase) {
        let list = FeedbackSelectionPolicy.ListSnapshot(
            displayedNeedsYouIDs: ["ny1"],
            displayedVisibleUserIDs: ["t1", "t2"],
            allUserThreadIDs: ["ny1", "t1", "t2"],
            coordinatorThreadID: "coord",
            mostRecentID: "t1"
        )
        let output = FeedbackSelectionPolicy.reduce(
            state: testCase.initial,
            context: .init(
                sizeClass: testCase.target,
                presentation: testCase.presentation,
                savedID: testCase.savedID,
                list: list
            ),
            action: .sizeClassChanged(from: testCase.from, target: testCase.target)
        )
        #expect(output.state.selection == testCase.expectedSelection)
        #expect(output.state.origin == testCase.expectedOrigin)
        #expect(output.state.columnVisibility == testCase.expectedVisibility)
    }

    @Test func overlayDismissesOnlyOnExplicitUserActionAndRestoresWhenWidenedToBeside() {
        let list = FeedbackSelectionPolicy.ListSnapshot(
            displayedNeedsYouIDs: [],
            displayedVisibleUserIDs: ["t1", "t2"],
            allUserThreadIDs: ["t1", "t2"],
            coordinatorThreadID: nil
        )
        let selected = FeedbackSelectionPolicy.reduce(
            state: .initial,
            context: .init(sizeClass: .regular, presentation: .overlay, savedID: nil, list: list),
            action: .userSelect(.thread("t2"))
        )
        #expect(selected.state.selection == .thread("t2"))
        #expect(selected.state.columnVisibility == .detailOnly)
        #expect(selected.state.autoCollapsedOverlay)
        #expect(selected.shouldDismissOverlay)
        #expect(selected.persistChatID == "t2")

        let widened = FeedbackSelectionPolicy.reduce(
            state: selected.state,
            context: .init(sizeClass: .regular, presentation: .beside, savedID: "t2", list: list),
            action: .presentationChanged
        )
        #expect(widened.state.columnVisibility == .all)
        #expect(!widened.state.autoCollapsedOverlay)
        #expect(widened.shouldEnsureSidebarVisible)
    }
}
