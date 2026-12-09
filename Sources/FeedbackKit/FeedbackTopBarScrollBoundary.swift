#if os(iOS)
import SwiftUI
import UIKit

extension View {
    /// Decouples the enclosing navigation container's top scroll-edge tracking when pinned header bars sit above the
    /// list, so `UINavigationBar` never couples `UISearchBar` or hoists `UIRefreshControl` over the pinned filter pills.
    func feedbackTopBarScrollBoundary(enabled: Bool) -> some View {
        background(FeedbackTopBarScrollBoundary(isEnabled: enabled))
    }

    /// Prevents UIKit from injecting vertical navigation safe-area insets into horizontal pill `ScrollView`s during
    /// push/pop transitions (such as under iOS's `More` tab navigation stack).
    func feedbackHorizontalScrollSafeAreaGuard() -> some View {
        background(FeedbackHorizontalScrollSafeAreaGuard())
    }
}

private struct FeedbackTopBarScrollBoundary: UIViewControllerRepresentable {
    let isEnabled: Bool

    func makeUIViewController(context: Context) -> ProbeViewController {
        ProbeViewController(isEnabled: isEnabled)
    }

    func updateUIViewController(_ controller: ProbeViewController, context: Context) {
        controller.isEnabled = isEnabled
        controller.applyIfNeeded()
    }

    final class ProbeViewController: UIViewController {
        var isEnabled: Bool

        init(isEnabled: Bool) {
            self.isEnabled = isEnabled
            super.init(nibName: nil, bundle: nil)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { nil }

        override func didMove(toParent parent: UIViewController?) {
            super.didMove(toParent: parent)
            applyIfNeeded()
        }

        override func viewWillAppear(_ animated: Bool) {
            super.viewWillAppear(animated)
            applyIfNeeded()
        }

        override func viewDidAppear(_ animated: Bool) {
            super.viewDidAppear(animated)
            applyIfNeeded()
        }

        override func viewDidLayoutSubviews() {
            super.viewDidLayoutSubviews()
            applyIfNeeded()
        }

        func applyIfNeeded() {
            guard isEnabled else { return }
            let targets = navigationHierarchyControllers()
            guard !targets.isEmpty else { return }
            for target in targets {
                decouple(target)
            }
            Task { @MainActor [weak self] in
                guard let self, self.isEnabled else { return }
                for target in self.navigationHierarchyControllers() {
                    self.decouple(target)
                }
            }
        }

        private func decouple(_ target: UIViewController) {
            if target.contentScrollView(for: .top) != nil {
                target.setContentScrollView(nil, for: .top)
            }
            if target.navigationItem.searchController != nil,
               target.navigationItem.hidesSearchBarWhenScrolling {
                target.navigationItem.hidesSearchBarWhenScrolling = false
            }
        }

        private func navigationHierarchyControllers() -> [UIViewController] {
            var chain: [UIViewController] = []
            var current: UIViewController? = parent
            while let controller = current {
                chain.append(controller)
                if controller.parent is UINavigationController {
                    return chain
                }
                current = controller.parent
            }
            return chain.isEmpty ? [] : [chain[0]]
        }
    }
}

private struct FeedbackHorizontalScrollSafeAreaGuard: UIViewRepresentable {
    func makeUIView(context: Context) -> ProbeView {
        ProbeView()
    }

    func updateUIView(_ uiView: ProbeView, context: Context) {
        uiView.disableVerticalInsetAdjustment()
    }

    final class ProbeView: UIView {
        override init(frame: CGRect) {
            super.init(frame: frame)
            isUserInteractionEnabled = false
            backgroundColor = .clear
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { nil }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            disableVerticalInsetAdjustment()
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            disableVerticalInsetAdjustment()
        }

        func disableVerticalInsetAdjustment() {
            var current: UIView? = superview
            var depth = 0
            while let node = current, depth < 6 {
                if let scrollView = node as? UIScrollView, !(scrollView is UICollectionView) {
                    if scrollView.contentInsetAdjustmentBehavior != .never {
                        scrollView.contentInsetAdjustmentBehavior = .never
                    }
                    return
                }
                current = node.superview
                depth += 1
            }
        }
    }
}
#endif
