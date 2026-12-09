@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Deterministic unit tests for the pre-normalized search index, randomized equivalence against legacy
/// `NSString.range(of: options: [.caseInsensitive, .diacriticInsensitive])`, and strict generation/cancellation
/// ordering so an older slow query can never overwrite a newer result.
@MainActor
struct FeedbackSearchIndexTests {
    private let stamp = "2026-12-07T09:00:00Z"

    @Test func preNormalizedIndexMatchesLegacyFilteringAcrossRandomAndUnicodeInputs() throws {
        var rng = SeededGenerator(seed: 0x5EED_CAFE_1234_5678)
        let threads = Self.randomCorpus(count: 180, using: &rng, stamp: stamp)
        let queries = Self.randomQueries(count: 160, using: &rng)
        let index = try FeedbackSearchIndex.build(from: threads, revision: 1, checkCancellation: false)

        for query in queries {
            let expected = Set(threads.filter { Self.legacyMatches($0, query: query) }.map(\.id))
            let actualIDs = try index.matchingIDs(for: query, checkCancellation: false)
            let actual = actualIDs ?? Set(threads.map(\.id))
            #expect(
                actual == expected,
                "Index mismatch for query \(query.debugDescription): expected \(expected.count), got \(actual.count)"
            )
        }
    }

    @Test func olderSlowQueryNeverOverwritesNewerFastResult() async {
        let gate = QueryGate()
        let engine = FeedbackSearchEngine { query in
            if query == "alpha" {
                await gate.hold(query)
            }
        }
        let model = FeedbackRequestsModel(
            client: FeedbackHTTP().client,
            defaults: nil,
            searchEngine: engine
        )
        model.list = FeedbackList(
            threads: [
                thread("fb_alpha", title: "Alpha search item", area: "Alerts", initialMessage: "First slow query target"),
                thread("fb_beta", title: "Beta layout polish", area: "Settings", initialMessage: "Second fast query target"),
            ],
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()

        // Start a slow query ("alpha") and wait until it is actively suspended inside the background engine.
        model.scheduleInteractiveSearch("alpha")
        await gate.waitUntilHeld("alpha")

        // Supersede with a newer query ("beta") that completes immediately while "alpha" is still paused.
        model.scheduleInteractiveSearch("beta")
        await model.waitForActiveSearch()

        #expect(model.searchQuery == "beta")
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_beta"])
        #expect(model.count(for: .all) == 1)

        // Release the older slow query and yield so any unguarded completion would have run.
        await gate.release("alpha")
        await Task.yield()
        await Task.yield()

        #expect(model.searchQuery == "beta")
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_beta"])
        #expect(model.count(for: .all) == 1)
    }

    @Test func outOfOrderQueryCompletionsAlwaysConvergeToLatestKeystroke() async {
        let gate = QueryGate()
        let engine = FeedbackSearchEngine { query in
            await gate.hold(query)
        }
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil, searchEngine: engine)
        let words = [
            "amber", "beacon", "cascade", "delta", "ember",
            "fjord", "granite", "harbor", "indigo", "juniper",
        ]
        model.list = FeedbackList(
            threads: words.enumerated().map { idx, word in
                thread(
                    "fb_\(idx)",
                    title: "Improve \(word) panel",
                    area: idx % 2 == 0 ? "Alerts" : "Settings",
                    initialMessage: "Details about \(word) handling and layout."
                )
            },
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()

        var rng = SeededGenerator(seed: 0x0BAD_F00D_2026)
        for burst in 0..<8 {
            let sequence = (0..<6).map { words[(burst * 3 + $0) % words.count] }
            await verifyBurstConvergence(sequence, model: model, gate: gate, using: &rng)
        }
    }

    private func verifyBurstConvergence(
        _ sequence: [String],
        model: FeedbackRequestsModel,
        gate: QueryGate,
        using rng: inout SeededGenerator
    ) async {
        for query in sequence {
            model.scheduleInteractiveSearch(query)
            await Task.yield()
        }
        let latest = sequence[sequence.count - 1]
        await gate.waitUntilHeld(latest)
        await gate.release(latest)
        await model.waitForActiveSearch()

        let expected = model.feedbackThreads.filter { Self.legacyMatches($0, query: latest) }.map(\.id)
        #expect(model.searchQuery == latest)
        #expect(model.filteredFeedbackThreads.map(\.id) == expected)

        var older = Array(sequence.dropLast())
        older.shuffle(using: &rng)
        for stale in older {
            await gate.release(stale)
            await Task.yield()
        }
        await gate.releaseAll()
        await Task.yield()

        #expect(model.searchQuery == latest)
        #expect(model.filteredFeedbackThreads.map(\.id) == expected)
    }

    @Test func clearingSearchWhileSlowQueryInFlightPreventsStaleResultResurfacing() async {
        let gate = QueryGate()
        let engine = FeedbackSearchEngine { query in
            await gate.hold(query)
        }
        let model = FeedbackRequestsModel(
            client: FeedbackHTTP().client,
            defaults: nil,
            searchEngine: engine
        )
        model.list = FeedbackList(
            threads: [
                thread("fb_1", title: "Alpha notification", area: "Alerts"),
                thread("fb_2", title: "Beta settings", area: "Settings"),
            ],
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()

        model.scheduleInteractiveSearch("alpha")
        await gate.waitUntilHeld("alpha")

        model.clearSearch()
        #expect(!model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])

        await gate.release("alpha")
        await Task.yield()
        await Task.yield()

        #expect(!model.hasActiveSearchQuery)
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_1", "fb_2"])
    }

    @Test func corpusUpdateDuringInFlightSearchRequeriesAgainstLatestList() async {
        let gate = QueryGate()
        let engine = FeedbackSearchEngine { query in
            await gate.holdOnce(query)
        }
        let model = FeedbackRequestsModel(
            client: FeedbackHTTP().client,
            defaults: nil,
            searchEngine: engine
        )
        model.list = FeedbackList(
            threads: [
                thread("fb_1", title: "Sync icon sizing", area: "Sync"),
                thread("fb_2", title: "Dark mode theme", area: "Settings"),
            ],
            builderOnline: true
        )
        await model.waitForSearchIndexWarm()

        model.scheduleInteractiveSearch("sync")
        await gate.waitUntilHeld("sync")

        // Mutate the corpus while "sync" is suspended on the old revision.
        model.list = FeedbackList(
            threads: [
                thread("fb_3", title: "Sync queue badge", area: "Sync"),
                thread("fb_1", title: "Sync icon sizing", area: "Sync"),
                thread("fb_2", title: "Dark mode theme", area: "Settings"),
            ],
            builderOnline: true
        )
        await gate.release("sync")
        await model.waitForActiveSearch()

        #expect(model.searchQuery == "sync")
        #expect(model.filteredFeedbackThreads.map(\.id) == ["fb_3", "fb_1"])
    }

    private func thread(
        _ id: String,
        title: String,
        area: String? = nil,
        initialMessage: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: stamp,
            thread: nil,
            agent: FeedbackThreadAgent(state: .idle),
            shipped: nil,
            ended: false,
            initialMessage: initialMessage,
            isCoordinator: false,
            area: area
        )
    }
}

private extension FeedbackSearchIndexTests {
    /// Reference implementation of the original `FeedbackSearch.matches` semantics for exact differential checking.
    static func legacyMatches(_ thread: FeedbackThread, query: String) -> Bool {
        let tokens = FeedbackSearch.normalizedQuery(query).split(whereSeparator: \.isWhitespace)
        guard !tokens.isEmpty else {
            return true
        }
        let fields = [
            thread.title,
            FeedbackArea.normalized(thread.area) ?? thread.area,
            thread.initialMessage,
        ].compactMap { $0 }
        return tokens.allSatisfy { token in
            fields.contains { field in
                field.range(of: token, options: [.caseInsensitive, .diacriticInsensitive]) != nil
            }
        }
    }

    static func randomCorpus(
        count: Int,
        using rng: inout SeededGenerator,
        stamp: String
    ) -> [FeedbackThread] {
        let fragments = [
            "café", "CAFÉ", "cafe\u{0301}", "naïve", "résumé", "Ångström", "Über",
            "große", "STRASSE", "ﬁle", "ﬃ", "İstanbul", "istanbul",
            "Crème brûlée", "44 pt", "toolbar", "sync-button", "scroll_view",
            "pull-to-refresh", "keyboard", "filter", "alert", "badge",
            "“quoted”", "don’t", "em—dash", "ellipsis…", "bullet•point",
            "日本語テスト", "デスト", "中文测试", "ทดสอบภาษาไทย", "เก้า",
            "한글", "\u{1112}\u{1161}\u{11AB}", "👨‍👩‍👧‍👦", "🚀", "notes", "CSV",
        ]
        let areas: [String?] = [
            nil, "", "  ", "Alerts", "Sync", "Settings", "Threads", "Workspaces",
            "UI & Design", "Release & CI", "Feedback", "Other", "dark mode", "custom-bucket",
        ]
        return (0..<count).map { idx in
            let titleParts = (0..<Int.random(in: 2...5, using: &rng)).map { _ in
                fragments[Int.random(in: 0..<fragments.count, using: &rng)]
            }
            let bodyParts = (0..<Int.random(in: 3...9, using: &rng)).map { _ in
                fragments[Int.random(in: 0..<fragments.count, using: &rng)]
            }
            let hasBody = Int.random(in: 0...4, using: &rng) != 0
            return FeedbackThread(
                id: "rand_\(idx)",
                title: titleParts.joined(separator: " "),
                createdAt: stamp,
                thread: nil,
                agent: FeedbackThreadAgent(state: .idle),
                shipped: nil,
                ended: false,
                initialMessage: hasBody ? bodyParts.joined(separator: " ") : nil,
                isCoordinator: false,
                area: areas[Int.random(in: 0..<areas.count, using: &rng)]
            )
        }
    }

    static func randomQueries(count: Int, using rng: inout SeededGenerator) -> [String] {
        let needles = [
            "", "   ", "\n\t ",
            "cafe", "CAFE", "café", "cafe\u{0301}", "naive", "angstrom", "uber",
            "s", "ss", "ß", "fi", "f", "i", "istanbul", "İ",
            "44", "pt", "sync", "stability", "alerts", "settings", "ui", "other",
            "—", "…", "’", "“quoted”", "テスト", "デスト", "中文", "ภาษา", "ก",
            "한", "👨", "👨‍👩‍👧‍👦", "🚀", "nomatch-xyz", "toolbar", "keyboard",
        ]
        var queries: [String] = [
            "", "   ", "CAFE", "große", "s", "ss", "ß", "fi", "f", "stability",
            "cafe 44", "settings dark", "“quoted” —", "中文 テスト", "👨 🚀",
        ]
        while queries.count < count {
            let tokenCount = Int.random(in: 1...3, using: &rng)
            let tokens = (0..<tokenCount).map { _ in
                needles[Int.random(in: 0..<needles.count, using: &rng)]
            }
            queries.append(tokens.joined(separator: " "))
        }
        return queries
    }
}

private struct SeededGenerator: RandomNumberGenerator {
    private var state: UInt64

    init(seed: UInt64) {
        state = seed
    }

    mutating func next() -> UInt64 {
        state &+= 0x9E37_79B9_7F4A_7C15
        var value = state
        value = (value ^ (value >> 30)) &* 0xBF58_476D_1CE4_E5B9
        value = (value ^ (value >> 27)) &* 0x94D0_49BB_1331_11EB
        return value ^ (value >> 31)
    }
}

/// Deterministic coordination gate for pausing and releasing off-main search queries in arbitrary orders without
/// relying on wall-clock sleeps.
private actor QueryGate {
    private var heldContinuations: [String: [CheckedContinuation<Void, Never>]] = [:]
    private var heldWaiters: [String: [CheckedContinuation<Void, Never>]] = [:]
    private var heldOnceQueries: Set<String> = []

    func hold(_ query: String) async {
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            heldContinuations[query, default: []].append(continuation)
            let waiters = heldWaiters.removeValue(forKey: query) ?? []
            for waiter in waiters {
                waiter.resume()
            }
        }
    }

    func holdOnce(_ query: String) async {
        guard heldOnceQueries.insert(query).inserted else {
            return
        }
        await hold(query)
    }

    func waitUntilHeld(_ query: String) async {
        if let existing = heldContinuations[query], !existing.isEmpty {
            return
        }
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            if let existing = heldContinuations[query], !existing.isEmpty {
                continuation.resume()
            } else {
                heldWaiters[query, default: []].append(continuation)
            }
        }
    }

    func release(_ query: String) {
        let pending = heldContinuations.removeValue(forKey: query) ?? []
        for continuation in pending {
            continuation.resume()
        }
    }

    func releaseAll() {
        let all = heldContinuations.values.flatMap { $0 }
        heldContinuations.removeAll()
        for continuation in all {
            continuation.resume()
        }
    }
}
