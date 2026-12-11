import FeedbackKit
import Foundation
import Observation

/// Which Feedback the demo shows: one mock Worker and model per role, kept so drafts and sent chats survive a switch,
/// or the real Worker when the hidden setting is on.
@MainActor
@Observable
final class DemoState {
    var role: DemoRole = .owner
    private(set) var live: LiveWorker
    private let models: [DemoRole: FeedbackRequestsModel]
    private var fixtureModel: FeedbackRequestsModel?
    private var scrollStabilityWorker: DemoScrollStabilityWorker?
    private var scrollStabilityModel: FeedbackRequestsModel?
    private var delayedFirstLoadModel: FeedbackRequestsModel?
    var directError: String?
    private var liveModel: FeedbackRequestsModel?

    init(live: LiveWorker = .load()) {
        DemoStderr.discardIfRequested()
        DemoLaunchProbe.mark("state-init-start")
        self.live = live
        // Each launch of the demo starts with no list kept from the one before: its UI tests count on what they see.
        FeedbackKeep.standard()?.clear()
        let resetSavedSelection = ProcessInfo.processInfo.arguments.contains("-DemoResetSavedSelection")
        models = Dictionary(uniqueKeysWithValues: DemoRole.allCases.map { role in
            let model = FeedbackRequestsModel(client: FeedbackClient(connection: DemoWorker(role: role)))
            model.clearUnreadState()
            if resetSavedSelection {
                model.clearSavedSelection()
            }
            return (role, model)
        })
        liveModel = Self.model(for: live)
        let args = ProcessInfo.processInfo.arguments
        if let scenario = ProcessInfo.processInfo.environment["FEEDBACKKIT_LIVE_FIXTURE"] {
            fixtureModel = DemoLiveFixture.model(scenario: scenario)
        } else if args.contains("-DemoDelayedFirstLoad") {
            let mode: DemoDelayedFirstLoadWorker.Mode = if args.contains("-DemoDelayedEmptyList") {
                .empty
            } else if args.contains("-DemoDelayedFailOnce") {
                .failOnce
            } else {
                .loaded
            }
            let worker = DemoDelayedFirstLoadWorker(mode: mode, holdsFirstRead: args.contains("-DemoHoldFirstLoad"))
            delayedFirstLoadModel = FeedbackRequestsModel(client: FeedbackClient(connection: worker), keep: nil)
        } else if args.contains("-DemoScrollStability") {
            let worker = DemoScrollStabilityWorker()
            scrollStabilityWorker = worker
            scrollStabilityModel = FeedbackRequestsModel(client: FeedbackClient(connection: worker))
        }
        DemoLaunchProbe.mark("state-init-done")
    }

    /// True when running the scripted scroll-stability UI test scenario (`-DemoScrollStability`).
    var isScrollStabilityMode: Bool { scrollStabilityWorker != nil }

    /// True when running the delayed cold first-load scenario (`-DemoDelayedFirstLoad`).
    var isDelayedFirstLoadMode: Bool { delayedFirstLoadModel != nil }

    /// Replaces `delayedFirstLoadModel` with a fresh model (simulating async auth/connection upgrade on a host app).
    func swapDelayedFirstLoadModel() {
        let worker = DemoDelayedFirstLoadWorker(mode: .loaded, delay: .milliseconds(400))
        delayedFirstLoadModel = FeedbackRequestsModel(client: FeedbackClient(connection: worker), keep: nil)
    }

    /// Triggers a scripted background status/order mutation and refreshes the model, simulating a live poll.
    func triggerScrollStabilityLiveUpdate() async {
        guard let worker = scrollStabilityWorker, let model = scrollStabilityModel else { return }
        await worker.triggerNextLiveMutation()
        await model.refresh()
    }

    /// The live Worker's root while the setting is on.
    var liveURL: URL? { live.baseURL }

    var needsDirectConnection: Bool {
        fixtureModel == nil && delayedFirstLoadModel == nil && scrollStabilityModel == nil
            && live.isDirect && live.baseURL != nil && liveModel == nil
    }

    /// What `FeedbackRequestsView` shows.
    var model: FeedbackRequestsModel {
        fixtureModel ?? delayedFirstLoadModel ?? scrollStabilityModel ?? liveModel ?? models[role]!
    }

    /// A new key gives `FeedbackRequestsView` a fresh screen.
    var modelKey: String { live.baseURL.map { "live-\($0.absoluteString)-\(liveModel != nil)" } ?? role.rawValue }

    func apply(_ settings: LiveWorker) {
        settings.save()
        live = settings
        liveModel = Self.model(for: settings)
        directError = nil
    }

    /// Resolve the explicit `/v2` root supplied by the sample token endpoint, then use the public direct API.
    func resolveDirect() async {
        guard fixtureModel == nil, live.isDirect, let backend = live.baseURL else { return }
        let settings = live
        let source = TokenSource(backend: backend, signIn: settings.token)
        do {
            let issued = try await source.token()
            guard issued.root.lastPathComponent == "v2" else { throw URLError(.badURL) }
            guard live == settings else { return }
            liveModel = FeedbackRequestsModel(client: FeedbackClient(direct: FeedbackDirect(
                baseURL: issued.root.deletingLastPathComponent(), token: { renew in
                    try await source.token(renew: renew).token
                }
            )))
        } catch {
            guard live == settings else { return }
            directError = "Could not connect to direct feedback. Check the Worker setting."
        }
    }

    /// The real Worker over `URLSession`, with the token as its bearer.
    private static func model(for live: LiveWorker) -> FeedbackRequestsModel? {
        guard let url = live.baseURL else {
            return nil
        }
        let token = live.token
        if live.isDirect { return nil }
        return FeedbackRequestsModel(client: FeedbackClient(baseURL: { url }, bearer: { token }))
    }
}
