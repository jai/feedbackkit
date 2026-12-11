import AgentChatKit
import Foundation

/// Unsent words kept across launches (#38): each chat's and the Coordinator's, per app scope. A new request's are not
/// kept: its conversation does not outlive the launch.
struct FeedbackDraftStore: Sendable {
    let load: @Sendable () -> [String: String]
    /// Takes only the drafts worth keeping (`kept`).
    let save: @Sendable ([String: String]) -> Void

    static let prefix = "FeedbackKit.drafts."

    static func make(defaults: UserDefaults?, appKey: String?, keepScope: String?) -> FeedbackDraftStore {
        guard let defaults else {
            return FeedbackDraftStore(load: { [:] }, save: { _ in })
        }
        let scope = FeedbackSelectionStore.resolvedAppScope(appKey: appKey, keepScope: keepScope)
        let key = "\(prefix)\(scope)"
        // UserDefaults is thread-safe for concurrent reads and writes.
        nonisolated(unsafe) let storage = defaults
        return FeedbackDraftStore(
            load: { storage.dictionary(forKey: key) as? [String: String] ?? [:] },
            save: { drafts in
                if drafts.isEmpty {
                    storage.removeObject(forKey: key)
                } else {
                    storage.set(drafts, forKey: key)
                }
            }
        )
    }

    /// The drafts worth keeping: a chat's or the Coordinator's, with words in them.
    static func kept(_ drafts: [String: String]) -> [String: String] {
        drafts.filter { !$0.key.hasPrefix("new-") && !$0.value.isEmpty }
    }
}

extension FeedbackRequestsModel {
    /// The conversation's draft, to its thread, or as a new request before it has one: that makes the thread. The
    /// message is saved in the outbox before it goes (#38): a try that fails in a way that may pass leaves it there,
    /// shown as on its way, and the outbox sends it again by itself; a refusal puts the words back with why.
    func send(_ route: FeedbackRoute) async {
        let box = route.box
        let thread = thread(for: route)
        let text = draft(for: box).trimmingCharacters(in: .whitespacesAndNewlines)
        let attachments = attachments(for: box)
        guard !text.isEmpty || !attachments.isEmpty, !sending.contains(box) else { return }
        sending.insert(box)
        error = nil
        let taken = attachments.take()
        let outgoing = PendingMessage(text: text, attachments: taken)
        pending[box] = outgoing
        drafts[box] = nil
        var waits = false
        defer {
            if !waits {
                sending.remove(box)
                pending[box] = nil
            }
        }
        do {
            let message = try await message(for: route, thread: thread, text: text, outgoing: outgoing)
            attempted[box] = message
            pending[box]?.clientRef = message.client_ref
            if let samples = client.samples {
                try await sendSample(message, thread: thread, route: route, answer: samples.answer)
                attempted[box] = nil
                videosSent(box, taken, in: nil, message)
                thread.map(answered)
                return
            }
            switch try await enqueue(message, route: route, thread: thread, text: text, taken: taken) {
            case .sent(let chat):
                await recordSent(chat, route: route, existingThread: thread, taken: taken, message: message)
            case .waiting:
                waits = true
                attempted[box] = nil
                error = Self.waitingToSend
            case .refused(let why):
                attempted[box] = nil
                drafts[box] = text
                attachments.restore(taken)
                error = refusalWords(why)
            }
        } catch {
            drafts[box] = text
            attachments.restore(taken)
            self.error = sendProblem(error)
        }
    }

    /// The message as it goes: its videos put up first, and the `client_ref` of the same message tried before, so
    /// it lands once.
    private func message(
        for route: FeedbackRoute, thread: String?, text: String, outgoing: PendingMessage
    ) async throws -> FeedbackMessage {
        let box = route.box
        let images = outgoing.images.map { MessageImage(jpeg: $0) }
        let videos = try await upload(outgoing.videos.map(\.clip), for: box)
        let previous = attempted[box]
        let pref = preferenceUpdates(for: route, existingThread: thread)
        let isRepeat = previous?.repeats(text, images, videos, preferredAgent: pref.agent, preferredModel: pref.model) == true
        return FeedbackMessage(
            text: text, build: previous?.build ?? build, images: images, videos: videos.isEmpty ? nil : videos,
            client_ref: (isRepeat ? previous?.client_ref : nil) ?? UUID().uuidString,
            coordinator: route == .coordinator && thread == nil ? true : nil,
            preferredAgent: pref.agent, preferredModel: pref.model
        )
    }
}
