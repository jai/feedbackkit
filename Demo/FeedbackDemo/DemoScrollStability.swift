import FeedbackKit
import Foundation

/// Deterministic multi-page feedback fixture for iOS Simulator scroll-stability regression tests (`-DemoScrollStability`).
/// Mutates row statuses, shipped chips, active-area counts, and server order on demand so UI tests can verify zero
/// unexpected scroll jumps both mid-scroll and after popping back from a conversation.
actor DemoScrollStabilityWorker: FeedbackConnection {
    private let repoURL = URL(string: "https://github.com/example/notes-app")!
    private var step = 0
    private var list: FeedbackList
    private var chats: [String: FeedbackChat]

    init(now: Date = .now) {
        let threads = Self.seeds.map { $0.makeThread(now: now) }
        list = FeedbackList(threads: threads, builderOnline: true)
        chats = Dictionary(uniqueKeysWithValues: Self.seeds.map { ($0.id, $0.makeChat()) })
    }

    /// Advances the scripted server mutation: flips statuses above & at the mid-list anchor, adds shipped chips (height
    /// change), flips active counts across areas (`Sync` idle, `Settings` active), reorders a row upward, and prepends
    /// a newly arrived feedback thread.
    func triggerNextLiveMutation() {
        step += 1
        let merged = makeShipped(sha: "11223344556677889900aabbccddeeff00112233", title: "fix: live update \(step)", release: nil)
        let released = makeShipped(
            sha: "aabbccddeeff0011223344556677889900112233",
            title: "fix: released update \(step)",
            release: .init(tag: "build-52", name: "Build 52", url: repoURL.appending(path: "releases/tag/build-52"))
        )

        var nextThreads = list.threads.map { mutatedThread($0, merged: merged, released: released) }
        if let index = nextThreads.firstIndex(where: { $0.id == "stab-14" }) {
            let promoted = nextThreads.remove(at: index)
            nextThreads.insert(promoted, at: 0)
        }
        if step == 1, !nextThreads.contains(where: { $0.id == "stab-new-1" }) {
            insertArrivedThread(into: &nextThreads)
        }
        list = FeedbackList(threads: nextThreads, builderOnline: true)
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

    private func makeShipped(sha: String, title: String, release: FeedbackShipped.Release?) -> FeedbackShipped {
        FeedbackShipped(commits: [
            .init(sha: sha, title: title, url: repoURL.appending(path: "commit/\(sha)"), checks: .success, release: release),
        ], prs: [])
    }

    private func mutatedThread(
        _ thread: FeedbackThread,
        merged: FeedbackShipped,
        released: FeedbackShipped
    ) -> FeedbackThread {
        switch thread.id {
        case "stab-01":
            let nextAgent = step % 2 == 1
                ? FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
                : FeedbackThreadAgent(state: .idle)
            return replacing(thread, agent: nextAgent, shipped: released)
        case "stab-02", "stab-03":
            return replacing(thread, agent: .init(state: .idle), shipped: merged)
        case "stab-04":
            let nextAgent = step % 2 == 1
                ? FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
                : FeedbackThreadAgent(state: .working, activity: "Building")
            return replacing(thread, agent: nextAgent, shipped: thread.shipped)
        case "stab-09":
            let nextAgent = step % 2 == 1
                ? FeedbackThreadAgent(state: .idle)
                : FeedbackThreadAgent(state: .working, activity: "Verifying")
            let nextShipped = step % 2 == 1 ? merged : thread.shipped
            return replacing(thread, agent: nextAgent, shipped: nextShipped)
        case "stab-14":
            return replacing(thread, agent: .init(state: .working, activity: "Building"), shipped: thread.shipped)
        default:
            return thread
        }
    }

    private func replacing(
        _ thread: FeedbackThread,
        agent: FeedbackThreadAgent,
        shipped: FeedbackShipped?
    ) -> FeedbackThread {
        FeedbackThread(
            id: thread.id, title: thread.title, createdAt: thread.createdAt, thread: thread.thread,
            agent: agent, shipped: shipped, ended: false, initialMessage: thread.initialMessage,
            isCoordinator: false, area: thread.area
        )
    }

    private func insertArrivedThread(into threads: inout [FeedbackThread]) {
        let arrived = FeedbackThread(
            id: "stab-new-1",
            title: "Add offline sync indicator",
            createdAt: Date.now.ISO8601Format(),
            thread: nil,
            agent: .init(state: .working, activity: nil, isQueued: true),
            shipped: nil,
            ended: false,
            initialMessage: "Show an offline pill when background sync pauses.",
            isCoordinator: false,
            area: "Sync"
        )
        threads.insert(arrived, at: 0)
        chats[arrived.id] = FeedbackChat(
            id: arrived.id,
            messages: [.init(id: "m1", role: "you", text: "Show an offline pill when background sync pauses.")],
            isWorking: true,
            activity: "Queued",
            problem: nil,
            costCents: 0,
            builderOnline: true
        )
    }
}

private extension DemoScrollStabilityWorker {
    struct Seed {
        let id: String
        let title: String
        let area: String
        let minutesAgo: Double
        let agent: FeedbackThreadAgent
        let message: String

        func makeThread(now: Date) -> FeedbackThread {
            FeedbackThread(
                id: id, title: title, createdAt: now.addingTimeInterval(-minutesAgo * 60).ISO8601Format(),
                thread: nil, agent: agent, shipped: nil, ended: false,
                initialMessage: message, isCoordinator: false, area: area
            )
        }

        func makeChat() -> FeedbackChat {
            FeedbackChat(
                id: id,
                messages: [
                    .init(id: "m1", role: "you", text: message),
                    .init(id: "m2", role: "agent", text: "Looking into \(title.lowercased())."),
                ],
                isWorking: agent.state == .working,
                activity: agent.activity,
                problem: nil,
                costCents: 35,
                builderOnline: true
            )
        }
    }

    static let seeds: [Seed] = [
        Seed(
            id: "stab-01", title: "Batch archive gesture responsiveness", area: "Sync", minutesAgo: 2,
            agent: .init(state: .working, activity: "Running UI tests"),
            message: "Swiping quickly through multiple rows should never drop frames or stutter."
        ),
        Seed(
            id: "stab-02", title: "Clarify weekly summary digest cadence", area: "Alerts", minutesAgo: 8,
            agent: .init(state: .needsYou, activity: nil, isQueued: false, asks: true),
            message: "Should the weekly digest summarize folders individually or all together?"
        ),
        Seed(
            id: "stab-03", title: "Preserve cursor after markdown paste", area: "Threads", minutesAgo: 15,
            agent: .init(state: .working, activity: "Updating editor"),
            message: "Pasting a markdown link moves the cursor to the end of the paragraph."
        ),
        Seed(
            id: "stab-04", title: "Support custom reminder snooze presets", area: "Alerts", minutesAgo: 24,
            agent: .init(state: .idle),
            message: "Add 20-minute and tomorrow-morning snooze presets to reminder alerts."
        ),
        Seed(
            id: "stab-05", title: "Improve offline attachment retry badge", area: "Sync", minutesAgo: 36,
            agent: .init(state: .idle),
            message: "Show a clearer status when an attachment is queued waiting for connectivity."
        ),
        Seed(
            id: "stab-06", title: "Remember collapsed folder disclosure state", area: "Threads", minutesAgo: 48,
            agent: .init(state: .idle),
            message: "Keep folders collapsed across relaunches instead of expanding every section."
        ),
        Seed(
            id: "stab-07", title: "Add compact density option for tablets", area: "Settings", minutesAgo: 65,
            agent: .init(state: .idle),
            message: "Let tablet users choose between standard and compact list row spacing."
        ),
        Seed(
            id: "stab-08", title: "Highlight matching text in quick search", area: "Threads", minutesAgo: 82,
            agent: .init(state: .idle),
            message: "Bold the matched query words inside search preview snippets."
        ),
        Seed(
            id: "stab-09", title: "Refine keyboard shortcut hints", area: "Settings", minutesAgo: 110,
            agent: .init(state: .working, activity: "Building overlay"),
            message: "Keyboard shortcuts should show hints on long press."
        ),
        Seed(
            id: "stab-10", title: "Export filtered notes to Markdown zip", area: "Settings", minutesAgo: 140,
            agent: .init(state: .idle),
            message: "Exporting only the active filter tag saves time when sharing project notes."
        ),
        Seed(
            id: "stab-11", title: "Pin favorite templates to top of picker", area: "Threads", minutesAgo: 180,
            agent: .init(state: .idle),
            message: "Let users pin two or three frequently used templates above the rest."
        ),
        Seed(
            id: "stab-12", title: "Sync draft audio notes over Wi-Fi only", area: "Sync", minutesAgo: 220,
            agent: .init(state: .idle),
            message: "Add a setting to defer large audio draft uploads until Wi-Fi is available."
        ),
        Seed(
            id: "stab-13", title: "Reduce notification grouping delay", area: "Alerts", minutesAgo: 260,
            agent: .init(state: .idle),
            message: "Deliver grouped reminder alerts promptly without waiting for a full batch."
        ),
        Seed(
            id: "stab-14", title: "Restore split pane width on relaunch", area: "Settings", minutesAgo: 310,
            agent: .init(state: .idle),
            message: "Remember the sidebar divider position between sessions."
        ),
    ]
}
