import AgentChatLive
import Foundation
import Observation

/// What of an open chat can change its row in the list: how many messages it has, and whether its agent works.
struct ChatMark: Equatable {
    let messages: Int
    let isWorking: Bool
}

/// Tracks one in-flight `/feedback` list fetch shared by overlapping callers (for example a container `.task` and a
/// newly appeared `FeedbackListView`). The underlying request only cancels once every waiting caller has cancelled.
@MainActor
final class ActiveListRefresh {
    let id = UUID()
    var applyingOrder: Bool
    var waiters: [UUID: AsyncStream<Void>.Continuation] = [:]
    var task: Task<Void, Never>?

    init(applyingOrder: Bool) {
        self.applyingOrder = applyingOrder
    }

    func finishAllWaiters() {
        let pending = waiters.values
        waiters.removeAll()
        for continuation in pending {
            continuation.finish()
        }
    }
}

/// The reads of the list an open chat's changes ask for, one at a time.
struct ListReads {
    /// What each open chat last showed of itself.
    var marks: [String: ChatMark] = [:]
    /// The read under way, for a test to wait on.
    var task: Task<Void, Never>?
    /// A chat changed during that read: one more follows it.
    var again = false
    /// In-flight `/feedback` list read shared across overlapping callers.
    var activeRefresh: ActiveListRefresh?
}

extension Error {
    /// The task that asked was cancelled (a `.task` whose view went, an app leaving the foreground): `URLSession` says
    /// so with `URLError.cancelled`, structured concurrency with `CancellationError`. Nothing failed, so nothing is
    /// shown.
    var isCancellation: Bool {
        self is CancellationError || (self as? URLError)?.code == .cancelled
    }
}

/// The list: its reads, what the device keeps of it, and the changes made on the device ahead of the Worker's next
/// answer. `needsAttentionCount` (FeedbackAttention.swift) is counted from it.
extension FeedbackRequestsModel {
    /// Reads the list again: its rows, and with them `needsAttentionCount`. The Feedback screen does at each opening
    /// and pull, and an open chat when it changes; a host does where it knows more (`feedbackAttention` reads at
    /// launch and at each foreground, `received` at a push).
    public func refresh() async {
        await refresh(applyingOrder: false)
    }

    /// Ensures the list has loaded at least once for a newly mounted `FeedbackListView`, joining any in-flight refresh
    /// without starting duplicate network requests and keeping the fetch alive if an outer container task cancels.
    func ensureInitialLoad() async {
        if let active = listReads.activeRefresh {
            await waitForListRefresh(active)
            if hasReadList || listError != nil {
                return
            }
        }
        guard !hasReadList, listError == nil else {
            return
        }
        await refresh()
    }

    /// Reads the list again, optionally applying any deferred row or section order changes (for pull-to-refresh or a
    /// newly created thread). Background refreshes pin the existing row and section order while projecting live status
    /// and metadata changes in place so the viewport never jumps.
    func refresh(applyingOrder: Bool) async {
        if let samples = client.samples {
            if list.threads.isEmpty {
                list = samples.list
            }
            if applyingOrder || !hasDisplayedFeedbackRows {
                listPresentation.reset()
                listOrderResetRevision += 1
            }
            hasReadList = true
            listError = nil
            return
        }
        guard !Task.isCancelled else {
            return
        }
        let active: ActiveListRefresh
        if let existing = listReads.activeRefresh {
            if applyingOrder {
                existing.applyingOrder = true
            }
            active = existing
        } else {
            let started = ActiveListRefresh(applyingOrder: applyingOrder)
            listReads.activeRefresh = started
            isLoadingList = true
            started.task = Task { [weak self] in
                await self?.executeListRefresh(started)
            }
            active = started
        }
        await waitForListRefresh(active)
    }

    private func waitForListRefresh(_ active: ActiveListRefresh) async {
        guard listReads.activeRefresh?.id == active.id else {
            return
        }
        let waiterID = UUID()
        let (stream, continuation) = AsyncStream<Void>.makeStream()
        active.waiters[waiterID] = continuation
        await withTaskCancellationHandler {
            for await _ in stream {}
        } onCancel: {
            continuation.finish()
            Task { @MainActor [weak self] in
                self?.cancelListRefreshWaiter(waiterID, refreshID: active.id)
            }
        }
    }

    private func cancelListRefreshWaiter(_ waiterID: UUID, refreshID: UUID) {
        guard let active = listReads.activeRefresh, active.id == refreshID else {
            return
        }
        active.waiters.removeValue(forKey: waiterID)?.finish()
        if active.waiters.isEmpty {
            active.task?.cancel()
        }
    }

    private func executeListRefresh(_ active: ActiveListRefresh) async {
        defer {
            if listReads.activeRefresh?.id == active.id {
                listReads.activeRefresh = nil
            }
            isLoadingList = listReads.activeRefresh != nil
            active.finishAllWaiters()
        }
        do {
            let read = try await client.list()
            let prepared = await prepareSearchForRefresh(read)
            // The connection changed meanwhile (`connect`): this answer is the old one's.
            guard listReads.activeRefresh?.id == active.id else { return }
            let applyingOrder = active.applyingOrder
            let hadDisplayedRows = hasDisplayedFeedbackRows
            let beforeNeedsYouIDs = displayedNeedsYouThreads.map(\.id)
            let isNew = read != list || !hasReadList
            if applyingOrder || !hadDisplayedRows {
                listPresentation.reset()
                listOrderResetRevision += 1
            } else if !hasReadList, !isListScrolledDown, !isListScrolling, !isConversationPushed {
                listPresentation.reset()
            } else if !list.threads.isEmpty {
                pinCurrentPresentation()
            }
            applyRead(read, prepared: prepared)
            seedUnreadBaselineIfNeeded(from: read.threads)
            pruneUnreadWatermarks(toLive: read.threads)
            listPresentation.resetIfUnmatched(in: feedbackThreads, isEligible: pinnedThreadSurvivesInList)
            listPresentation.syncPromotedNeedsYou(
                needsYouFeedbackThreads,
                canonicalFlat: filteredFeedbackThreads,
                canonicalGroups: groupedFeedbackThreads
            )
            recordLiveNeedsYouTransition(
                hadDisplayedRows: hadDisplayedRows,
                applyingOrder: applyingOrder,
                beforeNeedsYouIDs: beforeNeedsYouIDs
            )
            hasReadList = true
            listError = nil
            if isNew {
                if !applyingOrder, hadDisplayedRows {
                    listContentRevision += 1
                }
                keepList()
            }
        } catch where error.isCancellation {
            // The screen that asked went away, or the app left the foreground: no read failed, and the next one says.
        } catch where listReads.activeRefresh?.id != active.id {
            // The old connection's problem, not this one's.
        } catch {
            listError = client.direct == nil ? error.localizedDescription : Self.listProblem
        }
    }

    /// What the list says under its rows when a read of it failed on the direct path, whose errors can carry signed
    /// URLs. The rows above it are the last ones read; the list is read again at each opening, pull and foreground.
    static let listProblem = "Could not refresh this list. It is read again each time you open it."

    /// The list as it stands, written for the next launch. Off the main actor: the encode and the write, chained so
    /// an earlier snapshot never overtakes and overwrites a newer one.
    private func keepList() {
        guard let keep else {
            return
        }
        let list = list
        let previous = keeping
        keeping = Task.detached(priority: .utility) {
            await previous?.value
            keep.keep(list)
        }
    }

    /// One listed chat, changed on the device ahead of the Worker's next list; nil from `change` leaves it as it is.
    /// True when it changed.
    @discardableResult
    func change(_ thread: String, _ change: (FeedbackThread) -> FeedbackThread?) -> Bool {
        guard let index = list.threads.firstIndex(where: { $0.id == thread }),
              let changed = change(list.threads[index])
        else {
            return false
        }
        let hadDisplayedRows = hasDisplayedFeedbackRows
        let beforeNeedsYouIDs = displayedNeedsYouThreads.map(\.id)
        if !list.threads.isEmpty {
            pinCurrentPresentation()
        }
        let previous = list.threads[index]
        applyIncrementalThreadUpdate(at: index, previous: previous, updated: changed)
        unarchiveNewQuestions(from: [previous], to: [changed])
        listPresentation.resetIfUnmatched(in: feedbackThreads, isEligible: pinnedThreadSurvivesInList)
        listPresentation.syncPromotedNeedsYou(
            needsYouFeedbackThreads,
            canonicalFlat: filteredFeedbackThreads,
            canonicalGroups: groupedFeedbackThreads
        )
        recordLiveNeedsYouTransition(
            hadDisplayedRows: hadDisplayedRows,
            applyingOrder: false,
            beforeNeedsYouIDs: beforeNeedsYouIDs
        )
        listContentRevision += 1
        keepList()
        return true
    }

    private func recordLiveNeedsYouTransition(
        hadDisplayedRows: Bool,
        applyingOrder: Bool,
        beforeNeedsYouIDs: [String]
    ) {
        let context = FeedbackNeedsYouMotion.LiveContext(
            hadDisplayedRows: hadDisplayedRows,
            applyingOrder: applyingOrder,
            isListScrolledDown: isListScrolledDown,
            isListScrolling: isListScrolling,
            isConversationPushed: isConversationPushed
        )
        let afterNeedsYouIDs = displayedNeedsYouThreads.map(\.id)
        if FeedbackNeedsYouMotion.shouldAnimateLiveMove(
            context: context,
            beforeNeedsYouIDs: beforeNeedsYouIDs,
            afterNeedsYouIDs: afterNeedsYouIDs
        ) {
            needsYouLiveTransitionRevision += 1
        }
    }

    /// The sender's message reached the chat: any "Needs you" state ends immediately ahead of the Worker's next
    /// list, demoting the row out of the top "Needs you" section at once. That list is read too, in case one read
    /// before the message was still on its way.
    func answered(_ thread: String) {
        markRead(thread)
        if change(thread, { FeedbackListPartition.needsYou($0) ? $0.answered() : nil }) {
            readListSoon()
        }
    }

    /// Reads the list behind an open chat that changed, one read at a time: a change during a read reads once more.
    private func readListSoon() {
        guard listReads.task == nil else {
            listReads.again = true
            return
        }
        listReads.task = Task { [weak self] in
            await self?.refresh()
            guard let self else {
                return
            }
            listReads.task = nil
            if listReads.again {
                listReads.again = false
                readListSoon()
            }
        }
    }

    /// An open chat as last read. The list is read again when it gains a message or its agent starts or stops, since
    /// that is when its row, and whether it needs the sender, can change; never on its first sight.
    func chatShows(_ thread: String, messages: Int, isWorking: Bool) {
        let mark = ChatMark(messages: messages, isWorking: isWorking)
        if let last = listReads.marks[thread], last != mark {
            readListSoon()
        }
        listReads.marks[thread] = mark
    }

    /// While this follower follows the chat, each change the live room sends is weighed (`chatShows`). The room's
    /// state carries no word of a question, so the list is what says the chat needs the sender.
    func watch(_ live: LiveChatModel, thread: String, follower: UUID) {
        withObservationTracking {
            if live.chat.cursor != nil || live.chat.state != nil {
                chatShows(thread, messages: live.chat.messages.count, isWorking: live.chat.state?.working ?? false)
            }
        } onChange: { [weak self, weak live] in
            Task { @MainActor in
                guard let self, let live, self.followers[thread]?.id == follower else {
                    return
                }
                self.watch(live, thread: thread, follower: follower)
            }
        }
    }
}

/// Rename… (docs/worker.md#titles): the sender's own name for a chat, which no agent's title replaces.
extension FeedbackRequestsModel {
    /// Whether a chat can be renamed: an issue chat keeps its title, and the Coordinator its name.
    func canRename(_ thread: FeedbackThread) -> Bool {
        !isIssueMode && !thread.isCoordinator
    }

    /// Renames the chat, shown on its row once the Worker has it. An empty name, or the one it has, changes nothing.
    func rename(_ id: String, to name: String) async -> Result<Void, ChatActionError> {
        guard let index = list.threads.firstIndex(where: { $0.id == id }) else {
            return .failure(.unavailable)
        }
        guard let title = FeedbackClient.renameTitle(name) else {
            return .failure(ChatActionError("A name is 1 to \(FeedbackClient.titleLimit) characters."))
        }
        guard title != list.threads[index].title else {
            return .success(())
        }
        if client.samples == nil {
            do {
                try await client.rename(id, to: title)
            } catch {
                return .failure(ChatActionError(error.localizedDescription))
            }
        }
        if let index = list.threads.firstIndex(where: { $0.id == id }) {
            list.threads[index].title = title
        }
        return .success(())
    }
}

/// Archive on this device (#14).
extension FeedbackRequestsModel {
    func archive(_ thread: String) {
        listPresentation.remove(thread)
        listOrderResetRevision += 1
        setArchived(archived.union([thread]), changedThreadID: thread, isArchiving: true)
    }

    func unarchive(_ thread: String) {
        applyPendingListOrder()
        setArchived(archived.subtracting([thread]), changedThreadID: thread, isArchiving: false)
    }

    func setArchived(_ threads: Set<String>, changedThreadID: String, isArchiving: Bool) {
        applyArchiveMutation(nextArchived: threads, changedThreadID: changedThreadID, isArchiving: isArchiving)
        defaults?.set(threads.sorted(), forKey: Self.archivedKey)
    }

    /// `FeedbackSamples.screenshot`: a box starts with it in its tray, once.
    func seedScreenshot(in box: String) async {
        guard let screenshot = client.samples?.screenshot else { return }
        let attachments = attachments(for: box)
        if attachments.isEmpty, !seeded.contains(box) {
            seeded.insert(box)
            await attachments.add(screenshot)
        }
    }
}
