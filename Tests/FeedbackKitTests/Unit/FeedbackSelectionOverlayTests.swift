@testable import FeedbackKit
import Foundation
import Testing

/// Table-driven unit tests verifying every overlay-vs-beside row in `FeedbackSelectionPolicy`:
/// - Initial regular-width entry keeps the sidebar visible (`.all`) even in overlay mode while restoring/auto-selecting.
/// - Explicit user actions (New conversation, picking another chat, tapping the already-selected chat, picking
///   Coordinator, or opening a push/link chat) dismiss the sidebar (`.detailOnly`) ONLY when presented as an overlay.
/// - Side-by-side layouts keep the sidebar visible (`.all`) for every action.
/// - Widening from overlay to beside restores an auto-collapsed sidebar; manual hides are preserved.
struct FeedbackSelectionOverlayTests {
    struct OverlayRowCase: Sendable, CustomTestStringConvertible {
        let testDescription: String
        let presentation: FeedbackSelectionPolicy.SplitPresentation
        let initial: FeedbackSelectionPolicy.State
        let action: FeedbackSelectionPolicy.Action
        let expectedSelection: FeedbackRoute?
        let expectedOrigin: FeedbackSelectionPolicy.SelectionOrigin
        let expectedVisibility: FeedbackSelectionPolicy.ColumnVisibility
        let expectedDismissOverlay: Bool
        let expectedAutoCollapsed: Bool
        let expectedPersistID: String?
    }

    private static let sampleNewRoute = FeedbackRoute.new(UUID(uuidString: "00000000-0000-0000-0000-000000000042")!)

    private static let sampleList = FeedbackSelectionPolicy.ListSnapshot(
        displayedNeedsYouIDs: ["ny1"],
        displayedVisibleUserIDs: ["t1", "t2"],
        allUserThreadIDs: ["ny1", "t1", "t2"],
        coordinatorThreadID: "coord"
    )

    private static let initialAutoSelected = FeedbackSelectionPolicy.State(
        selection: .thread("ny1"),
        origin: .automatic,
        columnVisibility: .all,
        autoCollapsedOverlay: false
    )

    @Test(arguments: [
        OverlayRowCase(
            testDescription: "overlay initial reconcile keeps sidebar visible while auto-selecting top Needs you",
            presentation: .overlay,
            initial: .initial,
            action: .reconcile,
            expectedSelection: .thread("ny1"),
            expectedOrigin: .automatic,
            expectedVisibility: .all,
            expectedDismissOverlay: false,
            expectedAutoCollapsed: false,
            expectedPersistID: nil
        ),
        OverlayRowCase(
            testDescription: "beside initial reconcile keeps sidebar visible while auto-selecting top Needs you",
            presentation: .beside,
            initial: .initial,
            action: .reconcile,
            expectedSelection: .thread("ny1"),
            expectedOrigin: .automatic,
            expectedVisibility: .all,
            expectedDismissOverlay: false,
            expectedAutoCollapsed: false,
            expectedPersistID: nil
        ),
        OverlayRowCase(
            testDescription: "overlay userCompose dismisses sidebar so compose view and keyboard are unobstructed",
            presentation: .overlay,
            initial: initialAutoSelected,
            action: .userCompose(sampleNewRoute),
            expectedSelection: sampleNewRoute,
            expectedOrigin: .user,
            expectedVisibility: .detailOnly,
            expectedDismissOverlay: true,
            expectedAutoCollapsed: true,
            expectedPersistID: nil
        ),
        OverlayRowCase(
            testDescription: "beside userCompose keeps sidebar visible beside compose view",
            presentation: .beside,
            initial: initialAutoSelected,
            action: .userCompose(sampleNewRoute),
            expectedSelection: sampleNewRoute,
            expectedOrigin: .user,
            expectedVisibility: .all,
            expectedDismissOverlay: false,
            expectedAutoCollapsed: false,
            expectedPersistID: nil
        ),
        OverlayRowCase(
            testDescription: "overlay userSelect different chat dismisses sidebar and persists selection",
            presentation: .overlay,
            initial: initialAutoSelected,
            action: .userSelect(.thread("t2")),
            expectedSelection: .thread("t2"),
            expectedOrigin: .user,
            expectedVisibility: .detailOnly,
            expectedDismissOverlay: true,
            expectedAutoCollapsed: true,
            expectedPersistID: "t2"
        ),
        OverlayRowCase(
            testDescription: "overlay userSelect already-selected chat dismisses sidebar to reveal conversation",
            presentation: .overlay,
            initial: initialAutoSelected,
            action: .userSelect(.thread("ny1")),
            expectedSelection: .thread("ny1"),
            expectedOrigin: .user,
            expectedVisibility: .detailOnly,
            expectedDismissOverlay: true,
            expectedAutoCollapsed: true,
            expectedPersistID: "ny1"
        ),
        OverlayRowCase(
            testDescription: "beside userSelect keeps sidebar visible and persists selection",
            presentation: .beside,
            initial: initialAutoSelected,
            action: .userSelect(.thread("t2")),
            expectedSelection: .thread("t2"),
            expectedOrigin: .user,
            expectedVisibility: .all,
            expectedDismissOverlay: false,
            expectedAutoCollapsed: false,
            expectedPersistID: "t2"
        ),
        OverlayRowCase(
            testDescription: "overlay userSelect Coordinator dismisses sidebar and persists coordinator thread ID",
            presentation: .overlay,
            initial: initialAutoSelected,
            action: .userSelect(.coordinator),
            expectedSelection: .coordinator,
            expectedOrigin: .user,
            expectedVisibility: .detailOnly,
            expectedDismissOverlay: true,
            expectedAutoCollapsed: true,
            expectedPersistID: "coord"
        ),
        OverlayRowCase(
            testDescription: "beside userSelect Coordinator keeps sidebar visible",
            presentation: .beside,
            initial: initialAutoSelected,
            action: .userSelect(.coordinator),
            expectedSelection: .coordinator,
            expectedOrigin: .user,
            expectedVisibility: .all,
            expectedDismissOverlay: false,
            expectedAutoCollapsed: false,
            expectedPersistID: "coord"
        ),
        OverlayRowCase(
            testDescription: "overlay openRequest dismisses sidebar to reveal target conversation",
            presentation: .overlay,
            initial: initialAutoSelected,
            action: .openRequest(.thread("t1")),
            expectedSelection: .thread("t1"),
            expectedOrigin: .user,
            expectedVisibility: .detailOnly,
            expectedDismissOverlay: true,
            expectedAutoCollapsed: true,
            expectedPersistID: "t1"
        ),
        OverlayRowCase(
            testDescription: "beside openRequest keeps sidebar visible",
            presentation: .beside,
            initial: initialAutoSelected,
            action: .openRequest(.thread("t1")),
            expectedSelection: .thread("t1"),
            expectedOrigin: .user,
            expectedVisibility: .all,
            expectedDismissOverlay: false,
            expectedAutoCollapsed: false,
            expectedPersistID: "t1"
        ),
    ])
    func overlayVsBesideStateTableRows(row: OverlayRowCase) {
        let output = FeedbackSelectionPolicy.reduce(
            state: row.initial,
            context: .init(
                sizeClass: .regular,
                presentation: row.presentation,
                savedID: nil,
                list: Self.sampleList
            ),
            action: row.action
        )
        #expect(output.state.selection == row.expectedSelection)
        #expect(output.state.origin == row.expectedOrigin)
        #expect(output.state.columnVisibility == row.expectedVisibility)
        #expect(output.shouldDismissOverlay == row.expectedDismissOverlay)
        #expect(output.state.autoCollapsedOverlay == row.expectedAutoCollapsed)
        #expect(output.persistChatID == row.expectedPersistID)
    }

    @Test func manualSidebarHideIsPreservedWhenWidenedToBeside() {
        let manualHide = FeedbackSelectionPolicy.reduce(
            state: Self.initialAutoSelected,
            context: .init(sizeClass: .regular, presentation: .overlay, savedID: nil, list: Self.sampleList),
            action: .userSetColumnVisibility(.detailOnly)
        )
        #expect(manualHide.state.columnVisibility == .detailOnly)
        #expect(!manualHide.state.autoCollapsedOverlay)

        let widened = FeedbackSelectionPolicy.reduce(
            state: manualHide.state,
            context: .init(sizeClass: .regular, presentation: .beside, savedID: nil, list: Self.sampleList),
            action: .presentationChanged
        )
        #expect(widened.state.columnVisibility == .detailOnly)
        #expect(!widened.shouldEnsureSidebarVisible)
    }

    @Test func layoutWidthDeterminesOverlayVsBesideIndependentlyOfDeviceIdiom() {
        // Narrow regular-width containers (unfolded foldable portrait, compact tablet portrait) present as overlay.
        #expect(FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .unknown, containerWidth: 552))
        #expect(FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .unknown, containerWidth: 744))
        #expect(FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .unknown, containerWidth: 814))
        // Wide regular-width containers (side-by-side tablet / desktop) keep columns side-by-side.
        #expect(!FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .unknown, containerWidth: 815))
        #expect(!FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .unknown, containerWidth: 834))
        #expect(!FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .unknown, containerWidth: 1180))
        // Live UIKit presentation mode always takes precedence over width heuristics.
        #expect(FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .overlay, containerWidth: 1200))
        #expect(!FeedbackSplitMetrics.shouldDismissSidebarOnSelection(mode: .beside, containerWidth: 600))
    }
}
