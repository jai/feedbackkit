import AgentChatKit
import Foundation

/// A chat deleted on the Worker that may still be restored (`GET /feedback?deleted=true`, docs/api.md).
struct FeedbackDeletedThread: Decodable, Equatable, Identifiable, Sendable {
    /// How long the Worker keeps a deleted chat before it removes it for good.
    static let undoPeriod: TimeInterval = 30 * 86_400

    let id: String
    let title: String
    /// Its sender's login: an app owner sees other senders' chats here too.
    let sender: String?
    let deletedAt: Date
    var canPurge: Bool

    init(id: String, title: String, sender: String? = nil, deletedAt: Date) {
        self.id = id
        self.title = title
        self.sender = sender
        self.deletedAt = deletedAt
        canPurge = false
    }

    init(from decoder: any Decoder) throws {
        enum Keys: String, CodingKey { case id, title, sender, deletedAt, canPurge }
        let container = try decoder.container(keyedBy: Keys.self)
        id = try container.decode(String.self, forKey: .id)
        title = try container.decode(String.self, forKey: .title)
        sender = try container.decodeIfPresent(String.self, forKey: .sender)
        let stamp = try container.decode(String.self, forKey: .deletedAt)
        // The Worker writes `toISOString()`, with milliseconds.
        guard let date = (try? Date(stamp, strategy: Date.ISO8601FormatStyle(includingFractionalSeconds: true)))
            ?? (try? Date(stamp, strategy: .iso8601))
        else {
            throw DecodingError.dataCorruptedError(forKey: .deletedAt, in: container, debugDescription: stamp)
        }
        deletedAt = date
        canPurge = try container.decodeIfPresent(Bool.self, forKey: .canPurge) ?? false
    }

    /// Whole days, rounded up, before Restore stops working; 0 once they have passed.
    func daysLeft(now: Date) -> Int {
        let left = deletedAt.addingTimeInterval(Self.undoPeriod).timeIntervalSince(now)
        return left > 0 ? Int((left / 86_400).rounded(.up)) : 0
    }
}

extension FeedbackClient {
    /// Deletes the chat for its sender and the app's owners: out of every list, restorable for 30 days (docs/api.md).
    func delete(_ thread: String) async throws {
        try await connection.remove("\(Self.root)/\(thread)")
    }

    /// Brings a deleted chat back within its 30 days.
    func restore(_ thread: String) async throws {
        struct Nothing: Encodable {}
        _ = try await connection.send("\(Self.root)/\(thread)/restore", Nothing(), as: FeedbackDone.self)
    }

    /// Permanently removes the deletion confirmed by an app owner.
    func purge(_ thread: FeedbackDeletedThread) async throws {
        struct Request: Encodable { let deletedAt: Int64 }
        let milliseconds = Int64((thread.deletedAt.timeIntervalSince1970 * 1_000).rounded())
        _ = try await connection.send(
            "\(Self.root)/\(thread.id)/purge", Request(deletedAt: milliseconds), as: FeedbackDone.self
        )
    }

    /// The chats this login may restore, most recently deleted first.
    func deleted() async throws -> [FeedbackDeletedThread] {
        struct Answer: Decodable { let threads: [FeedbackDeletedThread] }
        return try await connection.read("\(Self.root)?deleted=true", as: Answer.self).threads
    }
}

/// Delete and Restore (#14): the chat's sender, or an app owner, deletes it on the Worker. It leaves the list at once,
/// and Recently deleted shows it with Restore for 30 days. Archive (FeedbackListReads.swift) stays on this device and
/// is untouched by either.
extension FeedbackRequestsModel {
    /// The list's own Delete: on a connection that can send it, never for the Coordinator. The Worker decides who may.
    func canDelete(_ thread: FeedbackThread) -> Bool {
        !thread.isCoordinator && (client.samples != nil || client.connection.removes)
    }

    func delete(_ id: String) async -> Result<Void, ChatActionError> {
        guard let index = list.threads.firstIndex(where: { $0.id == id }) else {
            return .failure(.unavailable)
        }
        let thread = list.threads[index]
        if client.samples == nil {
            do {
                try await client.delete(id)
            } catch let refusal as FeedbackRefusal where refusal.status == 404 {
                // No such chat on the Worker (a repeated delete answers 200): read the list again, promise nothing.
                await refresh(applyingOrder: false)
                return .failure(ChatActionError("This chat is no longer on FeedbackKit."))
            } catch {
                return .failure(deletionProblem(error))
            }
        }
        deletionRevision += 1
        restoredMask[id] = nil
        deletedMask.insert(id)
        removedThreads[id] = (thread, index)
        deletedThreads.removeAll { $0.id == id }
        deletedThreads.insert(FeedbackDeletedThread(id: id, title: thread.title, deletedAt: now()), at: 0)
        listPresentation.remove(id)
        listOrderResetRevision += 1
        await replaceThreads { $0.filter { $0.id != id } }
        return .success(())
    }

    func restore(_ id: String) async -> Result<Void, ChatActionError> {
        var removed = removedThreads[id]
        if client.samples == nil {
            do {
                try await client.restore(id)
            } catch let refusal as FeedbackRefusal where refusal.status == 404 {
                // Not deleted any more (restored on another device): the Worker's next list shows it if it is there.
                removed = nil
            } catch {
                if (error as? FeedbackRefusal)?.status == 410 {
                    deletionRevision += 1
                    deletedThreads.removeAll { $0.id == id }
                    removedThreads[id] = nil
                }
                return .failure(deletionProblem(error))
            }
        }
        deletionRevision += 1
        deletedThreads.removeAll { $0.id == id }
        deletedMask.remove(id)
        removedThreads[id] = nil
        if let removed, !list.threads.contains(where: { $0.id == id }) {
            restoredMask[id] = removed
            applyPendingListOrder()
            await replaceThreads { threads in
                guard !threads.contains(where: { $0.id == id }) else { return threads }
                var next = threads
                next.insert(removed.thread, at: min(removed.index, next.count))
                return next
            }
        }
        if client.samples == nil {
            await refresh(applyingOrder: true)
            // With no row held here (Recently deleted came from the Worker), a read begun before the restore that the
            // first one joined answers without the chat, and nothing puts it back: read once more.
            if removed == nil, !list.threads.contains(where: { $0.id == id }) {
                await refresh(applyingOrder: false)
            }
        }
        return .success(())
    }

    func purge(_ thread: FeedbackDeletedThread) async -> Result<Void, ChatActionError> {
        guard thread.canPurge, deletedThreads.contains(thread) else {
            return .failure(.unavailable)
        }
        let expectedConnection = connection
        do {
            try await client.purge(thread)
        } catch let refusal as FeedbackRefusal where refusal.status == 403 {
            await readDeleted()
            return .failure(ChatActionError("Only an app owner can purge a chat."))
        } catch let refusal as FeedbackRefusal where refusal.status == 404 {
            await readDeleted()
            return .failure(ChatActionError("This deletion is no longer available."))
        } catch {
            return .failure(deletionProblem(error))
        }
        guard connection == expectedConnection else {
            return .success(())
        }
        deletionRevision += 1
        deletedThreads.removeAll { $0.id == thread.id && $0.deletedAt == thread.deletedAt }
        removedThreads[thread.id] = nil
        return .success(())
    }

    /// A pull, or Try again: the list in its new order, and Recently deleted again (another device may have deleted).
    func pull() async {
        await refresh(applyingOrder: true)
        await readDeleted()
    }

    /// Recently deleted, as the Worker has it for this login. A read that failed, came too late or had no connection
    /// that deletes is left to the list's next read (`refresh(applyingOrder:)`).
    func readDeleted() async {
        guard client.samples == nil else {
            return
        }
        deletedReadPending = true
        let revision = deletionRevision
        guard client.connection.removes,
              let threads = try? await client.deleted(),
              revision == deletionRevision
        else {
            return
        }
        deletedReadPending = false
        deletedThreads = threads
    }

    /// `read` with the deletes and restores made here that it does not have yet: a read already under way when the
    /// Worker took them. Once a read agrees with one it no longer applies, so a later change made on another device
    /// shows.
    func withLocalDeletions(_ read: FeedbackList) -> FeedbackList {
        guard !deletedMask.isEmpty || !restoredMask.isEmpty else {
            return read
        }
        let listed = Set(read.threads.map(\.id))
        deletedMask.formIntersection(listed)
        restoredMask = restoredMask.filter { !listed.contains($0.key) }
        var kept = read
        kept.threads.removeAll { deletedMask.contains($0.id) }
        for (_, restored) in restoredMask.sorted(by: { $0.value.index < $1.value.index }) {
            kept.threads.insert(restored.thread, at: min(restored.index, kept.threads.count))
        }
        return kept
    }

    /// `withLocalDeletions(read)` and search prepared for it, while the read is `current`: nil once it is not (a newer
    /// read was applied meanwhile), so a superseded read neither shows nor ends a hold. A delete or restore made here
    /// while search prepared is held to too: then it prepares again.
    func preparedWithLocalDeletions(
        _ read: FeedbackList, current: () -> Bool
    ) async -> (FeedbackList, FeedbackPreparedRefreshSearch)? {
        while current() {
            let revision = deletionRevision
            let kept = withLocalDeletions(read)
            let prepared = await prepareSearchForRefresh(kept)
            if revision == deletionRevision, current() {
                return (kept, prepared)
            }
        }
        return nil
    }

    /// The list with `change` made to its chats. Another delete, restore or list read can land while search prepares:
    /// then the change is made again to the list it left, so neither undoes the other.
    private func replaceThreads(_ change: ([FeedbackThread]) -> [FeedbackThread]) async {
        while true {
            let base = list
            var next = base
            next.threads = change(base.threads)
            let prepared = await prepareSearchForRefresh(next)
            guard list == base else { continue }
            applyRead(next, prepared: prepared)
            listContentRevision += 1
            keepList()
            return
        }
    }

    private func deletionProblem(_ error: any Error) -> ChatActionError {
        switch (error as? FeedbackRefusal)?.status {
        case 403: ChatActionError("Only the chat’s sender or an app owner can do that.")
        case 410: ChatActionError("It can’t be restored: its 30 days have passed.")
        case 501: ChatActionError(error.localizedDescription)
        default:
            // Direct-path errors can carry signed URLs, so they say nothing of their own.
            ChatActionError(client.direct == nil ? error.localizedDescription : "Could not reach FeedbackKit. Try again.")
        }
    }
}
