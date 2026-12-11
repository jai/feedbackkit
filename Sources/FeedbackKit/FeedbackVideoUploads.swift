import AgentChatLive
import DurableNetworking
import Foundation

// Videos go up through the system's background session, from their file (#39): the app can be suspended or ended
// while one goes, and its message waits in the outbox until the system says it is up. Nothing is asked of the Worker
// at send time: the message's outbox item asks for each video's upload ticket (#61), so a video sent with no network
// waits like any message.

/// The system's background uploads, or a test's stand-in for them.
protocol FeedbackVideoUploads: AnyObject, Sendable {
    typealias Answered = @Sendable (String, Data?, HTTPURLResponse?) async -> Void

    /// Starts the upload of `file` as `id`, unless the system holds one with that id.
    func handOff(id: String, request: URLRequest, fromFile file: URL) async -> Bool
    /// The ids the system holds.
    func ids() async -> Set<String>
    func cancel(id: String) async
    /// Where each upload's answer goes, for uploads this launch or an earlier one started.
    func answer(with answered: @escaping Answered)
}

/// DurableNetworking's `BackgroundUploads`, made at launch so the system can deliver the answers of uploads an earlier
/// launch started.
final class SystemVideoUploads: FeedbackVideoUploads, @unchecked Sendable {
    let identifier: String
    private let lock = NSLock()
    private var answered: Answered?
    // swiftlint:disable:next implicitly_unwrapped_optional
    private var uploads: BackgroundUploads!

    init(identifier: String, directory: URL) {
        self.identifier = identifier
        uploads = BackgroundUploads(
            identifier: identifier, logSubsystem: "FeedbackKit", directory: directory, request: { _ in nil },
            answered: { [weak self] id, data, response in await self?.deliver(id, data, response) }
        )
    }

    private func deliver(_ id: String, _ data: Data?, _ response: HTTPURLResponse?) async {
        let answered = lock.withLock { self.answered }
        await answered?(id, data, response)
    }

    func handOff(id: String, request: URLRequest, fromFile file: URL) async -> Bool {
        await uploads.handOff(id: id, request: request, fromFile: file)
    }

    func ids() async -> Set<String> { await uploads.ids() }

    func cancel(id: String) async { await uploads.cancel(id: id) }

    func answer(with answered: @escaping Answered) {
        lock.withLock { self.answered = answered }
    }

    func onFinishedEvents(_ done: @escaping @Sendable () -> Void) {
        uploads.onFinishedEvents(done)
    }
}

/// One video on its way: the file it goes from, where it goes once it has its ticket, and what came of it. Kept on
/// disk beside the outbox, so a launch knows the uploads an earlier one started.
struct FeedbackVideoUpload: Codable, Equatable, Sendable {
    /// What the saved message names it, and the upload's id with the system: `local:` and a UUID until its ticket
    /// comes (#61), the Worker's `uri` for one an earlier version saved with its ticket.
    let uri: String
    let file: String
    /// Where the bytes go, from the ticket; nil until the outbox item asks for it.
    var target: URL?
    var headers: [String: String]
    var sameOrigin: Bool
    /// The `uri` the Worker gave it, which the message names when it goes.
    var ticketURI: String?
    /// What the ticket asks room for.
    var name: String?
    var mimeType: String?
    var size: Int?
    var isDone = false
    var failure: String?
    var tries = 1

    /// The name the Worker knows it by.
    var workerURI: String { ticketURI ?? uri }
}

/// The uploads on their way, and their files, beside the outbox. Off the main actor: the files are large.
actor FeedbackVideoLedger {
    enum State: Equatable {
        case done
        case going
        case failed(String)
    }

    let folder: URL
    private let file: URL
    private var uploads: [String: FeedbackVideoUpload]

    init(folder: URL) {
        self.folder = folder
        file = folder.appending(path: "videos.json")
        uploads = (try? Data(contentsOf: file))
            .flatMap { try? JSONDecoder().decode([String: FeedbackVideoUpload].self, from: $0) } ?? [:]
    }

    /// A copy of the video in the ledger's folder, which stays until the upload is answered.
    func keep(_ video: URL) throws -> URL {
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let kept = folder.appending(path: "\(UUID().uuidString).\(video.pathExtension.isEmpty ? "mp4" : video.pathExtension)")
        try FileManager.default.copyItem(at: video, to: kept)
        return kept
    }

    func add(_ upload: FeedbackVideoUpload) {
        uploads[upload.uri] = upload
        save()
    }

    func upload(_ uri: String) -> FeedbackVideoUpload? { uploads[uri] }

    /// Where the videos a message names stand: all up, one still going, or one that will not go.
    func state(_ uris: [String]) -> State {
        let named = uris.compactMap { uploads[$0] }
        if let failure = named.compactMap(\.failure).first {
            return .failed(failure)
        }
        return named.allSatisfy(\.isDone) ? .done : .going
    }

    /// The uploads still going: with their ticket, handed to the system.
    var going: [FeedbackVideoUpload] {
        uploads.values.filter { !$0.isDone && $0.failure == nil && $0.target != nil }
    }

    /// The videos a message names that have no ticket yet.
    func unticketed(_ uris: [String]) -> [FeedbackVideoUpload] {
        uris.compactMap { uploads[$0] }.filter { $0.target == nil && $0.failure == nil }
    }

    /// The ticket came: where the bytes go, and the Worker's `uri` for the video.
    func ticket(_ uri: String, put: URLRequest, workerURI: String, sameOrigin: Bool) {
        guard var upload = uploads[uri] else { return }
        upload.target = put.url
        upload.headers = (put.allHTTPHeaderFields ?? [:]).filter { $0.key != "Authorization" }
        upload.sameOrigin = sameOrigin
        upload.ticketURI = workerURI
        uploads[uri] = upload
        save()
    }

    /// The Worker's `uri` for each video a message names.
    func workerURIs(_ uris: [String]) -> [String: String] {
        uris.reduce(into: [:]) { names, uri in names[uri] = uploads[uri]?.workerURI }
    }

    func finish(_ uri: String, failure: String?) {
        guard var upload = uploads[uri] else { return }
        upload.isDone = failure == nil
        upload.failure = failure
        uploads[uri] = upload
        try? FileManager.default.removeItem(at: folder.appending(path: upload.file))
        save()
    }

    /// One more try; false once it has had enough.
    func retry(_ uri: String) -> Bool {
        guard var upload = uploads[uri], upload.tries < 5 else { return false }
        upload.tries += 1
        uploads[uri] = upload
        save()
        return true
    }

    /// The message went, or will not: its uploads are forgotten.
    func forget(_ uris: [String]) {
        for uri in uris {
            if let upload = uploads.removeValue(forKey: uri) {
                try? FileManager.default.removeItem(at: folder.appending(path: upload.file))
            }
        }
        save()
    }

    private func save() {
        try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        try? JSONEncoder().encode(uploads).write(to: file, options: .atomic)
    }
}

/// Whether a queued message can go now, named as it goes, or what this try comes to.
enum FeedbackVideoGate {
    case send(JSONValue)
    case stop(OutboxVerdict)
}

/// The background path for a model: the system's uploads and the ledger of what they carry.
struct FeedbackVideoRoute: Sendable {
    let uploads: any FeedbackVideoUploads
    let ledger: FeedbackVideoLedger

    /// Background uploads need a durable outbox: in memory, videos go up from the foreground as before.
    static func make(_ place: FeedbackOutbox, uploads: (any FeedbackVideoUploads)?) -> FeedbackVideoRoute? {
        guard let outboxFile = place.file else { return nil }
        let folder = outboxFile.deletingLastPathComponent().appending(path: "videos", directoryHint: .isDirectory)
        let system = uploads ?? SystemVideoUploads(
            identifier: "FeedbackKit.videos.\(outboxFile.deletingLastPathComponent().lastPathComponent)",
            directory: folder
        )
        return FeedbackVideoRoute(uploads: system, ledger: FeedbackVideoLedger(folder: folder))
    }
}

extension FeedbackRequestsModel {
    /// What the composer says while a message waits for its video to go up.
    static let videoGoingUp = "Your video is going up. The message follows it by itself."

    /// A host's app delegate passes the system's background-session events here
    /// (`application(_:handleEventsForBackgroundURLSession:completionHandler:)`): true when they are this model's video
    /// uploads, and `completion` runs once they have all arrived.
    public func handleBackgroundEvents(forSession identifier: String, completion: @escaping @Sendable () -> Void) -> Bool {
        guard let system = videoRoute?.uploads as? SystemVideoUploads, system.identifier == identifier else {
            return false
        }
        system.onFinishedEvents(completion)
        return true
    }

    /// Keeps a copy of the video beside the outbox, with no network: its message names it by a local `uri`, and its
    /// outbox item asks for the ticket and puts it up (#61).
    func uploadInBackground(_ file: FeedbackVideoFile, name: String, route: FeedbackVideoRoute) async throws -> String {
        let kept: URL
        do {
            kept = try await route.ledger.keep(file.url)
        } catch {
            throw FeedbackVideoProblem.unreadable
        }
        let uri = "local:\(UUID().uuidString)"
        await route.ledger.add(FeedbackVideoUpload(
            uri: uri, file: kept.lastPathComponent, headers: [:], sameOrigin: false,
            name: name, mimeType: file.mimeType, size: file.size
        ))
        return uri
    }

    /// Before a queued message goes, its videos must be up: the try asks for each one's ticket and hands it to the
    /// system, then waits for the system's answers, however long the app is away. `send` with the message as it goes,
    /// naming each video by the Worker's `uri`; else the verdict for this try.
    func videosGate(_ body: JSONValue, item: OutboxItem) async -> FeedbackVideoGate {
        let uris = Self.videoURIs(body)
        guard let route = videoRoute, !uris.isEmpty else { return .send(body) }
        if let verdict = await ticketVideos(uris, route: route, item: item) {
            return .stop(verdict)
        }
        while true {
            switch await route.ledger.state(uris) {
            case .done:
                return await .send(Self.naming(body, route.ledger.workerURIs(uris)))
            case .failed(let why):
                await route.ledger.forget(uris)
                return .stop(.rejected(why))
            case .going:
                settle(item.id, lane: item.lane, .waiting(Self.videoGoingUp))
                let answers = videoAnswers
                await resumeVideoUploads()
                // An answer that came while this looked is not waited for again.
                guard await route.ledger.state(uris) == .going, answers == videoAnswers, !Task.isCancelled else {
                    continue
                }
                await withCheckedContinuation { waiter in
                    videoWaiters.append(waiter)
                }
                if Task.isCancelled {
                    return .stop(.retry("cancelled"))
                }
            }
        }
    }

    /// Each video without its ticket asks for one now, from the saved message, and goes up. A try with no network
    /// waits like any message; a ticket the Worker refuses for good ends the message with why. Nil once all have one.
    private func ticketVideos(_ uris: [String], route: FeedbackVideoRoute, item: OutboxItem) async -> OutboxVerdict? {
        for upload in await route.ledger.unticketed(uris) {
            let file = route.ledger.folder.appending(path: upload.file)
            guard let direct = client.direct, let mimeType = upload.mimeType, let size = upload.size else {
                await route.ledger.forget(uris)
                return .rejected(FeedbackVideoProblem.notSent.words)
            }
            do {
                let room = try await direct.uploadRequest(
                    FeedbackVideoFile(url: file, mimeType: mimeType, size: size, isCopy: false),
                    name: upload.name ?? upload.file
                )
                await route.ledger.ticket(upload.uri, put: room.put, workerURI: room.uri, sameOrigin: room.sameOrigin)
                _ = await route.uploads.handOff(id: upload.uri, request: room.put, fromFile: file)
            } catch {
                if Task.isCancelled {
                    return .retry("cancelled")
                }
                let problem = error as? FeedbackVideoProblem ?? .notSent
                guard problem.mayPass else {
                    await route.ledger.forget(uris)
                    return .rejected(problem.words)
                }
                settle(item.id, lane: item.lane, .waiting(Self.waitingToSend))
                return .retry(problem.words)
            }
        }
        return nil
    }

    nonisolated static func videoURIs(_ body: JSONValue) -> [String] {
        body["videos"]?.array?.compactMap { $0["uri"]?.string } ?? []
    }

    /// The message with each video named by the Worker's `uri`.
    nonisolated static func naming(_ body: JSONValue, _ names: [String: String]) -> JSONValue {
        guard case .object(var fields) = body, let videos = fields["videos"]?.array else { return body }
        fields["videos"] = .array(videos.map { video in
            guard case .object(var named) = video, let uri = named["uri"]?.string, let name = names[uri] else {
                return video
            }
            named["uri"] = .string(name)
            return .object(named)
        })
        return .object(fields)
    }

    /// A video's upload was answered: each message waiting on one looks again.
    private func wakeVideoWaiters() {
        videoAnswers += 1
        let waiters = videoWaiters
        videoWaiters = []
        waiters.forEach { $0.resume() }
    }

    /// The message went or will not: its videos' records go.
    func forgetVideos(_ body: JSONValue) async {
        let uris = Self.videoURIs(body)
        guard let route = videoRoute, !uris.isEmpty else { return }
        await route.ledger.forget(uris)
    }

    /// The system answered an upload: up, refused, or to try again. Its message is tried at once.
    func videoAnswered(_ uri: String, _ response: HTTPURLResponse?) async {
        guard let route = videoRoute, let upload = await route.ledger.upload(uri) else { return }
        let status = response?.statusCode ?? 0
        switch status {
        case 200 ..< 300:
            await route.ledger.finish(uri, failure: nil)
        case 0, 401, 408, 425, 429, 500 ... 599:
            if await route.ledger.retry(uri) {
                await handOffAgain(upload, renew: status == 401)
                return
            }
            await route.ledger.finish(uri, failure: FeedbackVideoProblem.notSent.words)
        default:
            await route.ledger.finish(uri, failure: FeedbackVideoProblem.refused(status: status).words)
        }
        wakeVideoWaiters()
    }

    /// At launch, and while a message waits: each upload the system no longer holds is handed to it again.
    func resumeVideoUploads() async {
        guard let route = videoRoute else { return }
        let held = await route.uploads.ids()
        for upload in await route.ledger.going where !held.contains(upload.uri) {
            await handOffAgain(upload, renew: false)
        }
    }

    private func handOffAgain(_ upload: FeedbackVideoUpload, renew: Bool) async {
        guard let route = videoRoute, let target = upload.target else { return }
        let file = route.ledger.folder.appending(path: upload.file)
        guard let direct = client.direct,
              let put = try? await direct.put(target, headers: upload.headers, sameOrigin: upload.sameOrigin,
                                              renew: renew),
              await route.uploads.handOff(id: upload.uri, request: put, fromFile: file)
        else {
            if await !route.uploads.ids().contains(upload.uri) {
                await route.ledger.finish(upload.uri, failure: FeedbackVideoProblem.notSent.words)
                wakeVideoWaiters()
            }
            return
        }
    }
}
