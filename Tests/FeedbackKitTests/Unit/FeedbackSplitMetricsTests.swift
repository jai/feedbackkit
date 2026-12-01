@testable import FeedbackKit
import Testing

/// Standard split-view sidebar proportions for the Feedback conversation list on iPad and macOS.
struct FeedbackSplitMetricsTests {
    @Test func iPadSidebarUsesStandardProportionsWithoutStarvingDetail() {
        let width = FeedbackSplitMetrics.iPadSidebar
        #expect(width.min == 320)
        #expect(width.ideal == 375)
        #expect(width.max == 440)
        #expect(width.min <= width.ideal && width.ideal <= width.max)

        // Leaves a comfortable detail chat column on 11-inch portrait (834 pt), 13-inch portrait (1032 pt), and
        // 13-inch landscape (1376 pt).
        #expect(834 - width.ideal >= 440)
        #expect(1032 - width.ideal >= 640)
        #expect(1376 - width.ideal >= 980)
    }

    @Test func macSidebarIsWideEnoughForRowsAndToolbarWhileResizable() {
        let width = FeedbackSplitMetrics.macSidebar
        #expect(width.min == 280)
        #expect(width.ideal == 340)
        #expect(width.max == 440)
        #expect(width.min <= width.ideal && width.ideal <= width.max)
    }

    @Test func currentPlatformSidebarMatchesPlatform() {
        #if os(macOS)
        #expect(FeedbackSplitMetrics.currentPlatformSidebar == FeedbackSplitMetrics.macSidebar)
        #else
        #expect(FeedbackSplitMetrics.currentPlatformSidebar == FeedbackSplitMetrics.iPadSidebar)
        #endif
    }
}
