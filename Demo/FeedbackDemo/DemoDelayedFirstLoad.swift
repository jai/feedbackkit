import FeedbackKit
import Foundation

/// Deterministic delayed mock Worker for cold first-visit UI regression tests (`-DemoDelayedFirstLoad`).
/// Delays the first `/feedback` list read so tests can verify loading, immediate population without leaving the screen,
/// genuine empty states, and retry recovery after a failed first fetch.
actor DemoDelayedFirstLoadWorker: FeedbackConnection {
    enum Mode: Sendable {
        case loaded
        case empty
        case failOnce
    }

    private let mode: Mode
    private let delay: Duration
    private let firstReadGate: DemoFirstLoadGate?
    private let list: FeedbackList
    private let chats: [String: FeedbackChat]
    private var listAttempts = 0

    /// With `holdsFirstRead`, the first list read waits for `DemoFirstLoadGate` instead of `delay`: a test that asserts
    /// the loading state releases it once it has seen it.
    init(mode: Mode, delay: Duration? = nil, holdsFirstRead: Bool = false, now: Date = .now) {
        self.mode = mode
        self.delay = delay ?? (mode == .loaded ? .milliseconds(3_500) : .milliseconds(700))
        // Touch the gate now, at launch, so it listens before any loading state can show.
        firstReadGate = holdsFirstRead ? DemoFirstLoadGate.shared : nil
        let threads = Self.makeThreads(now: now)
        list = FeedbackList(threads: mode == .empty ? [] : threads, builderOnline: true)
        chats = Dictionary(uniqueKeysWithValues: threads.map { thread in
            (
                thread.id,
                FeedbackChat(
                    id: thread.id,
                    messages: [
                        .init(id: "m1", role: "you", text: thread.initialMessage ?? thread.title),
                        .init(id: "m2", role: "agent", text: "Working on \(thread.title.lowercased())."),
                    ],
                    isWorking: thread.agent?.state == .working,
                    activity: thread.agent?.activity,
                    problem: nil,
                    costCents: 25,
                    builderOnline: true
                )
            )
        })
    }

    func read<Answer: Decodable & Sendable>(_ path: String, as type: Answer.Type) async throws -> Answer {
        let parts = path.split(separator: "/")
        if parts.count > 1 {
            let id = String(parts[1])
            guard let chat = chats[id], let answer = chat as? Answer else {
                throw DemoWorkerError.notFound
            }
            return answer
        }
        listAttempts += 1
        if listAttempts == 1, let firstReadGate {
            await firstReadGate.wait()
        } else {
            try await Task.sleep(for: delay)
        }
        if mode == .failOnce, listAttempts == 1 {
            throw URLError(.timedOut)
        }
        guard let answer = list as? Answer else {
            throw DemoWorkerError.unexpectedAnswer
        }
        return answer
    }

    func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
        _ path: String, _ body: Body, as type: Answer.Type
    ) async throws -> Answer {
        throw DemoWorkerError.unexpectedAnswer
    }

    private static func makeThreads(now: Date) -> [FeedbackThread] {
        [
            makeThread(
                id: "cold-coord", title: "Coordinator", createdAt: now.addingTimeInterval(-3_600),
                agent: FeedbackThreadAgent(state: .idle),
                message: "Share ideas or questions for the app here.", isCoordinator: true
            ),
            makeThread(
                id: "cold-01", title: "Confirm reminder digest schedule", createdAt: now.addingTimeInterval(-600),
                agent: FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true),
                message: "Should the daily reminder digest send at 8 AM or 9 AM?", area: "Alerts"
            ),
            makeThread(
                id: "cold-02", title: "Keep sidebar width across relaunches", createdAt: now.addingTimeInterval(-1_800),
                agent: FeedbackThreadAgent(state: .working, activity: "Updating layout"),
                message: "Remember the resized sidebar width the next time the app opens.", area: "UI & Design"
            ),
            makeThread(
                id: "cold-03", title: "Follow system appearance in settings", createdAt: now.addingTimeInterval(-7_200),
                agent: FeedbackThreadAgent(state: .idle), shipped: sampleShipped,
                message: "Sync the settings screen automatically with system dark mode.", area: "Settings"
            ),
        ]
    }

    private static var sampleShipped: FeedbackShipped {
        let repoURL = URL(string: "https://github.com/example/notes-app")!
        return FeedbackShipped(
            commits: [
                .init(
                    sha: "11223344556677889900aabbccddeeff00112233",
                    title: "fix(settings): sync theme preference",
                    url: repoURL.appending(path: "commit/11223344556677889900aabbccddeeff00112233"),
                    checks: .success,
                    release: nil
                ),
            ],
            prs: []
        )
    }

    private static func makeThread(
        id: String,
        title: String,
        createdAt: Date,
        agent: FeedbackThreadAgent,
        shipped: FeedbackShipped? = nil,
        message: String,
        isCoordinator: Bool = false,
        area: String? = nil
    ) -> FeedbackThread {
        FeedbackThread(
            id: id,
            title: title,
            createdAt: createdAt.ISO8601Format(),
            thread: nil,
            agent: agent,
            shipped: shipped,
            ended: false,
            initialMessage: message,
            isCoordinator: isCoordinator,
            area: area
        )
    }
}
