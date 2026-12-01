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

        // Auto-derived first-line title strips the already-shown first line so the preview never duplicates it.
        let multiLine = "Export CSV\nInclude dates and tags."
        #expect(FeedbackInitialMessage.display(title: "Export CSV", initialMessage: multiLine) == .init(
            primary: "Export CSV", primaryIsRawMessage: false, preview: "Include dates and tags."
        ))

        // Distinct agentic title shows the full original message cleanly underneath.
        let distinct = "Settings still shows a bright white background in dark mode."
        #expect(FeedbackInitialMessage.display(title: "Settings dark mode", initialMessage: distinct) == .init(
            primary: "Settings dark mode", primaryIsRawMessage: false, preview: distinct
        ))
    }

    @Test func autoTruncatedTitlesDoNotDuplicateRawMessageText() {
        // Single-paragraph raw message whose title was auto-truncated at 60 chars renders once as the expandable
        // primary message instead of repeating the same text across title and preview.
        let singleParagraph = "Where is this supposed to show up? I tapped on it and could not find the screen after opening the alert."
        let autoTitle = FeedbackInitialMessage.sampleTitle(from: singleParagraph)
        #expect(autoTitle.hasSuffix("…"))
        #expect(FeedbackInitialMessage.display(title: autoTitle, initialMessage: singleParagraph) == .init(
            primary: singleParagraph, primaryIsRawMessage: true, preview: nil
        ))

        // ASCII "..." truncation from older callers is also recognized as auto-derived.
        let asciiTruncated = "\(singleParagraph.prefix(40))..."
        #expect(FeedbackInitialMessage.display(title: asciiTruncated, initialMessage: singleParagraph) == .init(
            primary: singleParagraph, primaryIsRawMessage: true, preview: nil
        ))

        // Multi-line message whose line 1 was auto-truncated recovers the full line 1 as headline and shows only the
        // remaining lines below as the preview.
        let multiLine = "Release candidate v1.20.0 failed while validating the iOS package build\nStep: smoke test\nExit code: 1"
        let multiTitle = FeedbackInitialMessage.sampleTitle(from: multiLine)
        #expect(FeedbackInitialMessage.display(title: multiTitle, initialMessage: multiLine) == .init(
            primary: "Release candidate v1.20.0 failed while validating the iOS package build",
            primaryIsRawMessage: false,
            preview: "Step: smoke test\nExit code: 1"
        ))
    }

    @Test func shippedChipsHideDuringActiveWorkAndDeduplicateOnMain() {
        let url = URL(string: "https://github.com/acme/app")!
        let onMain = FeedbackShipped(commits: [
            .init(sha: "a", title: "fix", url: url, checks: .success, release: nil),
        ], prs: [])
        let failedOnMain = FeedbackShipped(commits: [
            .init(sha: "a", title: "fix", url: url, checks: .failure, release: nil),
        ], prs: [])
        let released = FeedbackShipped(commits: [
            .init(sha: "a", title: "fix", url: url, checks: .success,
                  release: .init(tag: "v1.0.0", name: "Build 41", url: url)),
        ], prs: [])
        let openPR = FeedbackShipped(commits: [], prs: [
            .init(number: 57, title: "Fix typo", url: url, state: .open, checks: .pending),
        ])

        // Active work never shows a contradictory prior "main" or release chip.
        #expect(!FeedbackInitialMessage.showsShippedChips(status: .queued, shipped: onMain))
        #expect(!FeedbackInitialMessage.showsShippedChips(status: .building(activity: "Testing"), shipped: onMain))
        #expect(!FeedbackInitialMessage.showsShippedChips(status: .building(activity: nil), shipped: released))

        // Merged-on-main status already renders green "Merged", so the duplicate "main" chip is suppressed.
        #expect(!FeedbackInitialMessage.showsShippedChips(status: .onMain, shipped: onMain))

        // Distinct metadata chips (release name, PR number, failed-check location, or question context) remain visible.
        #expect(FeedbackInitialMessage.showsShippedChips(status: .released(released.commits[0].release!), shipped: released))
        #expect(FeedbackInitialMessage.showsShippedChips(status: .pullRequestOpen, shipped: openPR))
        #expect(FeedbackInitialMessage.showsShippedChips(status: .checksFailed, shipped: failedOnMain))
        #expect(FeedbackInitialMessage.showsShippedChips(status: .needsYou, shipped: onMain))
        #expect(!FeedbackInitialMessage.showsShippedChips(status: .idle, shipped: nil))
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
