import SwiftUI

#if os(iOS)
/// More's way back to its list, for a tab under More that brings its own navigation bar.
struct MoreNavigation {
    let back: () -> Void
}

/// Behind a tab's own `NavigationStack`: when More's navigation controller is over the tab (the phone, with more tabs
/// than the bar holds), hides More's bar while the tab shows, so the stack's bar is the only one, and hands the tab
/// More's way back. Gives `nil` where no controller is over the tab. More's bar comes back as the tab leaves More's
/// stack, by its back button or a tap on More.
struct MoreNavigationProbe: UIViewControllerRepresentable {
    let found: (MoreNavigation?) -> Void

    func makeUIViewController(context: Context) -> Probe { Probe(found: found) }

    func updateUIViewController(_ probe: Probe, context: Context) {}

    final class Probe: UIViewController {
        let found: (MoreNavigation?) -> Void

        init(found: @escaping (MoreNavigation?) -> Void) {
            self.found = found
            super.init(nibName: nil, bundle: nil)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { nil }

        /// More's controller, kept for the way out: by then the probe may be off its stack.
        private weak var more: UINavigationController?

        override func viewWillAppear(_ animated: Bool) {
            super.viewWillAppear(animated)
            guard let more = navigationController else {
                Task { @MainActor in found(nil) }
                return
            }
            self.more = more
            more.setNavigationBarHidden(true, animated: animated)
            let back = MoreNavigation { [weak more] in more?.popToRootViewController(animated: true) }
            Task { @MainActor in found(back) }
        }

        override func viewWillDisappear(_ animated: Bool) {
            super.viewWillDisappear(animated)
            // Covered by a picker the tab stays More's top screen; leaving, More's list is on top already.
            if let more, more.topViewController !== screen(in: more) {
                more.setNavigationBarHidden(false, animated: animated)
            }
        }

        /// The screen on `more`'s stack this probe is part of.
        private func screen(in more: UINavigationController) -> UIViewController {
            var screen: UIViewController = self
            while let parent = screen.parent, parent !== more {
                screen = parent
            }
            return screen
        }
    }
}

/// Bridges SwiftUI's `NavigationSplitView` to its backing `UISplitViewController` so overlay presentation
/// (iPad portrait / narrow split windows) is detected accurately and dismissed before raising the keyboard.
@MainActor
final class SplitViewOverlayController {
    weak var splitViewController: UISplitViewController?

    /// Ground-truth presentation from the hosting `UISplitViewController`, or `.unknown` before the probe attaches.
    var overlayMode: FeedbackSplitMetrics.SplitOverlayMode {
        guard let split = splitViewController else { return .unknown }
        switch split.displayMode {
        case .oneOverSecondary, .twoOverSecondary:
            return .overlay
        case .oneBesideSecondary, .twoBesideSecondary, .twoDisplaceSecondary:
            return .beside
        case .secondaryOnly, .automatic:
            switch split.splitBehavior {
            case .overlay: return .overlay
            case .tile, .displace: return .beside
            default: return .unknown
            }
        @unknown default:
            return split.splitBehavior == .overlay ? .overlay : .unknown
        }
    }

    /// True while the primary sidebar column is visibly overlaying the detail pane.
    var isOverlayVisible: Bool {
        guard let split = splitViewController else { return false }
        return split.displayMode == .oneOverSecondary || split.displayMode == .twoOverSecondary
    }

    /// True when the backing split controller is currently collapsed to the detail pane only.
    var isSidebarCollapsed: Bool {
        guard let split = splitViewController else { return false }
        return split.displayMode == .secondaryOnly
    }

    /// Reveals the primary sidebar column if UIKit started or settled in `.secondaryOnly` despite `.all` visibility.
    func showSidebarIfNeeded(desired: FeedbackSelectionPolicy.ColumnVisibility) {
        guard desired == .all, let split = splitViewController else {
            return
        }
        if split.displayMode == .secondaryOnly {
            split.show(.primary)
        }
    }

    /// Collapses an active overlay sidebar immediately and invokes `completion` once the dismissal transition ends.
    func dismissOverlayIfNeeded(completion: @escaping @MainActor () -> Void) {
        guard let split = splitViewController else {
            completion()
            return
        }
        if split.displayMode == .oneOverSecondary || split.displayMode == .twoOverSecondary {
            split.hide(.primary)
        }
        if let coordinator = split.transitionCoordinator {
            coordinator.animate(alongsideTransition: nil) { _ in
                Task { @MainActor in completion() }
            }
            return
        }
        Task { @MainActor [weak self] in
            // Allow SwiftUI's columnVisibility transition a beat to settle when UIKit has not started one yet.
            for _ in 0..<12 {
                if self?.isOverlayVisible == false {
                    break
                }
                try? await Task.sleep(for: .milliseconds(35))
            }
            if let coordinator = self?.splitViewController?.transitionCoordinator {
                coordinator.animate(alongsideTransition: nil) { _ in
                    Task { @MainActor in completion() }
                }
            } else {
                try? await Task.sleep(for: .milliseconds(120))
                completion()
            }
        }
    }
}

/// Zero-size background probe attached inside `NavigationSplitView`'s detail column to capture its `UISplitViewController`.
struct SplitViewOverlayProbe: UIViewControllerRepresentable {
    let controller: SplitViewOverlayController
    var onAttach: (@MainActor () -> Void)? = nil

    func makeUIViewController(context: Context) -> Probe {
        Probe(controller: controller, onAttach: onAttach)
    }

    func updateUIViewController(_ probe: Probe, context: Context) {
        probe.onAttach = onAttach
        probe.attachIfNeeded()
    }

    final class Probe: UIViewController {
        private let controller: SplitViewOverlayController
        var onAttach: (@MainActor () -> Void)?

        init(controller: SplitViewOverlayController, onAttach: (@MainActor () -> Void)?) {
            self.controller = controller
            self.onAttach = onAttach
            super.init(nibName: nil, bundle: nil)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { nil }

        override func didMove(toParent parent: UIViewController?) {
            super.didMove(toParent: parent)
            attachIfNeeded()
        }

        override func viewDidAppear(_ animated: Bool) {
            super.viewDidAppear(animated)
            attachIfNeeded()
            let callback = onAttach
            Task { @MainActor in callback?() }
        }

        func attachIfNeeded() {
            if let split = splitViewController, controller.splitViewController !== split {
                controller.splitViewController = split
                let callback = onAttach
                Task { @MainActor in callback?() }
            }
        }
    }
}
#endif
