@testable import FeedbackKit
import Foundation
import Testing

/// Verifies that `FeedbackListSectionLayout.resolveStationaryAnchor` anchors to a stationary row (or header)
/// across live `By area` and flat-mode promotions and demotions, including 0 <-> N "Needs you" section
/// appearances/disappearances, without chasing a visible row that moved sections.
struct FeedbackListScrollAnchorTests {
    @Test func groupedModePromotionDoesNotChasePromotedTopVisibleRow() {
        let before = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "needs_you", hasHeader: true, threadIDs: ["stab-02"]),
                .init(id: "area:alerts", hasHeader: true, threadIDs: ["stab-04", "stab-13"]),
                .init(id: "area:settings", hasHeader: true, threadIDs: ["stab-07", "stab-09", "stab-10", "stab-14"]),
                .init(id: "area:sync", hasHeader: true, threadIDs: ["stab-01", "stab-05", "stab-12"]),
                .init(id: "area:threads", hasHeader: true, threadIDs: ["stab-03", "stab-06", "stab-08", "stab-11"]),
            ]
        )
        // Live mutation promotes stab-01 (Sync) and stab-04 (Alerts, top visible row!) into Needs you,
        // and demotes stab-02 into Alerts. Settings is untouched.
        let after = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "needs_you", hasHeader: true, threadIDs: ["stab-01", "stab-04"]),
                .init(id: "area:alerts", hasHeader: true, threadIDs: ["stab-02", "stab-13"]),
                .init(id: "area:settings", hasHeader: true, threadIDs: ["stab-07", "stab-09", "stab-10", "stab-14"]),
                .init(id: "area:sync", hasHeader: true, threadIDs: ["stab-05", "stab-12"]),
                .init(id: "area:threads", hasHeader: true, threadIDs: ["stab-03", "stab-06", "stab-08", "stab-11"]),
            ]
        )
        let captured: [FeedbackListSectionLayout.CapturedItem] = [
            .init(sectionID: "area:alerts", threadID: "stab-04", viewportOffsetY: 6),
            .init(sectionID: "area:alerts", threadID: "stab-13", viewportOffsetY: 98),
            .init(sectionID: "area:settings", threadID: nil, viewportOffsetY: 190),
            .init(sectionID: "area:settings", threadID: "stab-07", viewportOffsetY: 230),
            .init(sectionID: "area:settings", threadID: "stab-09", viewportOffsetY: 322),
        ]

        // Must never chase stab-04 into Needs you (section 1); prefers stationary stab-07 in untouched Settings (section 3, item 1).
        let afterCounts = [1, 3, 3, 5, 3, 5, 0]
        let resolved = after.resolveStationaryAnchor(from: captured, previousLayout: before, sectionItemCounts: afterCounts)
        #expect(resolved == .init(section: 3, item: 1, viewportOffsetY: 230))
    }

    @Test func groupedModeMirrorDemotionRemovingEntireNeedsYouHeaderKeepsStationaryAnchor() {
        let before = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "needs_you", hasHeader: true, threadIDs: ["stab-01", "stab-04"]),
                .init(id: "area:alerts", hasHeader: true, threadIDs: ["stab-02", "stab-13"]),
                .init(id: "area:settings", hasHeader: true, threadIDs: ["stab-07", "stab-09", "stab-10", "stab-14"]),
                .init(id: "area:sync", hasHeader: true, threadIDs: ["stab-05", "stab-12"]),
            ]
        )
        // Mirror demotion: both Needs you rows demote, removing the entire Needs you section (2 -> 0), while
        // stab-04 returns to Alerts between stab-02 and stab-13. Settings shifts up from section 3 -> section 2.
        let after = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "area:alerts", hasHeader: true, threadIDs: ["stab-02", "stab-04", "stab-13"]),
                .init(id: "area:settings", hasHeader: true, threadIDs: ["stab-07", "stab-09", "stab-10", "stab-14"]),
                .init(id: "area:sync", hasHeader: true, threadIDs: ["stab-01", "stab-05", "stab-12"]),
            ]
        )
        let captured: [FeedbackListSectionLayout.CapturedItem] = [
            .init(sectionID: "needs_you", threadID: "stab-04", viewportOffsetY: -12),
            .init(sectionID: "area:alerts", threadID: "stab-02", viewportOffsetY: 14),
            .init(sectionID: "area:alerts", threadID: "stab-13", viewportOffsetY: 112),
            .init(sectionID: "area:settings", threadID: "stab-07", viewportOffsetY: 240),
            .init(sectionID: "area:settings", threadID: "stab-09", viewportOffsetY: 332),
        ]

        // Even though Needs you disappeared and stab-04 inserted inside Alerts below stab-02, resolves stab-07
        // in untouched Settings at its new section index (section 2, item 1) so visible rows do not jump.
        let afterCounts = [1, 4, 5, 4, 0]
        let resolved = after.resolveStationaryAnchor(from: captured, previousLayout: before, sectionItemCounts: afterCounts)
        #expect(resolved == .init(section: 2, item: 1, viewportOffsetY: 240))
    }

    @Test func flatModeSkipsPromotedTopRowAndAnchorsNextStationaryRow() {
        let before = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "feedback", hasHeader: true, threadIDs: ["fb_1", "fb_2", "fb_3", "fb_4"]),
            ]
        )
        // fb_2 promotes from Feedback -> Needs you (creating the Needs you section 0 -> 1).
        let after = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "needs_you", hasHeader: true, threadIDs: ["fb_2"]),
                .init(id: "feedback", hasHeader: true, threadIDs: ["fb_1", "fb_3", "fb_4"]),
            ]
        )
        let captured: [FeedbackListSectionLayout.CapturedItem] = [
            .init(sectionID: "feedback", threadID: "fb_2", viewportOffsetY: 8),
            .init(sectionID: "feedback", threadID: "fb_3", viewportOffsetY: 100),
            .init(sectionID: "feedback", threadID: "fb_4", viewportOffsetY: 192),
        ]

        // Skips fb_2 (moved to needs_you) and anchors fb_3 in feedback (section 2, item 2).
        let resolved = after.resolveStationaryAnchor(from: captured, previousLayout: before, sectionItemCounts: [1, 2, 4, 0])
        #expect(resolved == .init(section: 2, item: 2, viewportOffsetY: 100))
    }

    @Test func collapsedGroupedSectionsFallBackToSurvivingSectionHeader() {
        let before = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "needs_you", hasHeader: true, threadIDs: ["fb_ask"]),
                .init(id: "area:alerts", hasHeader: true, threadIDs: []),
                .init(id: "area:settings", hasHeader: true, threadIDs: []),
            ]
        )
        let after = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "area:alerts", hasHeader: true, threadIDs: []),
                .init(id: "area:settings", hasHeader: true, threadIDs: []),
            ]
        )
        let captured: [FeedbackListSectionLayout.CapturedItem] = [
            .init(sectionID: "area:alerts", threadID: nil, viewportOffsetY: 24),
            .init(sectionID: "area:settings", threadID: nil, viewportOffsetY: 64),
        ]

        // Needs you disappeared above collapsed sections; anchors area:alerts header at its new section index (1, 0).
        let resolved = after.resolveStationaryAnchor(from: captured, previousLayout: before, sectionItemCounts: [1, 1, 1, 0])
        #expect(resolved == .init(section: 1, item: 0, viewportOffsetY: 24))
    }

    @Test func groupedModeNeedsYouHeaderAppearingFromZeroKeepsStationaryAnchor() {
        let before = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "area:alerts", hasHeader: true, threadIDs: ["stab-04", "stab-13"]),
                .init(id: "area:settings", hasHeader: true, threadIDs: ["stab-07", "stab-09"]),
            ]
        )
        // stab-04 promotes from Alerts into a brand-new Needs you section (0 -> 1); Settings shifts from section 2 -> 3.
        let after = FeedbackListSectionLayout(
            hasTopHeader: true,
            sections: [
                .init(id: "needs_you", hasHeader: true, threadIDs: ["stab-04"]),
                .init(id: "area:alerts", hasHeader: true, threadIDs: ["stab-13"]),
                .init(id: "area:settings", hasHeader: true, threadIDs: ["stab-07", "stab-09"]),
            ]
        )
        let captured: [FeedbackListSectionLayout.CapturedItem] = [
            .init(sectionID: "area:alerts", threadID: "stab-04", viewportOffsetY: 4),
            .init(sectionID: "area:alerts", threadID: "stab-13", viewportOffsetY: 96),
            .init(sectionID: "area:settings", threadID: "stab-07", viewportOffsetY: 224),
        ]

        let resolved = after.resolveStationaryAnchor(from: captured, previousLayout: before, sectionItemCounts: [1, 2, 2, 3, 0])
        #expect(resolved == .init(section: 3, item: 1, viewportOffsetY: 224))
    }
}
