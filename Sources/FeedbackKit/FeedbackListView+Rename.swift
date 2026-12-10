import AgentChatKit
import SwiftUI

/// Rename…'s prompt: the chat, and the name being typed over its own.
struct RenamePrompt: Equatable {
    let thread: FeedbackThread
    var name: String

    init(thread: FeedbackThread) {
        self.thread = thread
        name = thread.title
    }
}

extension FeedbackListView {
    /// The name, ready to type over, and Rename, which keeps it as the sender's: no agent's title replaces it.
    @ViewBuilder var renameFields: some View {
        // An alert's field does not pass an identifier on: a test finds it as the alert's one field.
        TextField("Name", text: Binding(get: { renaming?.name ?? "" }, set: { renaming?.name = $0 }))
        Button("Cancel", role: .cancel) {}
        Button("Rename") {
            if let prompt = renaming {
                performAction({ [model] in await model.rename(prompt.thread.id, to: prompt.name) }, on: prompt.thread)
            }
        }
        .accessibilityIdentifier("feedback-rename-save")
    }
}
