#if os(macOS)
import AppKit
import SwiftUI

/// Fits a newly opened macOS demo window inside the active display's visible bounds so narrow headless displays never
/// clip composer controls past the right edge.
struct FitWindowToVisibleScreen: NSViewRepresentable {
    final class Coordinator {
        weak var fittedWindow: NSWindow?
    }

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeNSView(context: Context) -> NSView {
        let view = NSView()
        scheduleFit(for: view, coordinator: context.coordinator)
        return view
    }

    func updateNSView(_ view: NSView, context: Context) {
        scheduleFit(for: view, coordinator: context.coordinator)
    }

    private func scheduleFit(for view: NSView, coordinator: Coordinator) {
        DispatchQueue.main.async {
            guard let window = view.window, coordinator.fittedWindow !== window else { return }
            coordinator.fittedWindow = window
            Self.clamp(window)
        }
    }

    @MainActor
    private static func clamp(_ window: NSWindow) {
        guard let visible = (window.screen ?? NSScreen.main)?.visibleFrame else { return }
        var frame = window.frame
        let maxWidth = min(CGFloat(980), visible.width)
        if frame.width > maxWidth {
            frame.size.width = maxWidth
        }
        if frame.height > visible.height {
            frame.size.height = visible.height
        }
        if frame.maxX > visible.maxX {
            frame.origin.x = visible.maxX - frame.width
        }
        if frame.minX < visible.minX {
            frame.origin.x = visible.minX
        }
        if frame.maxY > visible.maxY {
            frame.origin.y = visible.maxY - frame.height
        }
        if frame.minY < visible.minY {
            frame.origin.y = visible.minY
        }
        guard frame != window.frame else { return }
        window.setFrame(frame, display: true)
    }
}
#endif
