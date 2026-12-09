#if os(iOS)
import SwiftUI
import UIKit.UIGestureRecognizerSubclass

@MainActor
final class FeedbackKeyboardDismissExclusionRegistry {
    static let shared = FeedbackKeyboardDismissExclusionRegistry()

    private final class WeakBox {
        weak var view: UIView?
        init(_ view: UIView) { self.view = view }
    }

    private var boxes: [WeakBox] = []

    func register(_ view: UIView) {
        prune()
        guard !boxes.contains(where: { $0.view === view }) else { return }
        boxes.append(WeakBox(view))
    }

    func unregister(_ view: UIView) {
        boxes.removeAll { $0.view == nil || $0.view === view }
    }

    func contains(_ windowPoint: CGPoint, in window: UIWindow) -> Bool {
        prune()
        for box in boxes {
            guard let view = box.view,
                  view.window === window,
                  !FeedbackKeyboardDismissHitTest.isHiddenInHierarchy(view),
                  !view.bounds.isEmpty
            else { continue }
            if view.convert(view.bounds, to: window).contains(windowPoint) {
                return true
            }
        }
        return false
    }

    private func prune() {
        boxes.removeAll { $0.view == nil }
    }
}

struct FeedbackKeyboardDismissExclusionMarker: UIViewRepresentable {
    func makeUIView(context: Context) -> ExclusionView { ExclusionView() }
    func updateUIView(_ uiView: ExclusionView, context: Context) { uiView.syncRegistration() }
    static func dismantleUIView(_ uiView: ExclusionView, coordinator: ()) {
        FeedbackKeyboardDismissExclusionRegistry.shared.unregister(uiView)
    }

    final class ExclusionView: UIView {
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
                FeedbackKeyboardDismissExclusionRegistry.shared.unregister(self)
            }
        }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            syncRegistration()
        }

        func syncRegistration() {
            if window != nil {
                FeedbackKeyboardDismissExclusionRegistry.shared.register(self)
            } else {
                FeedbackKeyboardDismissExclusionRegistry.shared.unregister(self)
            }
        }
    }
}

/// Passive, non-cancelling gesture recognizer that tracks single-touch duration and travel distance in window
/// coordinates and always terminates in `.failed` so it never claims or cancels touches from controls, cells, or scrolls.
final class PassiveFeedbackKeyboardDismissRecognizer: UIGestureRecognizer {
    var onTouchEnd: ((Double, Double) -> Void)?
    private var startPoint: CGPoint?
    private var startUptime: TimeInterval = 0
    private var maxDistance: Double = 0

    override init(target: Any?, action: Selector?) {
        super.init(target: target, action: action)
        cancelsTouchesInView = false
        delaysTouchesBegan = false
        delaysTouchesEnded = false
    }

    override func canPrevent(_ preventedGestureRecognizer: UIGestureRecognizer) -> Bool { false }
    override func canBePrevented(by preventingGestureRecognizer: UIGestureRecognizer) -> Bool { false }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesBegan(touches, with: event)
        guard touches.count == 1, let touch = touches.first, let window = view as? UIWindow ?? view?.window else {
            state = .failed
            return
        }
        startPoint = touch.location(in: window)
        startUptime = ProcessInfo.processInfo.systemUptime
        maxDistance = 0
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesMoved(touches, with: event)
        guard let startPoint, let touch = touches.first, let window = view as? UIWindow ?? view?.window else { return }
        let current = touch.location(in: window)
        maxDistance = max(maxDistance, hypot(Double(current.x - startPoint.x), Double(current.y - startPoint.y)))
        if maxDistance > FeedbackKeyboardDismissTapGate.defaultMaxTapMovement {
            state = .failed
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesEnded(touches, with: event)
        if let startPoint, let touch = touches.first, let window = view as? UIWindow ?? view?.window {
            let endPoint = touch.location(in: window)
            maxDistance = max(maxDistance, hypot(Double(endPoint.x - startPoint.x), Double(endPoint.y - startPoint.y)))
            onTouchEnd?(ProcessInfo.processInfo.systemUptime - startUptime, maxDistance)
        }
        state = .failed
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesCancelled(touches, with: event)
        state = .failed
    }

    override func reset() {
        super.reset()
        startPoint = nil
        startUptime = 0
        maxDistance = 0
    }
}

@MainActor
enum FeedbackKeyboardDismissHitTest {
    static func isHiddenInHierarchy(_ view: UIView) -> Bool {
        var current: UIView? = view
        while let node = current {
            if node.isHidden || node.alpha <= 0.01 { return true }
            current = node.superview
        }
        return false
    }

    static func isCoveredByPresentedModal(_ view: UIView) -> Bool {
        var responder: UIResponder? = view
        while let current = responder {
            if let controller = current as? UIViewController,
               let presented = controller.presentedViewController,
               !(presented is UISearchController) {
                return true
            }
            responder = current.next
        }
        return false
    }

    static func isInteractiveView(_ view: UIView?) -> Bool {
        var current = view
        while let node = current {
            if isInteractiveControlOrText(node) || isInteractiveCell(node) || isActiveSelectionChrome(node) {
                return true
            }
            current = node.superview
        }
        return false
    }

    private static func isInteractiveControlOrText(_ node: UIView) -> Bool {
        if let textView = node as? UITextView {
            return textView.isEditable || textView.selectedRange.length > 0
        }
        if node is UIControl || node is UITextField || node is UISearchBar
            || node is UINavigationBar || node is UITabBar || node is UIToolbar {
            return true
        }
        if let textInput = node as? UITextInput {
            let hasSelection = textInput.selectedTextRange.map { !$0.isEmpty } ?? false
            return node.isFirstResponder || hasSelection
        }
        return false
    }

    private static func isInteractiveCell(_ node: UIView) -> Bool {
        if let cell = node as? UICollectionViewCell {
            return isInteractiveCollectionCell(cell)
        }
        if let cell = node as? UITableViewCell {
            return cell.isHighlighted || cell.isSelected || cell.selectionStyle != .none
        }
        return false
    }

    private static func isInteractiveCollectionCell(_ cell: UICollectionViewCell) -> Bool {
        if cell.isHighlighted || cell.isSelected { return true }
        var ancestor = cell.superview
        while let current = ancestor {
            if let list = current as? UICollectionView {
                guard let path = list.indexPath(for: cell), let delegate = list.delegate else { return false }
                return delegate.collectionView?(list, shouldHighlightItemAt: path) == true
                    || delegate.collectionView?(list, shouldSelectItemAt: path) == true
            }
            ancestor = current.superview
        }
        return false
    }

    private static func isActiveSelectionChrome(_ node: UIView) -> Bool {
        // Match active text-selection chrome only, never idle read-only text views.
        let typeName = String(describing: type(of: node))
        return typeName.contains("SelectionHandle") || typeName.contains("SelectionGrabber")
            || typeName.contains("TextRangeView") || typeName.contains("EditMenu")
            || typeName.contains("CalloutBar") || typeName.contains("TextLoupe")
    }

    static func findPrimaryScrollView(near view: UIView) -> UIScrollView? {
        var current: UIView? = view.superview
        var depth = 0
        while let container = current, depth < 6 {
            if let match = firstPrimaryScrollView(in: container) {
                return match
            }
            current = container.superview
            depth += 1
        }
        return nil
    }

    private static func firstPrimaryScrollView(in root: UIView) -> UIScrollView? {
        if let scrollView = root as? UIScrollView, scrollView.bounds.height > 100 {
            return scrollView
        }
        for subview in root.subviews {
            if let match = firstPrimaryScrollView(in: subview) {
                return match
            }
        }
        return nil
    }
}
#endif
