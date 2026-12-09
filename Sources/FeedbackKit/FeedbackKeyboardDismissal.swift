import SwiftUI
#if os(iOS)
import UIKit
#endif

extension View {
    /// Sanctioned keyboard-dismissal modifier for scrollable FeedbackKit containers that can host text input.
    ///
    /// On iOS and iPadOS, applies `.scrollDismissesKeyboard(.interactively)` and attaches a passive, non-cancelling,
    /// view-bounded tap-outside recognizer that detaches automatically on disappear and never swallows first taps on
    /// rows, buttons, links, controls, or active text-selection chrome. On macOS, returns the view unchanged.
    func feedbackKeyboardDismissal() -> some View {
        modifier(FeedbackKeyboardDismissalModifier())
    }

    /// Marks an interactive region (such as a composer bar or tappable list row) so touches inside its window frame
    /// never trigger tap-outside keyboard dismissal. Does not alter SwiftUI hit-testing or accessibility.
    func feedbackKeyboardDismissExcluded() -> some View {
        #if os(iOS)
        background { FeedbackKeyboardDismissExclusionMarker() }
        #else
        self
        #endif
    }
}

private struct FeedbackKeyboardDismissalModifier: ViewModifier {
    #if os(iOS)
    @State private var isVisible = false
    #endif

    func body(content: Content) -> some View {
        #if os(iOS)
        content
            .scrollDismissesKeyboard(.interactively)
            .background {
                FeedbackKeyboardDismissTapInstaller(isActive: isVisible)
            }
            .onAppear { isVisible = true }
            .onDisappear { isVisible = false }
        #else
        content
        #endif
    }
}

#if os(iOS)
enum FeedbackKeyboard {
    @MainActor
    static func dismiss(in window: UIWindow?) {
        let targetWindow = window ?? activeKeyWindow()
        if let active = activeTextInput(in: targetWindow) {
            active.resignFirstResponder()
        }
        targetWindow?.endEditing(true)
        UIApplication.shared.sendAction(
            #selector(UIResponder.resignFirstResponder),
            to: nil,
            from: nil,
            for: nil
        )
    }

    @MainActor
    static func activeTextInput(in window: UIWindow?) -> UIView? {
        guard let window else { return nil }
        return findFirstResponderTextInput(in: window)
    }

    @MainActor
    private static func activeKeyWindow() -> UIWindow? {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        let scene = scenes.first { $0.activationState == .foregroundActive } ?? scenes.first
        return scene?.windows.first(where: \.isKeyWindow) ?? scene?.windows.first
    }

    @MainActor
    private static func findFirstResponderTextInput(in view: UIView) -> UIView? {
        if view.isFirstResponder, isTextInput(view) { return view }
        for subview in view.subviews {
            if let found = findFirstResponderTextInput(in: subview) { return found }
        }
        return nil
    }

    @MainActor
    private static func isTextInput(_ view: UIView) -> Bool {
        view is UITextInput || view is UITextField || view is UITextView
    }
}

/// Installs a passive, non-cancelling recognizer on the enclosing `UIWindow` while this view is visible and attached.
/// Detaches automatically on disappear, window removal, or dismantle, and ignores every touch outside this view's
/// visible window rect so host app views outside FeedbackKit are never affected.
struct FeedbackKeyboardDismissTapInstaller: UIViewRepresentable {
    let isActive: Bool

    func makeCoordinator() -> Coordinator { Coordinator(isActive: isActive) }

    func makeUIView(context: Context) -> MarkerView {
        let marker = MarkerView()
        let coordinator = context.coordinator
        marker.onWindowChange = { [weak coordinator] view, nextWindow in
            coordinator?.updateAttachment(for: view, targetWindow: nextWindow)
        }
        return marker
    }

    func updateUIView(_ marker: MarkerView, context: Context) {
        context.coordinator.isActive = isActive
        context.coordinator.updateAttachment(for: marker, targetWindow: marker.window)
    }

    static func dismantleUIView(_ marker: MarkerView, coordinator: Coordinator) {
        marker.onWindowChange = nil
        coordinator.detach()
    }

    final class MarkerView: UIView {
        var onWindowChange: ((MarkerView, UIWindow?) -> Void)?

        override init(frame: CGRect) {
            super.init(frame: frame)
            isUserInteractionEnabled = false
            backgroundColor = .clear
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { nil }

        override func willMove(toWindow newWindow: UIWindow?) {
            super.willMove(toWindow: newWindow)
            if newWindow == nil {
                onWindowChange?(self, nil)
            }
        }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            onWindowChange?(self, window)
        }
    }

    @MainActor
    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        var isActive: Bool
        weak var marker: UIView?
        private weak var attachedWindow: UIWindow?
        private weak var capturedResponder: UIView?

        private lazy var recognizer: PassiveFeedbackKeyboardDismissRecognizer = {
            let gesture = PassiveFeedbackKeyboardDismissRecognizer()
            gesture.delegate = self
            gesture.onTouchEnd = { [weak self] elapsed, movement in
                self?.handleTapEnd(elapsed: elapsed, movement: movement)
            }
            return gesture
        }()

        init(isActive: Bool) {
            self.isActive = isActive
        }

        func updateAttachment(for marker: UIView, targetWindow: UIWindow?) {
            self.marker = marker
            let desiredWindow = isActive ? targetWindow : nil
            guard desiredWindow !== attachedWindow else { return }
            if let oldWindow = attachedWindow {
                oldWindow.removeGestureRecognizer(recognizer)
            }
            attachedWindow = desiredWindow
            if let desiredWindow {
                desiredWindow.addGestureRecognizer(recognizer)
            } else {
                capturedResponder = nil
            }
        }

        func detach() {
            if let oldWindow = attachedWindow {
                oldWindow.removeGestureRecognizer(recognizer)
            }
            attachedWindow = nil
            marker = nil
            capturedResponder = nil
        }

        private func handleTapEnd(elapsed: Double, movement: Double) {
            let captured = capturedResponder
            let window = attachedWindow
            capturedResponder = nil
            let stillFirstResponder = captured?.isFirstResponder == true
            guard FeedbackKeyboardDismissTapGate.shouldDismissOnEnd(
                pressDuration: elapsed,
                movementDistance: movement,
                isCapturedResponderStillFirstResponder: stillFirstResponder
            ) else {
                return
            }
            // Defer resignation to the next MainActor turn so SwiftUI controls complete their touch-up cleanly and
            // skip dismissal if focus already transferred to another input.
            Task { @MainActor [weak captured, weak window] in
                guard captured?.isFirstResponder == true else { return }
                captured?.resignFirstResponder()
                FeedbackKeyboard.dismiss(in: window)
            }
        }

        func gestureRecognizer(
            _ gestureRecognizer: UIGestureRecognizer,
            shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
        ) -> Bool {
            true
        }

        func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
            guard isActive,
                  let marker,
                  let window = marker.window,
                  window === (touch.window ?? touch.view?.window),
                  !FeedbackKeyboardDismissHitTest.isHiddenInHierarchy(marker),
                  !marker.bounds.isEmpty,
                  !FeedbackKeyboardDismissHitTest.isCoveredByPresentedModal(marker)
            else {
                capturedResponder = nil
                return false
            }
            let location = touch.location(in: window)
            let hostRect = marker.convert(marker.bounds, to: window)
            let activeInput = FeedbackKeyboard.activeTextInput(in: window)
            let inputRect = activeInput.map { view -> FeedbackKeyboardRect in
                let rect = view.convert(view.bounds, to: window)
                return FeedbackKeyboardRect(
                    minX: Double(rect.minX), minY: Double(rect.minY),
                    width: Double(rect.width), height: Double(rect.height)
                )
            }
            let allowed = FeedbackKeyboardDismissTapGate.shouldReceive(.init(
                hasActiveTextInput: activeInput != nil,
                isTouchInsideHostBounds: hostRect.contains(location),
                isInteractiveTouch: FeedbackKeyboardDismissHitTest.isInteractiveView(touch.view),
                isInExcludedRegion: FeedbackKeyboardDismissExclusionRegistry.shared.contains(location, in: window),
                touchLocation: FeedbackKeyboardPoint(x: Double(location.x), y: Double(location.y)),
                activeInputFrame: inputRect
            ))
            capturedResponder = allowed ? activeInput : nil
            return allowed
        }
    }
}
#endif
