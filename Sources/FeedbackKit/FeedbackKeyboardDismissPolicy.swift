import Foundation

/// Platform-independent point in window coordinates used by `FeedbackKeyboardDismissTapGate` so tap-outside
/// keyboard-dismissal gating stays unit-testable without UIKit.
struct FeedbackKeyboardPoint: Equatable, Sendable {
    let x: Double
    let y: Double
}

/// Platform-independent rectangle in window coordinates used by `FeedbackKeyboardDismissTapGate`.
struct FeedbackKeyboardRect: Equatable, Sendable {
    let minX: Double
    let minY: Double
    let width: Double
    let height: Double

    var isEmpty: Bool {
        width <= 0 || height <= 0
    }

    var maxX: Double { minX + width }
    var maxY: Double { minY + height }

    func insetBy(horizontal: Double, vertical: Double) -> Self {
        Self(
            minX: minX + horizontal,
            minY: minY + vertical,
            width: max(0, width - horizontal * 2),
            height: max(0, height - vertical * 2)
        )
    }

    func contains(_ point: FeedbackKeyboardPoint) -> Bool {
        guard !isEmpty else {
            return false
        }
        return point.x >= minX && point.x <= maxX && point.y >= minY && point.y <= maxY
    }
}

/// Pure gating policy for passive, non-swallowing tap-outside keyboard dismissal:
/// - Ignores touches outside the kit view's visible window bounds so host app views are never affected.
/// - Ignores touches when no text input owns first responder.
/// - Ignores touches on interactive controls, selectable list cells, active text-selection chrome, explicitly
///   excluded control bars (such as composers or interactive rows), and the padded frame around the active input.
/// - Ignores long presses and drag gestures, and skips dismissal if focus already transferred to another input.
enum FeedbackKeyboardDismissTapGate {
    /// Maximum touch-down-to-touch-up duration (in seconds) treated as a quick dismiss tap rather than a long press.
    static let defaultMaxTapDuration: Double = 0.35
    /// Maximum finger movement (in points) still treated as a tap rather than a scroll or drag gesture.
    static let defaultMaxTapMovement: Double = 10
    /// Horizontal buffer around the active text input frame covering field padding and borders.
    static let defaultInputSafeHorizontalMargin: Double = 16
    /// Vertical buffer around the active text input frame covering field padding and borders.
    static let defaultInputSafeVerticalMargin: Double = 12

    struct ReceiveInput: Equatable, Sendable {
        let hasActiveTextInput: Bool
        let isTouchInsideHostBounds: Bool
        let isInteractiveTouch: Bool
        let isInExcludedRegion: Bool
        let touchLocation: FeedbackKeyboardPoint?
        let activeInputFrame: FeedbackKeyboardRect?
        var horizontalMargin: Double = FeedbackKeyboardDismissTapGate.defaultInputSafeHorizontalMargin
        var verticalMargin: Double = FeedbackKeyboardDismissTapGate.defaultInputSafeVerticalMargin
    }

    static func shouldReceive(_ input: ReceiveInput) -> Bool {
        guard input.hasActiveTextInput,
              input.isTouchInsideHostBounds,
              !input.isInteractiveTouch,
              !input.isInExcludedRegion
        else {
            return false
        }
        if let touchLocation = input.touchLocation,
           let activeInputFrame = input.activeInputFrame,
           !activeInputFrame.isEmpty {
            let safeZone = activeInputFrame.insetBy(
                horizontal: -input.horizontalMargin,
                vertical: -input.verticalMargin
            )
            if safeZone.contains(touchLocation) {
                return false
            }
        }
        return true
    }

    static func shouldDismissOnEnd(
        pressDuration: Double,
        maxTapDuration: Double = defaultMaxTapDuration,
        movementDistance: Double = 0,
        maxTapMovement: Double = defaultMaxTapMovement,
        isCapturedResponderStillFirstResponder: Bool
    ) -> Bool {
        guard isCapturedResponderStillFirstResponder else {
            return false
        }
        return pressDuration >= 0
            && pressDuration <= maxTapDuration
            && movementDistance >= 0
            && movementDistance <= maxTapMovement
    }
}
