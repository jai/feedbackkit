@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Coarse Feature Area normalization, SF Symbol selection, WCAG-AA tones, alphabetical filtering/grouping with `Other`
/// last, collapsible section state, and backward-compatible wire encoding/decoding.
@MainActor
struct FeedbackAreaTests {
    private let stamp = "2026-12-03T00:00:00Z"

    private func thread(
        _ id: String,
        agent: FeedbackThreadAgent? = nil,
        area: String? = nil,
        coordinator: Bool = false
    ) -> FeedbackThread {
        FeedbackThread(
            id: id, title: id, createdAt: stamp, thread: nil, agent: agent,
            shipped: nil, ended: false, initialMessage: "Sent \(id)", isCoordinator: coordinator, area: area
        )
    }

    @Test func areaNormalizationFoldsFreeFormVariantsIntoCoarseBuckets() {
        #expect(FeedbackArea.normalized("  PR   Diff \n") == "Workspaces")
        #expect(FeedbackArea.normalized("PR List") == "Workspaces")
        #expect(FeedbackArea.normalized("Workspaces UI") == "Workspaces")
        #expect(FeedbackArea.normalized("Threads UI") == "Threads")
        #expect(FeedbackArea.normalized("Ask AI") == "Threads")
        #expect(FeedbackArea.normalized("Questions") == "Threads")
        #expect(FeedbackArea.normalized("Push Notifications") == "Alerts")
        #expect(FeedbackArea.normalized("Monitors") == "Alerts")
        #expect(FeedbackArea.normalized("CI & Releases") == "Release & CI")
        #expect(FeedbackArea.normalized("Mac UI CI") == "Release & CI")
        #expect(FeedbackArea.normalized("Release Ops") == "Release & CI")
        #expect(FeedbackArea.normalized("Onboarding & Auth") == "Settings")
        #expect(FeedbackArea.normalized("Sync") == "Stability")
        #expect(FeedbackArea.normalized("Architecture") == "Stability")
        #expect(FeedbackArea.normalized("UI Polish") == "UI & Design")
        #expect(FeedbackArea.normalized("macOS Layout") == "UI & Design")
        #expect(FeedbackArea.normalized("Navigation") == "UI & Design")
        #expect(FeedbackArea.normalized("Changelog") == "Feedback")

        // Explicit general/misc and unknown strings fold cleanly into Other; blank/nil remain nil.
        #expect(FeedbackArea.normalized("General") == "Other")
        #expect(FeedbackArea.normalized("Experimental Sandbox") == "Other")
        #expect(FeedbackArea.normalized("Mail Delivery") == "Other")
        #expect(FeedbackArea.normalized("Decision Log") == "Other")
        #expect(FeedbackArea.normalized("   ") == nil)
        #expect(FeedbackArea.normalized(nil) == nil)
    }

    @Test func canonicalAreasHaveDistinctSymbolsTonesAndAccessibleKeys() {
        let areas = FeedbackArea.canonicalNames.map(FeedbackArea.init(name:))
        #expect(areas.map(\.name) == [
            "Alerts", "Feedback", "Release & CI", "Settings", "Stability",
            "Threads", "UI & Design", "Workspaces", "Other",
        ])
        #expect(Set(areas.map(\.tone)).count == areas.count)
        #expect(Set(areas.map(\.symbolName)).count == areas.count)

        #expect(FeedbackArea(name: "Release & CI").accessibilityKey == "release-ci")
        #expect(FeedbackArea(name: "UI & Design").accessibilityKey == "ui-design")
        #expect(FeedbackArea(name: "  PR   Diff \n").tone == FeedbackArea(name: "workspaces").tone)
        #expect(FeedbackArea(name: "Other").isOther)
        #expect(!FeedbackArea(name: "Alerts").isOther)
    }

    @Test func allAreaTonesMeetWCAGAAContrastInLightAndDarkModes() {
        let lightCard = FeedbackAreaTone.RGB(255, 255, 255)
        let lightPage = FeedbackAreaTone.RGB(242, 242, 247)
        let darkCard = FeedbackAreaTone.RGB(28, 28, 30)
        let darkElevated = FeedbackAreaTone.RGB(44, 44, 46)

        for tone in FeedbackAreaTone.allCases {
            let lightPillBg = tone.lightTintRGB.blended(over: lightCard, alpha: 0.12)
            let lightSelectedBg = tone.lightTintRGB.blended(over: lightPage, alpha: 0.16)
            let darkPillBg = tone.darkTintRGB.blended(over: darkCard, alpha: 0.18)
            let darkSelectedBg = tone.darkTintRGB.blended(over: darkElevated, alpha: 0.22)

            let lightPillRatio = FeedbackAreaTone.RGB.contrastRatio(between: tone.lightForegroundRGB, and: lightPillBg)
            let lightSelectedRatio = FeedbackAreaTone.RGB.contrastRatio(between: tone.lightForegroundRGB, and: lightSelectedBg)
            let darkPillRatio = FeedbackAreaTone.RGB.contrastRatio(between: tone.darkForegroundRGB, and: darkPillBg)
            let darkSelectedRatio = FeedbackAreaTone.RGB.contrastRatio(between: tone.darkForegroundRGB, and: darkSelectedBg)

            #expect(lightPillRatio >= 4.5, "\(tone.rawValue) light pill contrast \(lightPillRatio) < 4.5")
            #expect(lightSelectedRatio >= 4.5, "\(tone.rawValue) light selected contrast \(lightSelectedRatio) < 4.5")
            #expect(darkPillRatio >= 4.5, "\(tone.rawValue) dark pill contrast \(darkPillRatio) < 4.5")
            #expect(darkSelectedRatio >= 4.5, "\(tone.rawValue) dark selected contrast \(darkSelectedRatio) < 4.5")

            // High-contrast mode increases contrast in both appearances.
            let lightHigh = FeedbackAreaTone.RGB.contrastRatio(
                between: tone.foregroundRGB(isDark: false, highContrast: true),
                and: lightPillBg
            )
            let darkHigh = FeedbackAreaTone.RGB.contrastRatio(
                between: tone.foregroundRGB(isDark: true, highContrast: true),
                and: darkPillBg
            )
            #expect(lightHigh > lightPillRatio)
            #expect(darkHigh > darkPillRatio)
        }
    }

    @Test func areaDecodesEncodesAndSurvivesAttentionUpdates() throws {
        let withArea = #"{"id":"fb_1","title":"Fix banner","createdAt":"2026-12-03T00:00:00Z","area":"  Push Notifications  "}"#
        let decoded = try JSONDecoder().decode(FeedbackThread.self, from: Data(withArea.utf8))
        #expect(decoded.area == "Alerts")
        let encoded = try String(decoding: JSONEncoder().encode(decoded), as: UTF8.self)
        #expect(encoded.contains(#""area":"Alerts""#))
        #expect(decoded.answered().area == "Alerts")
        #expect(decoded.asked().area == "Alerts")

        let legacy = #"{"id":"fb_2","title":"Old row","createdAt":"2026-12-03T00:00:00Z"}"#
        let legacyDecoded = try JSONDecoder().decode(FeedbackThread.self, from: Data(legacy.utf8))
        #expect(legacyDecoded.area == nil)
        let legacyEncoded = try String(decoding: JSONEncoder().encode(legacyDecoded), as: UTF8.self)
        #expect(!legacyEncoded.contains(#""area""#))
    }

    @Test func availableAreasAndGroupingSortAlphabeticallyWithOtherLastAndSupportAliases() {
        let workspacesQueued = thread("fb_1", agent: .init(state: .working, activity: nil, isQueued: true), area: "PR Diff")
        let alertsWorking = thread("fb_2", agent: .init(state: .working, activity: "Testing"), area: "Alerts")
        let alertsIdle = thread("fb_3", agent: .init(state: .idle), area: "notifications")
        let uiIdle = thread("fb_4", agent: .init(state: .idle), area: "UI Polish")
        let explicitOther = thread("fb_5", agent: .init(state: .idle), area: "General")
        let untagged = thread(
            "fb_6",
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            area: nil
        )
        let coordinator = thread("fb_c", agent: .init(state: .working, activity: "Triaging"), area: "Alerts", coordinator: true)

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [coordinator, workspacesQueued, alertsWorking, alertsIdle, uiIdle, explicitOther, untagged],
            builderOnline: true
        )

        // Filter chips sort alphabetically with Other cleanly at the end (combining explicit Other and untagged rows).
        #expect(model.availableAreas.map(\.area.name) == ["Alerts", "UI & Design", "Workspaces", "Other"])
        #expect(model.availableAreas.map(\.activeCount) == [1, 0, 1, 0])
        #expect(model.availableAreas.map(\.totalCount) == [2, 1, 1, 2])

        // Grouped sections sort alphabetically (case-insensitive) with one single trailing Other bucket.
        let groups = model.groupedFeedbackThreads
        #expect(groups.map(\.title) == ["Alerts", "UI & Design", "Workspaces", "Other"])
        #expect(groups[0].threads.map(\.id) == ["fb_2", "fb_3"])
        #expect(groups[0].activeCount == 1)
        #expect(groups[3].area == nil)
        #expect(groups[3].id == "other")
        #expect(groups[3].threads.map(\.id) == ["fb_5", "fb_6"])

        // Filtering by an alias narrows both filteredFeedbackThreads and status counts cleanly.
        model.areaFilter = "pr diff"
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1"])
        #expect(model.count(for: .working) == 1)

        // Filtering by Other includes both untagged and explicitly Other-bucketed threads.
        model.areaFilter = "Other"
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_5", "fb_6"])
        #expect(model.count(for: .needsYou) == 1)
    }

    @Test func untaggedOnlyListHidesAreaFilterBar() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [thread("fb_1", agent: .init(state: .idle), area: nil)],
            builderOnline: true
        )
        #expect(model.availableAreas.isEmpty)
        #expect(model.groupedFeedbackThreads.map(\.title) == ["Other"])
    }

    @Test func collapsibleAreaSectionsToggleStateAndResetScrollAnchorRevision() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        let initialResetRevision = model.listOrderResetRevision

        #expect(!model.isAreaCollapsed("threads"))
        model.toggleAreaCollapsed("Threads")
        #expect(model.isAreaCollapsed("threads"))
        #expect(model.isAreaCollapsed("Threads UI"))
        #expect(model.listOrderResetRevision == initialResetRevision + 1)

        model.toggleAreaCollapsed("threads")
        #expect(!model.isAreaCollapsed("threads"))
        #expect(model.listOrderResetRevision == initialResetRevision + 2)
    }
}
