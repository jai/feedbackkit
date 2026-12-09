@testable import FeedbackKit
import Testing

/// Verifies the pure tap-outside keyboard-dismissal gating rules: host bounds isolation, active-input safe zone,
/// interactive control/cell/exclusion preservation, long-press/drag filtering, and focus-transfer safety.
struct FeedbackKeyboardDismissPolicyTests {
    private let inputFrame = FeedbackKeyboardRect(minX: 20, minY: 60, width: 320, height: 36)

    @Test func ignoresTouchesOutsideHostBoundsOrWithoutActiveInput() {
        #expect(!FeedbackKeyboardDismissTapGate.shouldReceive(.init(
            hasActiveTextInput: false,
            isTouchInsideHostBounds: true,
            isInteractiveTouch: false,
            isInExcludedRegion: false,
            touchLocation: FeedbackKeyboardPoint(x: 180, y: 300),
            activeInputFrame: inputFrame
        )))

        #expect(!FeedbackKeyboardDismissTapGate.shouldReceive(.init(
            hasActiveTextInput: true,
            isTouchInsideHostBounds: false,
            isInteractiveTouch: false,
            isInExcludedRegion: false,
            touchLocation: FeedbackKeyboardPoint(x: 180, y: 300),
            activeInputFrame: inputFrame
        )))
    }

    @Test func excludesInteractiveControlsSelectableCellsExcludedRegionsAndActiveInputSafeZone() {
        let nonInputPoint = FeedbackKeyboardPoint(x: 180, y: 300)

        #expect(!FeedbackKeyboardDismissTapGate.shouldReceive(.init(
            hasActiveTextInput: true,
            isTouchInsideHostBounds: true,
            isInteractiveTouch: true,
            isInExcludedRegion: false,
            touchLocation: nonInputPoint,
            activeInputFrame: inputFrame
        )))

        #expect(!FeedbackKeyboardDismissTapGate.shouldReceive(.init(
            hasActiveTextInput: true,
            isTouchInsideHostBounds: true,
            isInteractiveTouch: false,
            isInExcludedRegion: true,
            touchLocation: nonInputPoint,
            activeInputFrame: inputFrame
        )))

        // Inside the padded input margin (horizontal +/-16, vertical +/-12 around y: 60...96 -> 48...108).
        let nearInputPoint = FeedbackKeyboardPoint(x: 10, y: 104)
        #expect(!FeedbackKeyboardDismissTapGate.shouldReceive(.init(
            hasActiveTextInput: true,
            isTouchInsideHostBounds: true,
            isInteractiveTouch: false,
            isInExcludedRegion: false,
            touchLocation: nearInputPoint,
            activeInputFrame: inputFrame
        )))

        // Clearly outside the input safe zone, inside host bounds, and non-interactive -> dismiss allowed.
        #expect(FeedbackKeyboardDismissTapGate.shouldReceive(.init(
            hasActiveTextInput: true,
            isTouchInsideHostBounds: true,
            isInteractiveTouch: false,
            isInExcludedRegion: false,
            touchLocation: nonInputPoint,
            activeInputFrame: inputFrame
        )))
    }

    @Test func ignoresLongPressesDragsAndFocusTransfersOnTouchEnd() {
        #expect(FeedbackKeyboardDismissTapGate.shouldDismissOnEnd(
            pressDuration: 0.12,
            movementDistance: 2,
            isCapturedResponderStillFirstResponder: true
        ))

        // Long press (> 0.35s) preserves context menus and text selection.
        #expect(!FeedbackKeyboardDismissTapGate.shouldDismissOnEnd(
            pressDuration: 0.45,
            movementDistance: 1,
            isCapturedResponderStillFirstResponder: true
        ))

        // Drag (> 10pt) defers to interactive scroll dismissal.
        #expect(!FeedbackKeyboardDismissTapGate.shouldDismissOnEnd(
            pressDuration: 0.10,
            movementDistance: 14,
            isCapturedResponderStillFirstResponder: true
        ))

        // Focus already transferred to another field -> never dismiss the newly focused input.
        #expect(!FeedbackKeyboardDismissTapGate.shouldDismissOnEnd(
            pressDuration: 0.08,
            movementDistance: 0,
            isCapturedResponderStillFirstResponder: false
        ))
    }

    @Test func rectContainsRespectsEmptyAndInsetBounds() {
        let empty = FeedbackKeyboardRect(minX: 0, minY: 0, width: 0, height: 20)
        #expect(empty.isEmpty)
        #expect(!empty.contains(FeedbackKeyboardPoint(x: 0, y: 10)))

        let expanded = inputFrame.insetBy(horizontal: -16, vertical: -12)
        #expect(expanded.minX == 4)
        #expect(expanded.minY == 48)
        #expect(expanded.maxX == 356)
        #expect(expanded.maxY == 108)
        #expect(expanded.contains(FeedbackKeyboardPoint(x: 4, y: 48)))
        #expect(!expanded.contains(FeedbackKeyboardPoint(x: 3, y: 48)))
    }
}
