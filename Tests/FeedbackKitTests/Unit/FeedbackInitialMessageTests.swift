@testable import FeedbackKit
import FeedbackKitTestSupport
import Foundation
import Testing

/// Initial request preview, truncation rules, expand/collapse state, and backward-compatible decoding.
@MainActor
struct FeedbackInitialMessageTests {
    @Test func threadDecodesInitialMessageAndStaysBackwardCompatible() throws {
        let withInitial = #"""
        {"id": "fb_1", "title": "Bigger sync button", "createdAt": "2026-11-28T10:00:00Z",
         "initialMessage": "  Make the sync button bigger.\n\nIt is hard to hit one-handed.  "}
        """#
        let decoded = try JSONDecoder().decode(FeedbackThread.self, from: Data(withInitial.utf8))
        #expect(decoded.title == "Bigger sync button")
        #expect(decoded.initialMessage == "Make the sync button bigger.\n\nIt is hard to hit one-handed.")

        // Older Worker without initialMessage, explicit null, blank text, or unexpected type all decode to nil.
        for extra in ["", #", "initialMessage": null"#, #", "initialMessage": "   \n  ""#, #", "initialMessage": 42"#] {
            let json = #"{"id": "fb_2", "title": "Older row", "createdAt": "2026-11-28T10:00:00Z"\#(extra)}"#
            let thread = try JSONDecoder().decode(FeedbackThread.self, from: Data(json.utf8))
            #expect(thread.initialMessage == nil)
        }
    }

    @Test func initialMessageRoundTripsThroughEncodingAndAttentionUpdates() throws {
        let original = FeedbackThread(
            id: "fb_1", title: "Sync button size", createdAt: "2026-11-28T10:00:00Z",
            initialMessage: "Make the sync button bigger on the phone toolbar."
        )
        let data = try JSONEncoder().encode(original)
        let roundTripped = try JSONDecoder().decode(FeedbackThread.self, from: data)
        #expect(roundTripped == original)
        #expect(original.asked().initialMessage == original.initialMessage)
        #expect(original.answered().initialMessage == original.initialMessage)
    }

    @Test func previewHidesBlankOrDuplicateMessagesAndShowsDistinctOrMultiLineRequests() {
        #expect(FeedbackInitialMessage.previewText(title: "Export CSV", initialMessage: nil) == nil)
        #expect(FeedbackInitialMessage.previewText(title: "Export CSV", initialMessage: "   \n ") == nil)
        #expect(FeedbackInitialMessage.previewText(title: "Export CSV", initialMessage: "Export CSV") == nil)
        #expect(FeedbackInitialMessage.previewText(title: "Export CSV", initialMessage: "  Export CSV  ") == nil)

        let multiLine = "Export CSV\nInclude dates and tags."
        #expect(FeedbackInitialMessage.previewText(title: "Export CSV", initialMessage: multiLine) == multiLine)

        let distinct = "Settings still shows a bright white background in dark mode."
        #expect(FeedbackInitialMessage.previewText(title: "Settings dark mode", initialMessage: distinct) == distinct)
    }

    @Test func truncationAndToggleVisibilityRulesHandleShortAndLongMessages() {
        // Collapsing blank lines keeps the 3-line preview dense without losing paragraphs when expanded.
        #expect(FeedbackInitialMessage.collapsedText("First paragraph.\n\n  \nSecond paragraph.") == "First paragraph.\nSecond paragraph.")

        // Explicit line counts.
        #expect(!FeedbackInitialMessage.hasMoreLinesThanPreview("Line 1\n\nLine 2\nLine 3"))
        #expect(FeedbackInitialMessage.hasMoreLinesThanPreview("Line 1\nLine 2\nLine 3\nLine 4"))

        // Measured heights.
        #expect(!FeedbackInitialMessage.isTruncated(collapsedHeight: 0, fullHeight: 80))
        #expect(!FeedbackInitialMessage.isTruncated(collapsedHeight: 54, fullHeight: 54.5))
        #expect(FeedbackInitialMessage.isTruncated(collapsedHeight: 54, fullHeight: 112))

        // Short messages hide the toggle; truncated or expanded rows show it.
        #expect(!FeedbackInitialMessage.showsToggle(isExpanded: false, isTruncated: false))
        #expect(FeedbackInitialMessage.showsToggle(isExpanded: false, isTruncated: true))
        #expect(FeedbackInitialMessage.showsToggle(isExpanded: true, isTruncated: false))
        #expect(FeedbackInitialMessage.showsToggle(isExpanded: true, isTruncated: true))

        #expect(FeedbackInitialMessage.toggleLabel(isExpanded: false) == "Show more")
        #expect(FeedbackInitialMessage.toggleLabel(isExpanded: true) == "Show less")
        #expect(FeedbackInitialMessage.toggleSymbol(isExpanded: false) == "chevron.down")
        #expect(FeedbackInitialMessage.toggleSymbol(isExpanded: true) == "chevron.up")
    }

    @Test func sampleTitleMatchesWorkerTitleTruncation() {
        #expect(FeedbackInitialMessage.sampleTitle(from: "") == "Screenshot")
        #expect(FeedbackInitialMessage.sampleTitle(from: "   \n ") == "Screenshot")
        #expect(FeedbackInitialMessage.sampleTitle(from: "First line\nSecond line") == "First line")
        let long = String(repeating: "a", count: 80) + "\nSecond line"
        let title = FeedbackInitialMessage.sampleTitle(from: long)
        #expect(title.count == 60 && title.hasSuffix("…"))
    }

    @Test func modelTogglesRowExpansionIndependentlyPerThread() {
        let model = FeedbackRequestsModel(client: FeedbackHTTP().client, defaults: nil)
        #expect(!model.isExpanded("fb_1"))
        #expect(!model.isExpanded("fb_2"))

        model.toggleExpanded("fb_1")
        #expect(model.isExpanded("fb_1"))
        #expect(!model.isExpanded("fb_2"))

        model.toggleExpanded("fb_2")
        #expect(model.isExpanded("fb_1"))
        #expect(model.isExpanded("fb_2"))

        model.toggleExpanded("fb_1")
        #expect(!model.isExpanded("fb_1"))
        #expect(model.isExpanded("fb_2"))
    }
}
