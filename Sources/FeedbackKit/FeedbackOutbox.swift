import AgentChatLive
import DurableNetworking
import Foundation

/// Where a `FeedbackRequestsModel` keeps the messages on their way (#38): each send is saved there before it goes,
/// and a DurableNetworking `Outbox` sends it, and again with backoff, until the Worker has it, refuses it, or it is a
/// day old. Its `client_ref` is the idempotency key, so a repeat lands once. A failed try, the app leaving and a kill
/// lose nothing.
///
/// The host gives the place; the model builds the `Outbox` there, since only it can send through its connection. A
/// model made without one keeps its outbox beside its `FeedbackKeep`: `outbox.json` next to `list.json`, so each
/// account has its own; with no keep on disk it keeps it in memory.
public struct FeedbackOutbox: Sendable {
    /// Nil keeps it in memory: it retries while the app runs, and a kill loses it.
    let file: URL?
    let backoff: OutboxBackoff

    /// Keeps to one file, made with its folder at the first send.
    public init(file: URL, backoff: OutboxBackoff = OutboxBackoff()) {
        self.file = file
        self.backoff = backoff
    }

    private init(memoryWith backoff: OutboxBackoff) {
        file = nil
        self.backoff = backoff
    }

    /// Retries while the app runs; nothing is written, so a kill loses what waits.
    public static var memory: FeedbackOutbox {
        FeedbackOutbox(memoryWith: OutboxBackoff())
    }

    /// In Application Support beside `FeedbackKeep.standard(named:)`: `FeedbackKit/<name>/outbox.json`.
    public static func standard(named name: String = "default") -> FeedbackOutbox? {
        FeedbackKeep.standard(named: name).map(beside)
    }

    /// Beside a keep's list on disk; in memory for a keep of closures or none.
    static func beside(_ keep: FeedbackKeep?) -> FeedbackOutbox {
        guard let folder = keep?.store?.directory else {
            return .memory
        }
        return FeedbackOutbox(file: folder.appending(path: "outbox.json"))
    }

    /// What waits goes, unsent: an account signed out. Call it once that account's model is gone.
    public func clear() {
        // apple-lint: allow no-main-thread-sync-io: one small file, at sign-out
        file.map { try? FileManager.default.removeItem(at: $0) }
    }
}

/// What came of a send the outbox holds, for the `send` that waits on its first try.
enum FeedbackSendOutcome: Sendable {
    case sent(FeedbackChat)
    /// It failed in a way that may pass, or waits for its video: it stays queued and goes again by itself. The
    /// words say which.
    case waiting(String)
    case refused(String)
}

/// A send this launch made: what to put back if it is refused, and who waits on its first try.
struct FeedbackQueuedSend {
    let route: FeedbackRoute
    let thread: String?
    let text: String
    let taken: [ComposerImage]
    let message: FeedbackMessage
    var waiter: CheckedContinuation<FeedbackSendOutcome, Never>?
    /// The first try ended before `send` waited on it.
    var early: FeedbackSendOutcome?
    /// The first try's outcome went to `send`; later ones finish the message here.
    var answered = false
}

extension FeedbackSendOutcome {
    var isWaiting: Bool {
        if case .waiting = self { true } else { false }
    }
}

/// The outbox's way back to its model: the model owns the outbox, so the outbox holds it weakly.
@MainActor
final class FeedbackOutboxLink {
    weak var model: FeedbackRequestsModel?

    func attempt(_ item: OutboxItem) async -> OutboxVerdict {
        guard let model else {
            return .retry("no model")
        }
        return await model.attempt(item)
    }

    func rejected(_ item: OutboxItem, _ why: String) {
        model?.settle(item.id, lane: item.lane, .refused(why))
    }

    static func outbox(
        _ place: FeedbackOutbox, link: FeedbackOutboxLink, now: @escaping @Sendable () -> Date
    ) -> Outbox {
        var hooks = Outbox.Hooks()
        hooks.rejected = { item, why in await link.rejected(item, why) }
        return Outbox(file: place.file, backoff: place.backoff, hooks: hooks, now: now) { item in
            await link.attempt(item)
        }
    }
}

extension FeedbackRequestsModel {
    /// What the composer says while a message waits in the outbox for a network.
    static let waitingToSend = "Not sent yet. It sends by itself when the connection is back."
    static let sendRetryNotice = "Feedback is queued and will retry automatically."

    /// Saves the message in the outbox, then waits for its first try: sent, waiting to go again, or refused.
    func enqueue(_ message: FeedbackMessage, route: FeedbackRoute, thread: String?, text: String,
                 taken: [ComposerImage]) async throws -> FeedbackSendOutcome {
        let item = try OutboxItem(
            id: message.client_ref, lane: route.box,
            path: thread.map { "\(FeedbackClient.root)/\($0)" } ?? FeedbackClient.root,
            body: JSONEncoder().encode(message), createdAt: now()
        )
        queuedSends[item.id] = FeedbackQueuedSend(
            route: route, thread: thread, text: text, taken: taken, message: message
        )
        do {
            try await outbox.enqueue(item)
        } catch {
            queuedSends[item.id] = nil
            throw error
        }
        return await withCheckedContinuation { waiter in
            guard var queued = queuedSends[item.id] else {
                waiter.resume(returning: .waiting(Self.waitingToSend))
                return
            }
            if let early = queued.early {
                queued.early = nil
                queuedSends[item.id] = early.isWaiting ? queued : nil
                waiter.resume(returning: early)
            } else {
                queued.waiter = waiter
                queuedSends[item.id] = queued
            }
        }
    }

    /// One try of a queued message, through the connection the model has now.
    func attempt(_ item: OutboxItem) async -> OutboxVerdict {
        let client = client
        do {
            let saved = try JSONDecoder().decode(JSONValue.self, from: item.body)
            let body: JSONValue
            switch await videosGate(saved, item: item) {
            case .send(let named): body = named
            case .stop(let verdict): return verdict
            }
            let chat = try await client.connection.send(item.path, body, as: FeedbackChat.self)
            await forgetVideos(saved)
            settle(item.id, lane: item.lane, .sent(chat))
            return .accepted(Data())
        } catch {
            let reason = Self.sendFailureReason(error)
            let verdict = Self.verdict(error, reason: reason)
            // A refusal comes back through the outbox's `rejected`; a cancelled try is made again at once.
            if case .retry = verdict, !error.isCancellation {
                let notice = reason.map { "\($0) \(Self.sendRetryNotice)" } ?? Self.waitingToSend
                settle(item.id, lane: item.lane, .waiting(notice))
            }
            return verdict
        }
    }

    /// A refusal the Worker would give again is final; anything else may pass, so it goes again.
    nonisolated static func verdict(_ error: any Error, reason: String?) -> OutboxVerdict {
        guard let refusal = error as? FeedbackRefusal else {
            return .retry(error.isCancellation ? "cancelled" : reason ?? "send failed")
        }
        switch refusal.status {
        case 408, 425, 429, 500...599: return .retry(reason ?? "send failed")
        // The outbox's rejection hook takes a string. Carry the status, without the server's message.
        default: return .rejected(safeServerRefusal(refusal.message) ?? String(refusal.status))
        }
    }

    /// What came of a queued message. Its first try's outcome goes to the `send` that queued it; a later one
    /// finishes the message as `send` would have: the chat shows, or the words come back with why.
    func settle(_ id: String, lane: String, _ outcome: FeedbackSendOutcome) {
        if case .refused = outcome {
            Task { [outbox] in await outbox.cancel(id: id) }
        }
        guard var queued = queuedSends[id] else {
            settleFromEarlierLaunch(lane: lane, outcome)
            return
        }
        guard queued.answered else {
            queued.answered = true
            if let waiter = queued.waiter {
                queued.waiter = nil
                queuedSends[id] = outcome.isWaiting ? queued : nil
                waiter.resume(returning: outcome)
            } else {
                queued.early = outcome
                queuedSends[id] = queued
            }
            return
        }
        switch outcome {
        case .waiting:
            return
        case .sent(let chat):
            queuedSends[id] = nil
            Task { await recordQueued(queued, chat: chat) }
        case .refused(let why):
            queuedSends[id] = nil
            endWaiting(queued.route.box)
            drafts[queued.route.box] = queued.text
            attachments(for: queued.route.box).restore(queued.taken)
            error = refusalWords(why)
        }
    }

    /// Rebuild the error from a status or a fixed message. Outbox strings can also come from a saved video upload.
    func refusalWords(_ why: String) -> String {
        if let status = Int(why), (100 ... 599).contains(status) {
            return Self.httpSendFailure(status)
        }
        if FeedbackVideoProblem.isWords(why) || why == "Not sent after 24 hours" {
            return why
        }
        return Self.safeServerRefusal(why) ?? Self.sendFailed
    }

    static let sendFailed = "Could not send feedback. Try again."

    nonisolated static func sendFailureReason(_ error: any Error) -> String? {
        if let refusal = error as? FeedbackRefusal, (100 ... 599).contains(refusal.status) {
            return safeServerRefusal(refusal.message) ?? httpSendFailure(refusal.status)
        }
        guard let code = (error as? URLError)?.code else { return nil }
        switch code {
        case .cancelled: return nil
        case .notConnectedToInternet: return "You’re offline."
        case .timedOut: return "The feedback request timed out."
        default: return "A network error interrupted the feedback request."
        }
    }

    /// The Worker sends these fixed refusals. Other response text may contain content or credentials.
    private nonisolated static func safeServerRefusal(_ message: String?) -> String? {
        guard let message else { return nil }
        switch message {
        case "Sign in again.", "Not found.", "Feedback is not open to you in this app.",
             "That feedback can't be sent.", "A video on this message has not been uploaded.",
             "Videos can't go on a public issue.", "Feedback issues are not set up.",
             "You can open 10 feedback issues a day. Try again tomorrow.",
             "Your feedback couldn't be kept. Try again.":
            return message
        default:
            return nil
        }
    }

    private nonisolated static func httpSendFailure(_ status: Int) -> String {
        "The feedback server returned HTTP \(status)."
    }

    private func recordQueued(_ queued: FeedbackQueuedSend, chat: FeedbackChat) async {
        endWaiting(queued.route.box)
        await recordSent(chat, route: queued.route, existingThread: queued.thread, taken: queued.taken,
                         message: queued.message)
    }

    /// A message a previous launch queued: its chat is read again, or its words come back with why it was refused.
    private func settleFromEarlierLaunch(lane box: String, _ outcome: FeedbackSendOutcome) {
        switch outcome {
        case .waiting:
            return
        case .sent(let chat):
            endWaiting(box)
            if liveChats[chat.id]?.chat.cursor == nil { chats[chat.id] = chat }
            if box == chat.id {
                answered(chat.id)
            } else {
                Task { await refresh(applyingOrder: true) }
            }
        case .refused(let why):
            let words = pending[box]?.text
            endWaiting(box)
            if let words, !words.isEmpty, draft(for: box).isEmpty { drafts[box] = words }
            error = refusalWords(why)
        }
    }

    /// The box's message is no longer on its way.
    func endWaiting(_ box: String) {
        sending.remove(box)
        pending[box] = nil
        if error == Self.waitingToSend || error == Self.videoGoingUp || error?.hasSuffix(Self.sendRetryNotice) == true {
            error = nil
        }
    }

    /// At launch: what the outbox kept shows as on its way in its chat, then it starts sending. One refused before
    /// a kill could take it out goes now.
    func resumeOutbox() async {
        let kept = await outbox.snapshot
        for item in kept where item.rejection != nil {
            await outbox.cancel(id: item.id)
        }
        for item in kept where item.rejection == nil && pending[item.lane] == nil {
            let body = try? JSONDecoder().decode(JSONValue.self, from: item.body)
            let images = body?["images"]?.array?.count ?? 0
            pending[item.lane] = PendingMessage(
                text: body?["text"]?.string ?? "", screenshots: images, clientRef: item.id
            )
            sending.insert(item.lane)
        }
        await resumeVideoUploads()
        await outbox.start()
    }
}
