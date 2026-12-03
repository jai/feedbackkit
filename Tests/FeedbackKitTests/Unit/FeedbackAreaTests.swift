@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Feature Area normalization, SF Symbol selection, filtering, active-agent summaries, group-by-area ordering,
/// and backward-compatible wire encoding/decoding.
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

    @Test func areaNormalizationAndSymbolMappingHandleKnownAndCustomAreas() {
        #expect(FeedbackArea.normalized("  PR   Diff \n") == "PR Diff")
        #expect(FeedbackArea.normalized("   ") == nil)
        #expect(FeedbackArea.normalized(nil) == nil)

        #expect(FeedbackArea(name: "Alerts").symbolName == "bell.badge.fill")
        #expect(FeedbackArea(name: "Workspaces").symbolName == "folder.fill")
        #expect(FeedbackArea(name: "Questions").symbolName == "questionmark.bubble.fill")
        #expect(FeedbackArea(name: "Threads").symbolName == "bubble.left.and.bubble.right.fill")
        #expect(FeedbackArea(name: "PR Diff").symbolName == "doc.text.magnifyingglass")
        #expect(FeedbackArea(name: "Ask AI").symbolName == "sparkles")
        #expect(FeedbackArea(name: "Custom Area").symbolName == "tag.fill")
        #expect(FeedbackArea(name: "PR Diff").accessibilityKey == "pr-diff")
    }

    @Test func areaDecodesEncodesAndSurvivesAttentionUpdates() throws {
        let withArea = #"{"id":"fb_1","title":"Fix banner","createdAt":"2026-12-03T00:00:00Z","area":"  Alerts  "}"#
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

    @Test func availableAreasAndGroupingSurfaceActiveBuildersFirstAndFilterCleanly() {
        let alertsWorking = thread("fb_1", agent: .init(state: .working, activity: "Testing"), area: "Alerts")
        let alertsIdle = thread("fb_2", agent: .init(state: .idle), area: "alerts")
        let diffQueued = thread("fb_3", agent: .init(state: .working, activity: nil, isQueued: true), area: "PR Diff")
        let workspacesIdle = thread("fb_4", agent: .init(state: .idle), area: "Workspaces")
        let untagged = thread("fb_5", agent: .init(state: .needsYou), area: nil)
        let coordinator = thread("fb_c", agent: .init(state: .working, activity: "Triaging"), area: "Alerts", coordinator: true)

        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        model.list = FeedbackList(
            threads: [coordinator, alertsWorking, alertsIdle, diffQueued, workspacesIdle, untagged],
            builderOnline: true
        )

        // Active-agent areas appear first (Alerts has 1 active + 2 total; PR Diff has 1 active + 1 total; Workspaces has 0 active).
        #expect(model.availableAreas.map(\.area.name) == ["Alerts", "PR Diff", "Workspaces"])
        #expect(model.availableAreas.map(\.activeCount) == [1, 1, 0])
        #expect(model.availableAreas.map(\.totalCount) == [2, 1, 1])

        // Grouping places active areas ahead of idle areas and untagged threads last under "General".
        let groups = model.groupedFeedbackThreads
        #expect(groups.map(\.title) == ["Alerts", "PR Diff", "Workspaces", "General"])
        #expect(groups[0].threads.map(\.id) == ["fb_1", "fb_2"])
        #expect(groups[0].activeCount == 1)
        #expect(groups[3].area == nil)
        #expect(groups[3].threads.map(\.id) == ["fb_5"])

        // Filtering by area narrows both filteredFeedbackThreads and status counts cleanly.
        model.areaFilter = "alerts"
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
        #expect(model.count(for: .all) == 2)
        #expect(model.count(for: .working) == 1)
        model.statusFilter = .working
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1"])
    }
}
