import FeedbackKit
import Foundation

/// The chats each role starts with, as `FeedbackSamples`: the list and each request's conversation. `DemoWorker`
/// serves them and keeps what you send.
extension DemoRole {
    func samples(now: Date = .now) -> FeedbackSamples {
        let chats = chats
        let list = FeedbackList(
            threads: chats.map {
                let timestamp = $0.age.before(now)
                return FeedbackThread(
                    id: $0.chat.id, title: $0.title, createdAt: timestamp,
                    agent: self == .everyone ? nil : Self.agent(of: $0), shipped: $0.chat.shipped,
                    initialMessage: $0.chat.messages.first?.text, area: $0.area,
                    lastAgentAt: $0.chat.messages.contains { !$0.isJai } ? timestamp : nil,
                    lastSentAt: $0.chat.messages.contains(where: \.isJai) ? timestamp : nil
                )
            },
            builderOnline: true,
            notice: self == .everyone
                ? "Sending opens a public GitHub issue on \(DemoRepo.name), where anyone can read it." : nil
        )
        let byID = Dictionary(uniqueKeysWithValues: chats.map { ($0.chat.id, $0.chat) })
        return FeedbackSamples(
            list: list,
            chat: { id in
                byID[id] ?? FeedbackChat(
                    id: id, messages: [], isWorking: false, activity: nil, problem: nil, costCents: nil,
                    builderOnline: true
                )
            },
            answer: script.answer
        )
    }

    /// The list's state for a seeded chat, as the Worker derives it: queued, working, asking (`needs_you`), or idle.
    private static func agent(of seed: SeedChat) -> FeedbackThreadAgent {
        if seed.isQueued {
            return FeedbackThreadAgent(state: .working, activity: nil, isQueued: true)
        }
        if seed.chat.isWorking {
            return FeedbackThreadAgent(state: .working, activity: seed.chat.activity)
        }
        if seed.asks {
            return FeedbackThreadAgent(state: .needsYou, activity: nil, isQueued: false, asks: true)
        }
        return FeedbackThreadAgent(state: .idle)
    }

    private var chats: [SeedChat] {
        switch self {
        case .owner: [.queued, .working, .merged, .shipped, .failed, .question]
        case .builder: [.reviewing, .pullRequest]
        case .everyone: [.issue]
        }
    }
}

/// A chat the demo starts with, and how long ago it was asked.
private struct SeedChat {
    let title: String
    let area: String?
    let age: Age
    let isQueued: Bool
    let asks: Bool
    let chat: FeedbackChat

    enum Age {
        case minutes(Double)
        case hours(Double)
        case days(Double)

        func before(_ now: Date) -> String {
            let seconds = switch self {
            case .minutes(let count): count * 60
            case .hours(let count): count * 3_600
            case .days(let count): count * 86_400
            }
            return now.addingTimeInterval(-seconds).ISO8601Format()
        }
    }

    init(_ id: String, title: String? = nil, area: String? = nil, age: Age, messages: [(String, String)], isWorking: Bool = false,
         isQueued: Bool = false, asks: Bool = false, activity: String? = nil, problem: String? = nil,
         costCents: Int? = nil, delivery: FeedbackMessageDelivery = .delivered, screenshots: [String: Int] = [:],
         shipped: FeedbackShipped? = nil) {
        let messages = messages.enumerated().map { index, message in
            FeedbackChat.Message(id: "m\(index + 1)", role: message.0, text: message.1)
        }
        self.title = title ?? messages.first?.text ?? id
        self.area = area
        self.age = age
        self.isQueued = isQueued
        self.asks = asks
        chat = FeedbackChat(
            id: id, messages: messages, isWorking: isWorking || isQueued, activity: activity, problem: problem,
            costCents: costCents, builderOnline: true, screenshots: screenshots,
            delivery: Dictionary(uniqueKeysWithValues: messages.filter(\.isJai).map { ($0.id, delivery) }),
            shipped: shipped
        )
    }

    /// Owner: just sent and waiting in the runner queue. Shows compact clock icon + "now" on two lines.
    static let queued = SeedChat(
        "demo-swipe-stutter",
        title: "Fix swipe-to-archive animation stutter",
        area: "Threads",
        age: .minutes(0),
        messages: [
            ("you", "Swiping a note to archive drops frames on older phones."),
        ],
        isQueued: true, delivery: .pending
    )

    /// Owner: building a follow-up after an earlier commit already landed on main (no contradictory "main" chip while
    /// actively building). Multi-paragraph initial request demonstrates preview truncation and inline expand.
    static let working = SeedChat(
        "demo-sync-button",
        title: "Increase sync button tap target",
        area: "Sync",
        age: .minutes(2),
        messages: [
            ("you", "Make the sync button bigger, it's hard to hit when using the app one-handed on the phone.\n\n"
                + "Right now I keep missing the sync icon and tapping the filter button next to it by mistake. "
                + "Could we bump the tap target to at least 44 pt and add a bit more breathing room between the "
                + "toolbar icons so it is easier to reach while walking?"),
            ("agent", "Found it in `SyncBar.swift`: it's 28 pt. Making it 44 pt, the smallest a finger hits reliably."),
        ],
        isWorking: true, activity: "Running the UI tests", costCents: 112, screenshots: ["m1": 1],
        shipped: FeedbackShipped(commits: [
            .init(sha: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", title: "fix(sync): enlarge toolbar tap target",
                  url: URL(string: "\(DemoRepo.url)/commit/a1b2c3d4e5f60718293a4b5c6d7e8f9012345678")!, checks: .success,
                  release: nil),
        ], prs: [])
    )

    /// Owner: merged on main, awaiting next release. Shows green "Merged" status without a duplicate "main" chip.
    static let merged = SeedChat(
        "demo-sort-order",
        title: "Remember last sort order in notes list",
        area: "Threads",
        age: .hours(1),
        messages: [
            ("you", "The notes list resets back to newest first every time I reopen the app."),
            ("agent", "Landed on main: the selected sort order is now persisted across launches."),
        ],
        costCents: 44,
        shipped: FeedbackShipped(commits: [
            .init(sha: "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d", title: "fix(list): persist notes sort order",
                  url: URL(string: "\(DemoRepo.url)/commit/9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d")!, checks: .success,
                  release: nil),
        ], prs: [])
    )

    /// Owner: done and shipped. Short distinct initial request fits without an expand control.
    static let shipped = SeedChat(
        "demo-dark-settings",
        title: "Settings should follow dark mode",
        area: "Settings",
        age: .hours(3),
        messages: [
            ("you", "Settings still shows a bright white background even when the system is in dark mode."),
            ("agent", "Done. Settings follows the system appearance now, and build 41 is on TestFlight."),
            ("you", "Perfect, thanks"),
            ("agent", "Anytime."),
        ],
        costCents: 86,
        shipped: FeedbackShipped(commits: [
            .init(sha: "4f2c9a1e0b7d3c5a8e6f1d2b9c0a7e3f5d8b1c46", title: "fix(settings): follow the system appearance",
                  url: URL(string: "\(DemoRepo.url)/commit/4f2c9a1e0b7d3c5a8e6f1d2b9c0a7e3f5d8b1c46")!, checks: .success,
                  release: .init(tag: "build-41", name: "Build 41", url: URL(string: "\(DemoRepo.url)/releases/tag/build-41")!)),
        ], prs: [])
    )

    /// Owner: the builder Mac never took the message.
    static let failed = SeedChat(
        "demo-export-csv", age: .days(1),
        messages: [("you", "Export my notes as CSV")],
        problem: "This message didn't reach the builder Mac. Send it again to retry.", delivery: .failed
    )

    /// Owner: agent asked a clarifying question and is waiting on a reply.
    static let question = SeedChat(
        "demo-digest-order",
        area: "Alerts",
        age: .days(2),
        messages: [
            ("you", "Group daily digest notes cleanly"),
            ("agent", "Should the digest group notes by folder or by date?"),
        ],
        asks: true, costCents: 24
    )

    /// Builder: the agent is working toward a pull request.
    static let reviewing = SeedChat(
        "demo-haptics", age: .minutes(5),
        messages: [
            ("you", "Add a light haptic when a note saves"),
            ("agent", "On it. The save happens in `NoteStore.commit()`; I'll add the haptic there."),
        ],
        isWorking: true, activity: "Opening a pull request", costCents: 64
    )

    /// Builder: the pull request is open, waiting for an owner.
    static let pullRequest = SeedChat(
        "demo-paywall-typo", age: .hours(6),
        messages: [
            ("you", "Typo on the paywall: \"Unlimted\""),
            ("agent", "Fixed. I opened [pull request #57](\(DemoRepo.url)/pull/57). It ships once an owner merges it."),
        ],
        costCents: 18,
        shipped: FeedbackShipped(commits: [], prs: [
            .init(number: 57, title: "Fix the paywall's typo", url: URL(string: "\(DemoRepo.url)/pull/57")!, state: .open,
                  checks: .pending),
        ])
    )

    /// Everyone else: a public issue, with a comment from the owner on GitHub.
    static let issue = SeedChat(
        "demo-rotate-crash", age: .days(2),
        messages: [
            ("you", "The app crashes when I rotate on the map"),
            ("agent", "I opened [issue #212](\(DemoRepo.url)/issues/212). The app's owners see it there, and their "
                + "comments show up here."),
            ("agent", "**@jai:** Thanks! I can reproduce it, and the fix is in the next build."),
        ]
    )
}
