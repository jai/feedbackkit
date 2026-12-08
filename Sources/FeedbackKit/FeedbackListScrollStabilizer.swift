#if os(iOS)
import SwiftUI
import UIKit

/// Stabilizes the backing `UICollectionView` scroll anchor for `FeedbackListView` on iOS so in-place row height
/// changes above the viewport, sections disappearing above the viewport, and background updates while a conversation
/// is pushed never yank scroll position.
struct FeedbackListScrollStabilizer: UIViewRepresentable {
    let contentRevision: Int
    let resetRevision: Int
    let isCovered: Bool
    let isScrolling: Bool
    let sectionLayout: FeedbackListSectionLayout

    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeUIView(context: Context) -> ProbeView {
        let view = ProbeView()
        view.backgroundColor = .clear
        view.isUserInteractionEnabled = false
        view.onAttach = { [weak coordinator = context.coordinator] probe in
            coordinator?.attach(from: probe)
        }
        return view
    }

    func updateUIView(_ uiView: ProbeView, context: Context) {
        context.coordinator.update(
            from: uiView,
            snapshot: .init(
                contentRevision: contentRevision,
                resetRevision: resetRevision,
                isCovered: isCovered,
                isScrolling: isScrolling,
                sectionLayout: sectionLayout
            )
        )
    }

    final class ProbeView: UIView {
        var onAttach: ((ProbeView) -> Void)?

        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window != nil {
                onAttach?(self)
            }
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            if window != nil {
                onAttach?(self)
            }
        }
    }
}

extension FeedbackListScrollStabilizer {
    struct UpdateSnapshot {
        let contentRevision: Int
        let resetRevision: Int
        let isCovered: Bool
        let isScrolling: Bool
        let sectionLayout: FeedbackListSectionLayout
    }

    @MainActor
    final class Coordinator {
        struct ScrollAnchor {
            let threadID: String?
            let indexPath: IndexPath
            let viewportOffsetY: CGFloat
            var contentOffsetY: CGFloat
        }

        private weak var collectionView: UICollectionView?
        private var offsetObservation: NSKeyValueObservation?
        private var idleAnchor: ScrollAnchor?
        private var pushedAnchor: ScrollAnchor?
        private var sectionLayout = FeedbackListSectionLayout(hasTopHeader: false, sections: [])
        private var lastContentRevision = 0
        private var lastResetRevision = 0
        private var wasCovered = false
        private var wasScrolling = false
        private var stabilizationToken = UUID()
        private var isAdjustingOffset = false

        deinit {
            offsetObservation?.invalidate()
        }

        func attach(from probe: UIView) {
            guard collectionView == nil || collectionView?.window == nil else { return }
            guard let found = findCollectionView(near: probe), found !== collectionView else { return }
            collectionView = found
            offsetObservation?.invalidate()
            offsetObservation = found.observe(\.contentOffset, options: [.new]) { [weak self] scrollView, _ in
                MainActor.assumeIsolated {
                    self?.handleContentOffsetChange(in: scrollView)
                }
            }
        }

        func update(from probe: UIView, snapshot: UpdateSnapshot) {
            attach(from: probe)
            sectionLayout = snapshot.sectionLayout
            handleReset(snapshot.resetRevision)
            handleScrollState(isScrolling: snapshot.isScrolling, isCovered: snapshot.isCovered)
            handleCoverChange(isCovered: snapshot.isCovered)
            handleContentRefresh(
                contentRevision: snapshot.contentRevision,
                isCovered: snapshot.isCovered,
                isScrolling: snapshot.isScrolling
            )
        }

        private func handleReset(_ resetRevision: Int) {
            guard resetRevision != lastResetRevision else { return }
            lastResetRevision = resetRevision
            cancelStabilization()
            idleAnchor = nil
            pushedAnchor = nil
        }

        private func handleScrollState(isScrolling: Bool, isCovered: Bool) {
            if isScrolling {
                cancelStabilization()
                if let list = collectionView, !isCovered {
                    idleAnchor = captureAnchor(in: list)
                }
            } else if wasScrolling, !isCovered, let list = collectionView {
                idleAnchor = captureAnchor(in: list)
            }
            wasScrolling = isScrolling
        }

        private func handleCoverChange(isCovered: Bool) {
            guard isCovered != wasCovered else { return }
            wasCovered = isCovered
            if isCovered {
                cancelStabilization()
                pushedAnchor = collectionView.flatMap(captureAnchor(in:)) ?? idleAnchor
                return
            }
            let target = pushedAnchor ?? idleAnchor
            pushedAnchor = nil
            if let target {
                scheduleStabilization(to: target, restoreOffsetFirst: true, includePopSettle: true)
            }
        }

        private func handleContentRefresh(contentRevision: Int, isCovered: Bool, isScrolling: Bool) {
            guard contentRevision != lastContentRevision else { return }
            lastContentRevision = contentRevision
            guard !isCovered, !isScrolling, let list = collectionView else { return }
            guard let target = idleAnchor ?? captureAnchor(in: list) else { return }
            idleAnchor = target
            scheduleStabilization(to: target, restoreOffsetFirst: false, includePopSettle: false)
        }

        private func handleContentOffsetChange(in scrollView: UICollectionView) {
            guard !isAdjustingOffset, !wasCovered else { return }
            if scrollView.isTracking || scrollView.isDragging || scrollView.isDecelerating {
                cancelStabilization()
                idleAnchor = captureAnchor(in: scrollView)
            }
        }

        private func cancelStabilization() {
            stabilizationToken = UUID()
        }

        private func scheduleStabilization(
            to anchor: ScrollAnchor,
            restoreOffsetFirst: Bool,
            includePopSettle: Bool
        ) {
            let token = UUID()
            stabilizationToken = token
            let delays: [Duration] = includePopSettle
                ? [.zero, .milliseconds(90), .milliseconds(220), .milliseconds(420)]
                : [.zero, .milliseconds(90), .milliseconds(220), .milliseconds(380)]

            for delay in delays {
                Task { @MainActor [weak self] in
                    if delay > .zero {
                        try? await Task.sleep(for: delay)
                    }
                    guard let self, self.stabilizationToken == token else { return }
                    self.applyStabilization(to: anchor, restoreOffsetFirst: restoreOffsetFirst)
                }
            }
        }

        private func applyStabilization(to anchor: ScrollAnchor, restoreOffsetFirst: Bool) {
            guard let list = collectionView, canStabilize(list) else { return }
            let bounds = validOffsetRange(in: list)
            guard let targetPath = resolvedIndexPath(for: anchor, in: list) else { return }
            let itemValid = isValid(targetPath, in: list)

            if restoreOffsetFirst, !itemValid || list.cellForItem(at: targetPath) == nil {
                restoreOffset(anchor.contentOffsetY, clampedTo: bounds, in: list, relayout: itemValid)
            }
            guard itemValid, let frame = itemFrame(at: targetPath, in: list) else { return }

            let visibleTopY = list.contentOffset.y + list.adjustedContentInset.top
            let drift = (frame.minY - visibleTopY) - anchor.viewportOffsetY
            guard abs(drift) > 0.5 else { return }

            let targetY = clamp(list.contentOffset.y + drift, to: bounds)
            guard abs(targetY - list.contentOffset.y) > 0.5 else { return }
            setOffsetY(targetY, in: list)
            idleAnchor = ScrollAnchor(
                threadID: anchor.threadID,
                indexPath: targetPath,
                viewportOffsetY: anchor.viewportOffsetY,
                contentOffsetY: targetY
            )
        }

        private func resolvedIndexPath(for anchor: ScrollAnchor, in list: UICollectionView) -> IndexPath? {
            if let threadID = anchor.threadID {
                let counts = sectionItemCounts(in: list)
                guard let location = sectionLayout.location(forThreadID: threadID, sectionItemCounts: counts) else {
                    return nil
                }
                return IndexPath(item: location.item, section: location.section)
            }
            return anchor.indexPath
        }

        private func sectionItemCounts(in list: UICollectionView) -> [Int] {
            (0..<list.numberOfSections).map { list.numberOfItems(inSection: $0) }
        }

        private func canStabilize(_ list: UICollectionView) -> Bool {
            guard list.window != nil, list.bounds.height > 0 else { return false }
            if list.isTracking || list.isDragging || list.isDecelerating || list.refreshControl?.isRefreshing == true {
                cancelStabilization()
                return false
            }
            return true
        }

        private func validOffsetRange(in list: UICollectionView) -> ClosedRange<CGFloat> {
            let minY = -list.adjustedContentInset.top
            let maxY = max(minY, list.contentSize.height + list.adjustedContentInset.bottom - list.bounds.height)
            return minY...maxY
        }

        private func clamp(_ value: CGFloat, to range: ClosedRange<CGFloat>) -> CGFloat {
            min(max(value, range.lowerBound), range.upperBound)
        }

        private func isValid(_ indexPath: IndexPath, in list: UICollectionView) -> Bool {
            indexPath.section < list.numberOfSections && indexPath.item < list.numberOfItems(inSection: indexPath.section)
        }

        private func itemFrame(at indexPath: IndexPath, in list: UICollectionView) -> CGRect? {
            list.cellForItem(at: indexPath)?.frame ?? list.layoutAttributesForItem(at: indexPath)?.frame
        }

        private func restoreOffset(
            _ offsetY: CGFloat,
            clampedTo bounds: ClosedRange<CGFloat>,
            in list: UICollectionView,
            relayout: Bool
        ) {
            let targetY = clamp(offsetY, to: bounds)
            guard abs(targetY - list.contentOffset.y) > 0.5 else { return }
            setOffsetY(targetY, in: list)
            if relayout {
                list.layoutIfNeeded()
            }
        }

        private func setOffsetY(_ targetY: CGFloat, in collectionView: UICollectionView) {
            isAdjustingOffset = true
            collectionView.setContentOffset(CGPoint(x: collectionView.contentOffset.x, y: targetY), animated: false)
            isAdjustingOffset = false
        }

        private func captureAnchor(in collectionView: UICollectionView) -> ScrollAnchor? {
            let visibleTopY = collectionView.contentOffset.y + collectionView.adjustedContentInset.top
            guard visibleTopY > 8 else { return nil }

            let candidates: [(IndexPath, CGRect)] = collectionView.indexPathsForVisibleItems.sorted().compactMap { path in
                guard let frame = collectionView.cellForItem(at: path)?.frame, frame.maxY > visibleTopY + 1 else {
                    return nil
                }
                return (path, frame)
            }
            guard !candidates.isEmpty else { return nil }

            let counts = sectionItemCounts(in: collectionView)
            // Prefer the first visible thread row (identified by stable thread ID) so section removals above the
            // viewport still resolve back to the exact same row.
            let chosenWithID = candidates.first { candidate in
                sectionLayout.threadID(atSection: candidate.0.section, item: candidate.0.item, sectionItemCounts: counts) != nil
            }
            let chosen = chosenWithID ?? candidates.first(where: { $0.0.section >= 1 }) ?? candidates[0]
            let threadID = sectionLayout.threadID(
                atSection: chosen.0.section,
                item: chosen.0.item,
                sectionItemCounts: counts
            )
            return ScrollAnchor(
                threadID: threadID,
                indexPath: chosen.0,
                viewportOffsetY: chosen.1.minY - visibleTopY,
                contentOffsetY: collectionView.contentOffset.y
            )
        }

        private func findCollectionView(near view: UIView) -> UICollectionView? {
            var current: UIView? = view.superview
            var depth = 0
            while let container = current, depth < 6 {
                if let match = firstCollectionView(in: container) {
                    return match
                }
                current = container.superview
                depth += 1
            }
            return nil
        }

        private func firstCollectionView(in root: UIView) -> UICollectionView? {
            if let collectionView = root as? UICollectionView, collectionView.bounds.height > 100 {
                return collectionView
            }
            for subview in root.subviews {
                if let match = firstCollectionView(in: subview) {
                    return match
                }
            }
            return nil
        }
    }
}
#endif
