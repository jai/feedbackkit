@testable import FeedbackKit
import Foundation
import Testing

/// Property-style tests verifying invariants across deterministic randomized snapshots and multi-step transitions:
/// selection is always `nil` or a live member of the list, regular non-empty lists never blank out, empty detail
/// never collapses the sidebar, compact never auto-selects, and folding never traps an automatic selection.
@MainActor
struct FeedbackSelectionPropertyTests {
    @Test func selectionIsAlwaysNilOrListMemberAcrossRandomizedTransitionSequences() {
        var rng = SeededGenerator(seed: 0x5EED_F33D_BAC0_1234)
        for _ in 0..<300 {
            verifyScenario(using: &rng)
        }
    }

    private func verifyScenario(using rng: inout SeededGenerator) {
        let pool = ["a", "b", "c", "d", "e"]
        let list = makeRandomSnapshot(pool: pool, rng: &rng)
        let savedCandidates: [String?] = [nil, "missing", "coord"] + pool.map { Optional($0) }
        let savedID = savedCandidates[rng.int(in: 0...(savedCandidates.count - 1))]
        let presentation: FeedbackSelectionPolicy.SplitPresentation = rng.bool() ? .beside : .overlay
        var sizeClass: FeedbackSelectionPolicy.LayoutClass = rng.bool() ? .regular : .compact
        var state = FeedbackSelectionPolicy.State.initial

        for _ in 0..<8 {
            let action = nextAction(sizeClass: &sizeClass, firstUserID: list.displayedVisibleUserIDs.first ?? list.displayedNeedsYouIDs.first, rng: &rng)
            let wasAutomatic = state.origin != .user
            let output = FeedbackSelectionPolicy.reduce(
                state: state,
                context: .init(sizeClass: sizeClass, presentation: presentation, savedID: savedID, list: list),
                action: action
            )
            assertInvariants(
                previous: state,
                output: output,
                action: action,
                sizeClass: sizeClass,
                list: list,
                wasAutomatic: wasAutomatic
            )
            state = output.state
        }
    }

    private func makeRandomSnapshot(
        pool: [String],
        rng: inout SeededGenerator
    ) -> FeedbackSelectionPolicy.ListSnapshot {
        let userIDs = Array(pool.prefix(rng.int(in: 0...pool.count)))
        let needsYou = userIDs.filter { _ in rng.bool() }
        let needsYouSet = Set(needsYou)
        let remaining = userIDs.filter { !needsYouSet.contains($0) }
        let hasCoord = rng.bool()
        let isIssue = rng.bool()
        return FeedbackSelectionPolicy.ListSnapshot(
            displayedNeedsYouIDs: isIssue ? [] : needsYou,
            displayedVisibleUserIDs: isIssue ? userIDs : remaining,
            allUserThreadIDs: Set(userIDs),
            coordinatorThreadID: hasCoord ? "coord" : nil,
            isIssueMode: isIssue,
            hasActiveSearch: false,
            hasLoadedList: true
        )
    }

    private func nextAction(
        sizeClass: inout FeedbackSelectionPolicy.LayoutClass,
        firstUserID: String?,
        rng: inout SeededGenerator
    ) -> FeedbackSelectionPolicy.Action {
        switch rng.int(in: 0...5) {
        case 0:
            return .reconcile
        case 1:
            let next: FeedbackSelectionPolicy.LayoutClass = sizeClass == .regular ? .compact : .regular
            let action = FeedbackSelectionPolicy.Action.sizeClassChanged(from: sizeClass, target: next)
            sizeClass = next
            return action
        case 2:
            return firstUserID.map { .userSelect(.thread($0)) } ?? .reconcile
        case 3:
            return .presentationChanged
        case 4:
            return sizeClass == .compact ? .compactPopToList : .userSetColumnVisibility(rng.bool() ? .all : .detailOnly)
        default:
            return .reconcile
        }
    }

    private func assertInvariants(
        previous: FeedbackSelectionPolicy.State,
        output: FeedbackSelectionPolicy.Output,
        action: FeedbackSelectionPolicy.Action,
        sizeClass: FeedbackSelectionPolicy.LayoutClass,
        list: FeedbackSelectionPolicy.ListSnapshot,
        wasAutomatic: Bool
    ) {
        if let selected = output.state.selection {
            #expect(FeedbackSelectionPolicy.isListMember(selected, in: list))
        }
        let isReconcileOrResize: Bool = switch action {
        case .reconcile, .sizeClassChanged: true
        default: false
        }
        if sizeClass == .regular, !list.isEmpty, isReconcileOrResize {
            #expect(output.state.selection != nil)
        }
        if output.state.selection == nil, isReconcileOrResize {
            #expect(output.state.columnVisibility == .all)
        }
        if sizeClass == .compact, action == .reconcile, previous.selection == nil {
            #expect(output.state.selection == nil)
        }
        if case .sizeClassChanged(.regular, .compact) = action, wasAutomatic {
            #expect(output.state.selection == nil)
        }
    }
}

private struct SeededGenerator {
    private var state: UInt64

    init(seed: UInt64) { state = seed }

    mutating func next() -> UInt64 {
        state = state &* 6_364_136_223_846_793_005 &+ 1_442_695_040_888_963_407
        return state
    }

    mutating func bool() -> Bool { next() & 1 == 1 }

    mutating func int(in range: ClosedRange<Int>) -> Int {
        let span = UInt64(range.upperBound - range.lowerBound + 1)
        return range.lowerBound + Int(next() % span)
    }
}
