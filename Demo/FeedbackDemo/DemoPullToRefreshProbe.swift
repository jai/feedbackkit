import SwiftUI
#if os(iOS)
import UIKit
#endif

extension View {
    @ViewBuilder
    func demoPullToRefreshProbeIfRequested() -> some View {
        #if os(iOS)
        if ProcessInfo.processInfo.arguments.contains("-DemoPullToRefreshProbe") {
            overlay(alignment: .bottomLeading) {
                DemoPullToRefreshProbe()
            }
        } else {
            self
        }
        #else
        self
        #endif
    }
}

#if os(iOS)
/// Frame-by-frame pull-to-refresh geometry probe used by Demo UI tests (`-DemoPullToRefreshProbe`).
/// Samples live `UISearchBar` vs `feedback-status-filter-bar` frames across every pull distance and while
/// `UIRefreshControl` is active so tests detect transient mid-drag overlaps without depending on gesture idle timing.
struct DemoPullToRefreshProbe: View {
    @State private var summary = "pull=0 refresh=0 overlap=0.0 searchMaxY=0.0 statusMinY=0.0"

    var body: some View {
        ZStack(alignment: .bottomLeading) {
            DemoPullToRefreshMonitorView { next in
                if summary != next {
                    summary = next
                }
            }
            .frame(width: 1, height: 1)
            .allowsHitTesting(false)

            Text(summary)
                .font(.caption2)
                .frame(width: 1, height: 1)
                .opacity(0.01)
                .allowsHitTesting(false)
                .accessibilityElement(children: .ignore)
                .accessibilityIdentifier("demo-ptr-metrics")
                .accessibilityValue(summary)
        }
        .allowsHitTesting(false)
    }
}

private struct DemoPullToRefreshMonitorView: UIViewRepresentable {
    struct SampleSnapshot {
        let window: UIWindow
        let list: UICollectionView
        let searchBar: UISearchBar
        let statusBar: UIView
        let pull: CGFloat
        let refreshing: Bool
        let searchFrame: CGRect
        let statusFrame: CGRect
    }

    let onSummary: @MainActor (String) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(onSummary: onSummary)
    }

    func makeUIView(context: Context) -> MonitorHostView {
        let view = MonitorHostView()
        view.isUserInteractionEnabled = false
        view.backgroundColor = .clear
        view.onWindowChange = { [weak coordinator = context.coordinator] host in
            coordinator?.attach(host: host)
        }
        return view
    }

    func updateUIView(_ uiView: MonitorHostView, context: Context) {
        context.coordinator.onSummary = onSummary
        context.coordinator.attach(host: uiView)
    }

    static func dismantleUIView(_ uiView: MonitorHostView, coordinator: Coordinator) {
        uiView.onWindowChange = nil
        coordinator.stop()
    }

    final class MonitorHostView: UIView {
        var onWindowChange: ((MonitorHostView) -> Void)?

        override func didMoveToWindow() {
            super.didMoveToWindow()
            onWindowChange?(self)
        }
    }

    @MainActor
    final class Coordinator: NSObject {
        var onSummary: @MainActor (String) -> Void
        private weak var host: UIView?
        private var displayLink: CADisplayLink?
        private var maxPull: CGFloat = 0
        private var didRefresh = false
        private var maxOverlap: CGFloat = 0
        private var worstSearchMaxY: CGFloat = 0
        private var worstStatusMinY: CGFloat = 0
        private var didLogHierarchy = false
        private var didCaptureMidPull = false
        private var didCaptureRefreshing = false
        private var lastReported = ""
        private var hierarchyNote = ""

        init(onSummary: @escaping @MainActor (String) -> Void) {
            self.onSummary = onSummary
        }

        func attach(host: UIView) {
            self.host = host
            if host.window != nil {
                startIfNeeded()
            } else {
                stop()
            }
        }

        func stop() {
            displayLink?.invalidate()
            displayLink = nil
        }

        private func startIfNeeded() {
            guard displayLink == nil else { return }
            let link = CADisplayLink(target: self, selector: #selector(tick))
            link.add(to: .main, forMode: .common)
            displayLink = link
        }

        @objc
        private func tick() {
            guard let window = host?.window,
                  let list = findPrimaryCollectionView(in: window),
                  let searchBar = findVisibleSearchBar(in: window),
                  let statusBar = findStatusFilterBar(in: window)
            else {
                return
            }
            let pull = max(0, -(list.contentOffset.y + list.adjustedContentInset.top))
            let refreshing = list.refreshControl?.isRefreshing == true
            let searchFrame = liveWindowFrame(of: searchBar, in: window)
            let statusFrame = liveWindowFrame(of: statusBar, in: window)
            guard searchFrame.height > 0, statusFrame.height > 0 else { return }

            let snapshot = SampleSnapshot(
                window: window,
                list: list,
                searchBar: searchBar,
                statusBar: statusBar,
                pull: pull,
                refreshing: refreshing,
                searchFrame: searchFrame,
                statusFrame: statusFrame
            )
            record(snapshot)
        }

        private func record(_ snapshot: SampleSnapshot) {
            let overlap = max(0, snapshot.searchFrame.maxY - snapshot.statusFrame.minY)
            if snapshot.pull > maxPull { maxPull = snapshot.pull }
            if snapshot.refreshing { didRefresh = true }
            if overlap > maxOverlap || (maxOverlap == 0 && snapshot.pull > 0 && worstSearchMaxY == 0) {
                maxOverlap = overlap
                worstSearchMaxY = snapshot.searchFrame.maxY
                worstStatusMinY = snapshot.statusFrame.minY
            }
            captureIfNeeded(snapshot)
            publishSummaryIfChanged()
        }

        private func captureIfNeeded(_ snapshot: SampleSnapshot) {
            if !didLogHierarchy, snapshot.pull >= 45 || snapshot.refreshing {
                didLogHierarchy = true
                logHierarchy(snapshot)
            }
            if !didCaptureMidPull, snapshot.pull >= 45 {
                didCaptureMidPull = true
                saveWindowCapture(snapshot.window, name: "ptr-mid-pull")
            }
            if !didCaptureRefreshing, snapshot.refreshing {
                didCaptureRefreshing = true
                saveWindowCapture(snapshot.window, name: "ptr-refreshing")
            }
        }

        private func publishSummaryIfChanged() {
            let suffix = hierarchyNote.isEmpty ? "" : " \(hierarchyNote)"
            let next = String(
                format: "pull=%.0f refresh=%d overlap=%.1f searchMaxY=%.1f statusMinY=%.1f%@",
                maxPull, didRefresh ? 1 : 0, maxOverlap, worstSearchMaxY, worstStatusMinY, suffix
            )
            if next != lastReported {
                lastReported = next
                onSummary(next)
            }
        }

        private func saveWindowCapture(_ window: UIWindow, name: String) {
            guard let dir = ProcessInfo.processInfo.environment["FEEDBACKDEMO_PTR_CAPTURE_DIR"], !dir.isEmpty else {
                return
            }
            // apple-lint: allow no-main-thread-sync-io: only when a test asks for captures
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            let suffix = ProcessInfo.processInfo.environment["FEEDBACKKIT_DEMO_APPEARANCE"].map { "-\($0)" } ?? ""
            let renderer = UIGraphicsImageRenderer(bounds: window.bounds)
            let image = renderer.image { _ in
                window.drawHierarchy(in: window.bounds, afterScreenUpdates: false)
            }
            if let data = image.pngData() {
                // apple-lint: allow no-main-thread-sync-io: only when a test asks for captures
                try? data.write(to: URL(fileURLWithPath: dir).appending(path: "\(name)\(suffix).png"))
            }
        }

        private func logHierarchy(_ snapshot: SampleSnapshot) {
            let rcSuper = snapshot.list.refreshControl?.superview.map { String(describing: type(of: $0)) } ?? "nil"
            let sbSuper = snapshot.searchBar.superview.map { String(describing: type(of: $0)) } ?? "nil"
            let controller = nearestViewController(for: snapshot.list)
            let topScroll = controller?.contentScrollView(for: .top).map { String(describing: type(of: $0)) } ?? "nil"
            let safeTop = controller?.view.safeAreaInsets.top ?? 0
            let hidesSearch = controller?.navigationItem.hidesSearchBarWhenScrolling == true ? 1 : 0
            let largePref = controller?.navigationController?.navigationBar.prefersLargeTitles == true ? 1 : 0
            let placement = controller?.navigationItem.preferredSearchBarPlacement.rawValue ?? -1
            hierarchyNote = "sbSuper=\(sbSuper) rcSuper=\(rcSuper) topScroll=\(topScroll) insetTop=\(Int(snapshot.list.adjustedContentInset.top)) safeTop=\(Int(safeTop)) hides=\(hidesSearch) large=\(largePref) place=\(placement)"
        }

        private func liveWindowFrame(of view: UIView, in window: UIWindow) -> CGRect {
            if let presentation = view.layer.presentation(), let superlayer = view.superview?.layer {
                return superlayer.convert(presentation.frame, to: window.layer)
            }
            return view.convert(view.bounds, to: window)
        }

        private func nearestViewController(for view: UIView) -> UIViewController? {
            var responder: UIResponder? = view
            while let current = responder {
                if let controller = current as? UIViewController {
                    return controller
                }
                responder = current.next
            }
            return nil
        }

        private func findPrimaryCollectionView(in root: UIView) -> UICollectionView? {
            var bestRefreshable: UICollectionView?
            var bestAny: UICollectionView?
            walk(root) { view in
                guard let collectionView = view as? UICollectionView, !collectionView.isHidden,
                      collectionView.bounds.height > 150
                else { return }
                if collectionView.refreshControl != nil {
                    if bestRefreshable.map({ collectionView.bounds.height > $0.bounds.height }) ?? true {
                        bestRefreshable = collectionView
                    }
                }
                if bestAny.map({ collectionView.bounds.height > $0.bounds.height }) ?? true {
                    bestAny = collectionView
                }
            }
            return bestRefreshable ?? bestAny
        }

        private func findVisibleSearchBar(in root: UIView) -> UISearchBar? {
            var found: UISearchBar?
            walk(root) { view in
                guard found == nil, let bar = view as? UISearchBar, !bar.isHidden, bar.alpha > 0.01,
                      bar.bounds.height > 10
                else { return }
                found = bar
            }
            return found
        }

        private func findStatusFilterBar(in root: UIView) -> UIView? {
            var byIdentifier: UIView?
            var topmostHorizontalBar: UIView?
            var bestMinY = CGFloat.greatestFiniteMagnitude
            walk(root) { view in
                guard !view.isHidden, view.alpha > 0.01, view.bounds.height > 10 else { return }
                if byIdentifier == nil, view.accessibilityIdentifier == "feedback-status-filter-bar" {
                    byIdentifier = view
                    return
                }
                if let scrollView = view as? UIScrollView,
                   !(scrollView is UICollectionView),
                   scrollView.bounds.height >= 24,
                   scrollView.bounds.height <= 64,
                   scrollView.bounds.width >= 200 {
                    let frame = scrollView.convert(scrollView.bounds, to: root)
                    if frame.minY >= 40, frame.minY < bestMinY {
                        bestMinY = frame.minY
                        topmostHorizontalBar = scrollView
                    }
                }
            }
            return byIdentifier ?? topmostHorizontalBar
        }

        private func walk(_ view: UIView, visit: (UIView) -> Void) {
            visit(view)
            for subview in view.subviews {
                walk(subview, visit: visit)
            }
        }
    }
}
#endif
