import Foundation

extension FeedbackRequestsModel {
    /// This model on its current connection: what reads through it starts again when either changes.
    struct Connection: Hashable {
        let model: ObjectIdentifier
        let number: Int
    }

    var connection: Connection { Connection(model: ObjectIdentifier(self), number: connections) }

    /// Reads and sends through `client` from now on. The unsent drafts, their screenshots and videos, the chats that
    /// new drafts became and the list all stay, so a host that learns its direct connection late (a token that came
    /// after launch) changes it here instead of making another model. A message on its way still arrives over the old
    /// connection. Open screens read again by themselves.
    public func connect(_ client: FeedbackClient) {
        self.client = client
        connections += 1
        listInbox = Self.listInbox(client: client, keep: keep)
        listReads.appliesOrder = false
        for follower in followers.values {
            follower.task.cancel()
        }
        followers = [:]
        // A live chat belongs to the connection it was made with.
        liveChats = [:]
        liveControls = [:]
        bootstrapped = []
        // Recently deleted stays (the same login); a read of it through the old connection answers too late to count.
        deletionRevision += 1
        for index in deletedThreads.indices {
            deletedThreads[index].canPurge = false
        }
    }
}
