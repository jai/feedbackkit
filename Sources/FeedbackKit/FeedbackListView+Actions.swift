import AgentChatKit
import SwiftUI

/// The list's own Archive and Delete, and the chats they took out of it (#14).
extension FeedbackListView {
    /// The host's actions, with Archive on this device and Delete on the Worker where the host brings none.
    func rowActions(_ thread: FeedbackThread) -> ChatThreadActions {
        var actions = actions(thread)
        if actions.archive == nil {
            actions.archive = { [model] in
                model.archive(thread.id)
                return .success(())
            }
        }
        if actions.delete == nil, model.canDelete(thread) {
            actions.delete = { [model] in await model.delete(thread.id) }
        }
        return actions
    }

    /// True when Delete is the list's own, which Restore can undo for 30 days; a host's Delete says nothing of that.
    func deletesRestorably(_ thread: FeedbackThread) -> Bool {
        actions(thread).delete == nil && model.canDelete(thread)
    }

    /// "Show archived (N)", and when open each archived chat with Unarchive.
    @ViewBuilder var archivedSection: some View {
        let archived = model.archivedThreads
        if !archived.isEmpty, !model.hasActiveSearchQuery {
            foldButton(showsArchived ? "Hide archived" : "Show archived (\(archived.count))", id: "feedback-show-archived") {
                showsArchived.toggle()
            }
            if showsArchived {
                ForEach(archived) { thread in
                    foldedRow(thread.title, detail: nil, id: "feedback-archived-thread") {
                        Button("Unarchive") {
                            withAnimation(ChatMotion.fold) { model.unarchive(thread.id) }
                        }
                        .accessibilityIdentifier("feedback-unarchive")
                    }
                }
            }
        }
    }

    /// "Recently deleted (N)", and when open each deleted chat with the days it has left and Restore.
    @ViewBuilder var deletedSection: some View {
        let deleted = model.deletedThreads
        if !deleted.isEmpty, !model.hasActiveSearchQuery {
            foldButton(showsDeleted ? "Hide recently deleted" : "Recently deleted (\(deleted.count))",
                       id: "feedback-show-deleted") {
                showsDeleted.toggle()
                if showsDeleted {
                    Task { await model.readDeleted() }
                }
            }
            if showsDeleted {
                ForEach(deleted) { thread in
                    foldedRow(thread.title, detail: Self.daysLeft(thread.daysLeft(now: .now)),
                              id: "feedback-deleted-thread") {
                        HStack(spacing: ChatSpace.sm) {
                            Button("Restore") { actOnDeleted(thread) { await model.restore(thread.id) } }
                                .accessibilityIdentifier("feedback-restore")
                            if thread.canPurge {
                                Button("Purge now", role: .destructive) { pendingPurgeThread = thread }
                                    .accessibilityIdentifier("feedback-purge")
                            }
                        }
                        .disabled(pendingActionIDs.contains(thread.id))
                    }
                }
            }
        }
    }

    static func daysLeft(_ days: Int) -> String {
        days == 1 ? "1 day left" : "\(days) days left"
    }

    func confirmingPurge(_ content: some View) -> some View {
        content
            .alert(
                pendingPurgeThread.map { "Purge \($0.title)?" } ?? "",
                isPresented: Binding(
                    get: { pendingPurgeThread != nil },
                    set: { if !$0 { pendingPurgeThread = nil } }
                ),
                presenting: pendingPurgeThread
            ) { thread in
                Button("Cancel", role: .cancel) {}
                Button("Purge now", role: .destructive) { actOnDeleted(thread) { await model.purge(thread) } }
            } message: { _ in
                Text("This permanently deletes the chat. It can’t be undone.")
            }
    }

    private func actOnDeleted(
        _ thread: FeedbackDeletedThread, action: @escaping @MainActor () async -> Result<Void, ChatActionError>
    ) {
        guard !pendingActionIDs.contains(thread.id) else { return }
        pendingActionIDs.insert(thread.id)
        Task {
            let result = await action()
            pendingActionIDs.remove(thread.id)
            if case let .failure(error) = result {
                actionFailure = ActionFailure(title: thread.title, message: error.message)
            }
        }
    }

    private func foldButton(_ title: String, id: String, toggle: @escaping () -> Void) -> some View {
        Button(title) {
            withAnimation(ChatMotion.fold) { toggle() }
        }
        .buttonStyle(.borderless)
        .chatTextStyle(.control)
        .feedbackKeyboardDismissExcluded()
        .padding(.horizontal, cardHorizontalInset)
        .padding(.vertical, ChatSpace.sm)
        .listRowInsets(EdgeInsets())
        .onPage()
        .accessibilityIdentifier(id)
    }

    private func foldedRow(
        _ title: String, detail: String?, id: String, @ViewBuilder action: () -> some View
    ) -> some View {
        HStack(spacing: ChatSpace.sm) {
            VStack(alignment: .leading, spacing: 0) {
                Text(title)
                    .font(theme.font(.subheadline))
                    .foregroundStyle(theme.inkQuiet)
                    .lineLimit(1)
                if let detail {
                    Text(detail)
                        .font(theme.font(.caption))
                        .foregroundStyle(theme.inkQuiet)
                }
            }
            Spacer(minLength: ChatSpace.sm)
            action()
                .buttonStyle(.borderless)
                .chatTextStyle(.control)
                .feedbackKeyboardDismissExcluded()
        }
        .padding(.horizontal, cardHorizontalInset)
        .padding(.vertical, ChatSpace.xs)
        .listRowInsets(EdgeInsets())
        .onPage()
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier(id)
    }
}
