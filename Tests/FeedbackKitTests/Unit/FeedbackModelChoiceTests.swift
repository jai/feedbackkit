@testable import FeedbackKit
import Foundation
import Testing

@MainActor
struct FeedbackModelChoiceTests {
    private enum MockError: Error {
        case unexpectedType
    }

    private actor RecordingConnection: FeedbackConnection {
        private(set) var sentPayloads: [(path: String, data: Data)] = []
        var chatToReturn: FeedbackChat

        init(chat: FeedbackChat) {
            chatToReturn = chat
        }

        func read<Answer: Decodable & Sendable>(_: String, as type: Answer.Type) async throws -> Answer {
            if type == FeedbackList.self {
                let list = FeedbackList(
                    threads: [
                        FeedbackThread(
                            id: chatToReturn.id,
                            title: "Model test thread",
                            createdAt: "2026-12-06T00:00:00Z",
                            preferredAgent: chatToReturn.preferredAgent,
                            preferredModel: chatToReturn.preferredModel
                        ),
                    ],
                    builderOnline: true
                )
                guard let answered = list as? Answer else { throw MockError.unexpectedType }
                return answered
            }
            guard let answered = chatToReturn as? Answer else { throw MockError.unexpectedType }
            return answered
        }

        func send<Body: Encodable & Sendable, Answer: Decodable & Sendable>(
            _ path: String, _ body: Body, as _: Answer.Type
        ) async throws -> Answer {
            let data = try JSONEncoder().encode(body)
            let object = (try JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
            sentPayloads.append((path: path, data: data))
            if object.keys.contains("preferredAgent") {
                chatToReturn.preferredAgent = object["preferredAgent"] as? String
            }
            if object.keys.contains("preferredModel") {
                chatToReturn.preferredModel = object["preferredModel"] as? String
            }
            guard let answered = chatToReturn as? Answer else { throw MockError.unexpectedType }
            return answered
        }
    }

    @Test func optionNormalizationRejectsInvalidTokensAndPreservesValidSlugs() {
        #expect(FeedbackModelOption.normalizedAgent(" Claude ") == "claude")
        #expect(FeedbackModelOption.normalizedAgent("bad agent") == nil)
        #expect(FeedbackModelOption.normalizedAgent("   ") == nil)
        #expect(FeedbackModelOption.normalizedModel(" claude-opus-4-6 ") == "claude-opus-4-6")
        #expect(FeedbackModelOption.normalizedModel("bad model!") == nil)
        #expect(FeedbackModelOption.normalizedModel("") == nil)
        #expect(FeedbackModelOption.auto.isAuto)
        #expect(!FeedbackModelOption.defaultOptions[1].isAuto)
    }

    @Test func resolveMatchesPresetOrSynthesizesFallbackOption() {
        let options = FeedbackModelOption.defaultOptions
        let auto = FeedbackModelOption.resolve(agent: nil, model: nil, in: options)
        #expect(auto == .auto)

        let opus = FeedbackModelOption.resolve(agent: "CLAUDE", model: "claude-opus-4-6", in: options)
        #expect(opus.id == "claude-opus-4-6")
        #expect(opus.shortLabel == "Opus")

        let custom = FeedbackModelOption.resolve(agent: "custom-agent", model: "custom-v1", in: options)
        #expect(custom.agent == "custom-agent")
        #expect(custom.model == "custom-v1")
        #expect(custom.label == "custom-v1")
    }

    @Test func feedbackMessageEncodesAbsentSetAndNullPreferenceUpdatesDistinctly() throws {
        let unchanged = FeedbackMessage(
            text: "Hello", build: nil, images: [], videos: nil, client_ref: "ref-1",
            preferredAgent: .unchanged, preferredModel: .unchanged
        )
        let unchangedMap = try #require(
            try JSONSerialization.jsonObject(with: try JSONEncoder().encode(unchanged)) as? [String: Any]
        )
        #expect(!unchangedMap.keys.contains("preferredAgent"))
        #expect(!unchangedMap.keys.contains("preferredModel"))

        let pinned = FeedbackMessage(
            text: "Hello", build: nil, images: [], videos: nil, client_ref: "ref-2",
            preferredAgent: .set("claude"), preferredModel: .set("claude-opus-4-6")
        )
        let pinnedMap = try #require(
            try JSONSerialization.jsonObject(with: try JSONEncoder().encode(pinned)) as? [String: Any]
        )
        #expect(pinnedMap["preferredAgent"] as? String == "claude")
        #expect(pinnedMap["preferredModel"] as? String == "claude-opus-4-6")

        let cleared = FeedbackMessage(
            text: "Hello", build: nil, images: [], videos: nil, client_ref: "ref-3",
            preferredAgent: .clear, preferredModel: .clear
        )
        let clearedMap = try #require(
            try JSONSerialization.jsonObject(with: try JSONEncoder().encode(cleared)) as? [String: Any]
        )
        #expect(clearedMap.keys.contains("preferredAgent"))
        #expect(clearedMap["preferredAgent"] is NSNull)
        #expect(clearedMap.keys.contains("preferredModel"))
        #expect(clearedMap["preferredModel"] is NSNull)

        #expect(!pinned.repeats("Hello", [], [], preferredAgent: .unchanged, preferredModel: .unchanged))
        #expect(pinned.repeats("Hello", [], [], preferredAgent: .set("claude"), preferredModel: .set("claude-opus-4-6")))
    }

    @Test func threadAndChatDecodeOptionalPreferredModelFields() throws {
        let threadJSON = #"{"id":"fb_1","title":"Polish chip","createdAt":"2026-12-06T00:00:00Z","preferredAgent":"claude","preferredModel":"claude-opus-4-6"}"#
        let thread = try JSONDecoder().decode(FeedbackThread.self, from: Data(threadJSON.utf8))
        #expect(thread.preferredAgent == "claude")
        #expect(thread.preferredModel == "claude-opus-4-6")

        let chatJSON = #"{"id":"fb_1","messages":[],"isWorking":false,"builderOnline":true,"preferredAgent":"codex","preferredModel":"gpt-5-codex"}"#
        let chat = try JSONDecoder().decode(FeedbackChat.self, from: Data(chatJSON.utf8))
        #expect(chat.preferredAgent == "codex")
        #expect(chat.preferredModel == "gpt-5-codex")
    }

    @Test func modelSelectionFlowsThroughNewChatReplyAndClearBackToAuto() async throws {
        let initialChat = FeedbackChat(
            id: "fb_0123456789abcdef",
            messages: [],
            isWorking: false,
            activity: nil,
            problem: nil,
            costCents: nil,
            builderOnline: true
        )
        let connection = RecordingConnection(chat: initialChat)
        let model = FeedbackRequestsModel(client: FeedbackClient(connection: connection), defaults: nil)

        let route = model.compose(reusing: nil)
        #expect(model.selectedModel(for: route) == .auto)

        let opus = try #require(FeedbackModelOption.defaultOptions.first { $0.id == "claude-opus-4-6" })
        model.selectModel(opus, for: route)
        #expect(model.selectedModel(for: route) == opus)

        model.binding(for: route.box).wrappedValue = "Add dark mode contrast"
        await model.send(route)

        let firstSent = try #require(await connection.sentPayloads.first)
        let firstJSON = try #require(try JSONSerialization.jsonObject(with: firstSent.data) as? [String: Any])
        #expect(firstSent.path == "feedback")
        #expect(firstJSON["preferredAgent"] as? String == "claude")
        #expect(firstJSON["preferredModel"] as? String == "claude-opus-4-6")
        #expect(model.selectedModel(for: "fb_0123456789abcdef") == opus)

        // Switching back to Auto sends explicit null on the follow-up reply to clear the pin.
        model.selectModel(.auto, for: route)
        model.binding(for: route.box).wrappedValue = "Back to automatic routing"
        await model.send(route)

        let sent = await connection.sentPayloads
        #expect(sent.count == 2)
        let secondJSON = try #require(try JSONSerialization.jsonObject(with: sent[1].data) as? [String: Any])
        #expect(sent[1].path == "feedback/fb_0123456789abcdef")
        #expect(secondJSON["preferredAgent"] is NSNull)
        #expect(secondJSON["preferredModel"] is NSNull)
    }
}
