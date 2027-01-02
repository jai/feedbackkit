import AgentChatKit
import AgentChatLive
import DurableNetworking
import Foundation
import Observation
import SwiftUI

/// Words on their way, shown as sent until the chat has them, with their screenshots as thumbnails.
struct PendingMessage: Equatable, Sendable {
    var text: String
    var screenshots: Int
    var clientRef: String? = nil
    /// The screenshots' JPEGs, shown in the message while it sends.
    var images: [Data] = []
    /// Its videos, shown after the screenshots as the sent message has them.
    var videos: [PendingVideo] = []
}

/// A conversation open on the screen: one started here and not sent yet (or just sent), or one in the list. A new one
/// keeps its route after its first message makes it a thread, so it goes on in place.
enum FeedbackRoute: Hashable, Sendable {
    case new(UUID)
    case thread(String)
    case coordinator

    /// Its draft, screenshots and words on their way.
    var box: String {
        switch self {
        case .new(let id): "new-\(id.uuidString)"
        case .thread(let id): id
        case .coordinator: "coordinator"
        }
    }
}

/// Requests for changes to the app, each a conversation with an agent that makes the change, tests it and ships a
/// build. Keep one for the app's life, so drafts and open chats outlive the screen.
@MainActor
@Observable
public final class FeedbackRequestsModel {
    static let pollInterval: Duration = .seconds(3)
    /// A legacy chat's read while its agent is idle: a host that waits for its handoff reads on until it comes, but
    /// slower, for the battery (#12).
    static let idlePollInterval: Duration = .seconds(15)

    /// How long until a legacy chat is read again: soon while its agent works or a message of the sender's is on its
    /// way, else slower.
    static func pollDelay(working: Bool) -> Duration { working ? pollInterval : idlePollInterval }

    var list = FeedbackList(threads: [], builderOnline: false) {
        didSet {
            guard list != oldValue else { return }
            if !startedUnlisted.isEmpty {
                let listed = Set(list.threads.map(\.id))
                keepStartedUnlisted { !listed.contains($0.key) }
            }
            handleThreadsCorpusChanged()
        }
    }
    /// The list has been read since launch. Until then it is what the device kept, or nothing: whether the builder is
    /// taking work is not known yet, so the list does not say it is offline.
    var hasReadList = false
    /// True while a list read is currently in flight.
    var isLoadingList: Bool { listInbox.isRefreshing }
    /// The list's read (#40), opened on what `keep` has; a new one with each connection (FeedbackListReads.swift).
    var listInbox: Inbox<FeedbackList>
    @ObservationIgnored let keep: FeedbackKeep?
    /// The write of a list changed on the device, for a test to wait on.
    @ObservationIgnored var keeping: Task<Void, Never>?
    var chats: [String: FeedbackChat] = [:]
    var error: String?
    /// Why the list's last read failed, said under its rows only: it keeps nobody from writing in a conversation.
    var listError: String?
    /// Unsent words, one box per conversation (`FeedbackRoute.box`); a chat's and the Coordinator's are kept (#38).
    var drafts: [String: String] = [:] {
        didSet { if drafts != oldValue { draftStore.save(FeedbackDraftStore.kept(drafts)) } }
    }
    /// The words on their way, by box, shown as sent until the chat has them.
    var pending: [String: PendingMessage] = [:]
    /// The thread each new conversation became with its first message.
    private(set) var started: [UUID: String] = [:]
    /// The threads new conversations became here that no list has had yet, with the number of list reads begun when
    /// each was made (`ListReads.begun`). A read begun before then may not have it, nor can the list shown while the
    /// read after the send is on its way: the conversation stays open meanwhile (jai/prhub#231). Each leaves when a
    /// list has it, or when a read begun after it answers without it: then the Worker does not list it. Kept in memory
    /// only, with `started`.
    private(set) var startedUnlisted: [String: Int] = [:]
    /// The persistent Coordinator thread started from this launch before the next list read returns it.
    private(set) var startedCoordinatorID: String? {
        didSet { if startedCoordinatorID != oldValue { handleThreadsCorpusChanged() } }
    }
    /// Active status filter on the individual feedback threads below the pinned Coordinator entry.
    public var statusFilter: FeedbackStatusFilter = .all {
        didSet { if statusFilter != oldValue { invalidateQueryCache(); applyPendingListOrder() } }
    }
    /// Active Feature Area filter (nil shows all areas).
    public var areaFilter: String? = nil {
        didSet {
            if FeedbackArea.normalized(areaFilter)?.lowercased() != FeedbackArea.normalized(oldValue)?.lowercased() {
                invalidateQueryCache()
                applyPendingListOrder()
            }
        }
    }
    /// Groups individual feedback threads under collapsible Feature Area section headers when true.
    public var groupByArea = false {
        didSet { if groupByArea != oldValue { applyPendingListOrder() } }
    }
    /// Collapsed Feature Area section identifiers (lowercase `FeedbackAreaGroup.id`) in `By area` mode.
    public var collapsedAreas: Set<String> = []
    /// Active client-side search query filtering threads by title, Feature Area, or initial message preview.
    public var searchQuery = "" { didSet { handleSearchQueryChange(from: oldValue) } }
    var committedSearchRevision: UInt64 = 0
    var searchClearRevision = 0
    @ObservationIgnored var searchState: FeedbackSearchState
    @ObservationIgnored let searchDebounce: Duration
    var modelChooserState = FeedbackModelChooserState()
    /// Keeps displayed row/section order steady across background refreshes while status badges update live.
    var listPresentation = FeedbackListPresentation()
    /// Incremented on background content updates so the iOS scroll stabilizer verifies anchor stability after layout.
    var listContentRevision = 0
    /// Incremented on intentional user reorders (filter switch, pull-to-refresh, archive, new send) to clear anchors.
    var listOrderResetRevision = 0
    /// Incremented only on live updates that change displayed "Needs you" membership (never on first load or filters).
    var needsYouLiveTransitionRevision = 0
    @ObservationIgnored var isListScrolledDown = false
    @ObservationIgnored var isListScrolling = false
    @ObservationIgnored var isConversationPushed = false
    /// The screenshots in each box, kept with its draft.
    @ObservationIgnored private var attachmentBoxes: [String: ComposerAttachments] = [:]
    /// Which boxes are sending, or have a message waiting in the outbox.
    var sending: Set<String> = []
    /// Where each send waits until the Worker has it (FeedbackOutbox.swift).
    @ObservationIgnored let outbox: Outbox
    @ObservationIgnored var queuedSends: [String: FeedbackQueuedSend] = [:]
    @ObservationIgnored let draftStore: FeedbackDraftStore
    /// Videos up through the system's background session, when the outbox is on disk (FeedbackVideoUploads.swift).
    @ObservationIgnored let videoRoute: FeedbackVideoRoute?
    @ObservationIgnored var videoWaiters: [CheckedContinuation<Void, Never>] = []
    @ObservationIgnored var videoAnswers = 0
    /// The boxes the sample screenshot went into once.
    @ObservationIgnored var seeded: Set<String> = []
    /// Changed only by `connect` (FeedbackConnectionChange.swift), with everything below that belongs to it.
    var client: FeedbackClient
    var connections = 0
    /// Cached state, not a second stream-fed transcript. REST chats are bootstrap/legacy snapshots only.
    var liveChats: [String: LiveChatModel] = [:]
    var liveControls: [String: LiveChatControls] = [:]
    @ObservationIgnored var followers: [String: (id: UUID, task: Task<Void, Never>)] = [:]
    /// What reads the list and when, beside the screen's own reads (FeedbackListReads.swift).
    @ObservationIgnored var listReads = ListReads()
    @ObservationIgnored var bootstrapped: Set<String> = []
    @ObservationIgnored var attempted: [String: FeedbackMessage] = [:]
    /// The videos already up for a box's message, by their file: a send tried again names them, and does not put them
    /// up a second time.
    @ObservationIgnored var uploaded: [String: [URL: MessageVideo]] = [:]
    /// Puts a video where the Worker says and answers the `uri` its message names; a test's own stands in.
    @ObservationIgnored var uploadVideo: (@Sendable (FeedbackVideoFile, String) async throws -> String)?
    /// Makes a video's file ready for the Worker (`FeedbackVideoFile.prepared`).
    @ObservationIgnored var prepareVideo: @Sendable (URL) async throws -> FeedbackVideoFile = {
        try await FeedbackVideoFile.prepared($0)
    }

    func live(for route: FeedbackRoute) -> LiveChatModel? { thread(for: route).flatMap { liveChats[$0] } }
    func controls(for route: FeedbackRoute) -> LiveChatControls? { thread(for: route).flatMap { liveControls[$0] } }

    /// A fresh projection on read, never saved back into `chats` by the stream.
    func chat(for route: FeedbackRoute) -> FeedbackChat? {
        guard let id = thread(for: route) else { return nil }
        guard let live = liveChats[id], live.chat.cursor != nil || live.chat.state != nil else { return chats[id] }
        return FeedbackChat(live: live.chat, id: id, bootstrap: chats[id])
    }

    /// The chats archived on this device (#14): out of the list until unarchived. Nothing changes on the Worker.
    var archived: Set<String> {
        didSet { if archived != oldValue { handleThreadsCorpusChanged() } }
    }
    /// The chats deleted on the Worker that may still be restored, most recently deleted first (#14, FeedbackDeletion.swift).
    var deletedThreads: [FeedbackDeletedThread] = []
    /// Deleted here and not yet left out by a list the Worker answered: a read already under way keeps them out.
    @ObservationIgnored var deletedMask: Set<String> = []
    /// Where each chat deleted here stood in the list, so Restore can show it again before the next read.
    @ObservationIgnored var removedThreads: [String: (thread: FeedbackThread, index: Int)] = [:]
    /// Restored here and not yet listed by the Worker: a read already under way keeps them in.
    @ObservationIgnored var restoredMask: [String: (thread: FeedbackThread, index: Int)] = [:]
    /// Bumped by each delete and restore here: a Recently deleted read that began before one is stale.
    @ObservationIgnored var deletionRevision = 0
    /// Recently deleted is still to be read: the list's next read reads it too.
    @ObservationIgnored var deletedReadPending = false
    var expandedThreads: Set<String> = []
    var unreadState = FeedbackUnreadState()
    @ObservationIgnored let defaults: UserDefaults?
    @ObservationIgnored let selectionStore: FeedbackSelectionStore
    @ObservationIgnored let unreadStore: FeedbackUnreadStore
    @ObservationIgnored let build: String?
    @ObservationIgnored let now: @Sendable () -> Date
    @ObservationIgnored let wait: @Sendable (Duration) async throws -> Void
    static let archivedKey = "FeedbackKit.archivedThreads"

    public convenience init(client: FeedbackClient) { self.init(client: client, keep: .standard()) }

    /// `keep` is where the list waits for the next launch; nil keeps nothing. A host with more than one account gives
    /// each its own (`FeedbackKeep.standard(named:)`).
    public convenience init(client: FeedbackClient, keep: FeedbackKeep?) {
        self.init(client: client, keep: keep, appKey: nil)
    }

    /// `outbox` is where messages wait until the Worker has them (`FeedbackOutbox`); nil keeps them beside `keep`.
    public convenience init(client: FeedbackClient, keep: FeedbackKeep?, outbox: FeedbackOutbox?) {
        self.init(client: client, keep: keep, appKey: nil, outbox: outbox)
    }

    init(
        client: FeedbackClient, defaults: UserDefaults?, build: String? = nil, keep: FeedbackKeep? = nil,
        appKey: String? = nil, keepScope: String? = nil, selectionStore: FeedbackSelectionStore? = nil,
        unreadStore: FeedbackUnreadStore? = nil, outbox: FeedbackOutbox? = nil, draftStore: FeedbackDraftStore? = nil,
        videoUploads: (any FeedbackVideoUploads)? = nil,
        searchEngine: FeedbackSearchEngine? = nil,
        searchDebounce: Duration = .zero,
        now: @escaping @Sendable () -> Date = Date.init,
        wait: @escaping @Sendable (Duration) async throws -> Void = { try await Task.sleep(for: $0) }
    ) {
        self.client = client
        self.defaults = defaults
        let resolvedKeepScope = keepScope ?? keep?.scopeName
        self.selectionStore = selectionStore ?? .make(defaults: defaults, appKey: appKey, keepScope: resolvedKeepScope)
        let resolvedUnreadStore = unreadStore ?? .make(defaults: defaults, appKey: appKey, keepScope: resolvedKeepScope)
        self.unreadStore = resolvedUnreadStore
        unreadState = resolvedUnreadStore.load()
        self.draftStore = draftStore ?? .make(defaults: defaults, appKey: appKey, keepScope: resolvedKeepScope)
        drafts = self.draftStore.load()
        let link = FeedbackOutboxLink()
        let place = outbox ?? .beside(keep)
        self.outbox = FeedbackOutboxLink.outbox(place, link: link, now: now)
        videoRoute = client.samples == nil ? FeedbackVideoRoute.make(place, uploads: videoUploads) : nil
        searchState = FeedbackSearchState(engine: searchEngine ?? FeedbackSearchEngine())
        self.searchDebounce = searchDebounce
        self.build = build
        self.now = now
        self.wait = wait
        self.keep = keep
        listInbox = Self.listInbox(client: client, keep: keep)
        archived = Set(defaults?.stringArray(forKey: Self.archivedKey) ?? [])
        openKeptList()
        if !list.threads.isEmpty {
            scheduleSearchIndexWarm()
        }
        link.model = self
        videoRoute?.uploads.answer { [weak self] uri, _, response in await self?.videoAnswered(uri, response) }
        if client.samples == nil {
            Task { [weak self] in await self?.resumeOutbox() }
        }
    }

    func draft(for box: String) -> String { drafts[box] ?? "" }

    func isSending(_ box: String) -> Bool { sending.contains(box) }

    func attachments(for box: String) -> ComposerAttachments {
        let attachments = attachmentBoxes[box] ?? ComposerAttachments()
        attachmentBoxes[box] = attachments
        attachments.keepsVideos = sendsVideos
        attachments.videoLimit = FeedbackVideoFile.perMessage
        return attachments
    }

    func binding(for box: String) -> Binding<String> {
        Binding(get: { self.drafts[box] ?? "" }, set: { self.drafts[box] = $0.isEmpty ? nil : $0 })
    }

    /// Direct/v2 follows ACP while visible, including idle; legacy connections keep their original read behavior.
    func follow(
        _ route: FeedbackRoute, mode: FeedbackFollowMode = .whileWorking,
        isForeground: Bool = true, isHosted: Bool = false
    ) async {
        guard let thread = thread(for: route) else { return }
        if let direct = client.direct {
            await followLive(thread, configuration: direct, active: isForeground && !isHosted)
            return
        }
        guard isForeground, !isHosted else { return }
        if let samples = client.samples {
            if chats[thread] == nil { chats[thread] = samples.chat(thread) }
            return
        }
        while !Task.isCancelled {
            do {
                let chat = try await client.chat(thread)
                chats[thread] = chat
                error = nil
                chatShows(thread, messages: chat.messages.count, isWorking: chat.isWorking)
            } catch {
                // A read cancelled with its screen's task failed at nothing: the conversation says nothing of it.
                self.error = error.isCancellation ? self.error : error.localizedDescription
            }
            guard mode.keepsReading(chats[thread]) || sending.contains(route.box) else {
                return
            }
            try? await wait(Self.pollDelay(
                working: chats[thread]?.isWorking == true || sending.contains(route.box)
            ))
        }
    }

    private func followLive(_ thread: String, configuration: FeedbackDirect, active: Bool) async {
        let previous = followers[thread]?.task
        previous?.cancel()
        guard active else { return }
        guard configuration.baseURL.scheme?.lowercased() == "https" else {
            error = "Direct feedback requires an HTTPS Worker root."
            return
        }
        let id = UUID()
        let live: LiveChatModel
        if let cached = liveChats[thread] { live = cached }
        else {
            live = configuration.makeLive(thread)
            liveChats[thread] = live
            liveControls[thread] = LiveChatControls(live: live)
        }
        // Follow inline through completion, rather than awaiting a reader inside a cancellation handler:
        // that awaited-reader pattern aborts on the macOS 26 runtime (AgentChatKit a834e3a).
        let (completion, finished) = AsyncStream<Void>.makeStream()
        let task = Task { @MainActor in
            defer { finished.finish() }
            await previous?.value
            guard !Task.isCancelled else { return }
            // One metadata bootstrap; failures do not turn into a REST refresh loop.
            if self.chats[thread] == nil, self.bootstrapped.insert(thread).inserted {
                if let snapshot = try? await self.client.chat(thread) { self.chats[thread] = snapshot }
            }
            guard !Task.isCancelled else { return }
            await live.follow()
        }
        finished.onTermination = { _ in task.cancel() }
        followers[thread] = (id, task)
        watch(live, thread: thread, follower: id)
        for await _ in completion {}
        await task.value
        if followers[thread]?.id == id { followers[thread] = nil }
    }
}

extension FeedbackRequestsModel {
    func recordSent(
        _ chat: FeedbackChat, route: FeedbackRoute, existingThread: String?,
        taken: [ComposerImage], message: FeedbackMessage
    ) async {
        // Once ACP has a snapshot, REST writes must not replace the visible transcript.
        if liveChats[chat.id]?.chat.cursor == nil { chats[chat.id] = chat }
        attempted[route.box] = nil
        videosSent(route.box, taken, in: chat, message)
        if case .new(let id) = route, existingThread == nil {
            if !list.threads.contains(where: { $0.id == chat.id }) { startedUnlisted[chat.id] = listReads.begun }
            started[id] = chat.id
            carryModelSelection(from: route, to: chat.id)
            await refresh(applyingOrder: true)
            // That read began before the Worker had the chat (it joined one under way) or failed: read once more.
            if startedUnlisted[chat.id] != nil { await refresh(applyingOrder: true) }
        } else if case .coordinator = route, existingThread == nil {
            startedCoordinatorID = chat.id
            carryModelSelection(from: route, to: chat.id)
            await refresh(applyingOrder: false)
        } else {
            answered(chat.id)
        }
    }

    /// Keeps the started threads still waiting for a list that `isIncluded` keeps.
    func keepStartedUnlisted(_ isIncluded: ((key: String, value: Int)) -> Bool) {
        let kept = startedUnlisted.filter(isIncluded)
        if kept.count != startedUnlisted.count { startedUnlisted = kept }
    }

    /// `FeedbackSamples`: a send the agent answers a moment later, so a test and a recording see the whole round.
    func sendSample(_ message: FeedbackMessage, thread: String?, route: FeedbackRoute, answer: String)
        async throws {
        try await wait(.milliseconds(600))
        let id = thread ?? "sesn_new_\(list.threads.count)"
        var chat = chats[id] ?? FeedbackChat(
            id: id, messages: [], isWorking: false, activity: nil, problem: nil, costCents: 0, builderOnline: true
        )
        let sent = "\(chat.messages.count + 1)"
        chat.messages.append(.init(id: sent, role: "you", text: message.text, anchor: nil))
        let attached = message.images.count + (message.videos?.count ?? 0)
        if attached > 0 { chat.screenshots[sent] = attached }
        chat.isWorking = true
        chat.activity = "Reading the app"
        chats[id] = chat
        if case .new(let started) = route, thread == nil {
            self.started[started] = id
            carryModelSelection(from: route, to: id)
            list.threads.insert(FeedbackInitialMessage.sampleThread(id: id, text: message.text, createdAt: now().ISO8601Format()), at: 0)
            applyPendingListOrder()
        } else if case .coordinator = route, thread == nil {
            startedCoordinatorID = id
            carryModelSelection(from: route, to: id)
            let coordinator = FeedbackThread(
                id: id, title: "Coordinator", createdAt: now().ISO8601Format(),
                agent: FeedbackThreadAgent(state: .working, activity: "Reading the app"),
                initialMessage: message.text, isCoordinator: true
            )
            list.threads.insert(coordinator, at: 0)
        }
        Task {
            try? await wait(.seconds(3))
            guard var chat = chats[id] else { return }
            chat.messages.append(.init(id: "\(chat.messages.count + 1)", role: "agent", text: answer, anchor: nil))
            chat.isWorking = false
            chat.activity = nil
            chats[id] = chat
        }
    }
}
