import assert from "node:assert/strict";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  isPackageScope,
  isSanctionedHelper,
  lintRepository,
  lintSource,
  stripCommentsAndStrings,
} from "./keyboard-dismissal-lint.mjs";

const rules = (filePath, source) => lintSource(filePath, source).map((v) => v.rule);

test("scopes lint strictly to Sources/FeedbackKit and exempts the one sanctioned helper", () => {
  assert.equal(isPackageScope("Sources/FeedbackKit/FeedbackListView.swift"), true);
  assert.equal(isPackageScope("Sources/FeedbackKit/FeedbackKeyboardDismissal.swift"), true);
  assert.equal(isPackageScope("Tests/FeedbackKitTests/Unit/FeedbackSearchTests.swift"), false);
  assert.equal(isSanctionedHelper("Sources/FeedbackKit/FeedbackKeyboardDismissal.swift"), true);
  assert.equal(isSanctionedHelper("Sources/FeedbackKit/FeedbackKeyboardDismissal+UIKit.swift"), false);

  const sanctionedSource = `
    extension View {
      func feedbackKeyboardDismissal() -> some View {
        scrollDismissesKeyboard(.interactively)
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/FeedbackKeyboardDismissal.swift", sanctionedSource), []);
});

test("fails on raw .scrollDismissesKeyboard, .dismissesKeyboard, UIKit resign, and naive .onTapGesture dismissal", () => {
  const bad = `
    struct SampleView: View {
      @FocusState private var isWriting: Bool
      var body: some View {
        ScrollView {
          TextField("Search", text: .constant(""))
        }
        .scrollDismissesKeyboard(.interactively)
        .dismissesKeyboard($isWriting)
        .onTapGesture {
          isWriting = false
        }
        .onTapGesture(count: 1) {
          UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/SampleView.swift", bad), [
    "missing-keyboard-dismissal",
    "raw-scroll-dismisses-keyboard",
    "raw-scroll-dismisses-keyboard",
    "raw-keyboard-dismiss-action",
    "raw-keyboard-dismiss-action",
    "raw-keyboard-dismiss-action",
  ]);
});

test("fails when a scrollable container capable of hosting text input lacks .feedbackKeyboardDismissal()", () => {
  const missingOnList = `
    struct ListScreen: View {
      var body: some View {
        List {
          Text("Row")
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/ListScreen.swift", missingOnList), ["missing-keyboard-dismissal"]);

  const missingOnChat = `
    struct ChatScreen: View {
      var body: some View {
        ChatView(messages: [])
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/ChatScreen.swift", missingOnChat), ["missing-keyboard-dismissal"]);

  const missingOnForm = `
    struct SettingsForm: View {
      var body: some View {
        Form {
          TextField("URL", text: .constant(""))
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/SettingsForm.swift", missingOnForm), ["missing-keyboard-dismissal"]);

  const missingOnInputScroll = `
    struct ComposerScroll: View {
      var body: some View {
        ScrollView {
          TextEditor(text: .constant(""))
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/ComposerScroll.swift", missingOnInputScroll), [
    "missing-keyboard-dismissal",
  ]);
});

test("passes when .feedbackKeyboardDismissal() is chained directly or applied on an enclosing helper wrapper", () => {
  const direct = `
    struct GoodList: View {
      var body: some View {
        List {
          Text("Row")
        }
        .listStyle(.plain)
        .feedbackKeyboardDismissal()
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/GoodList.swift", direct), []);

  const searchListMode = `
    struct SearchList: View {
      var body: some View {
        List {
          Text("Row")
        }
        .feedbackKeyboardDismissal(.searchList)
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/SearchList.swift", searchListMode), []);

  const helperWrapper = `
    struct GoodWrapper: View {
      let hasSelection: Bool
      @ViewBuilder func styledList<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        let base = Group {
          if hasSelection {
            List(selection: .constant(nil)) { content() }
          } else {
            List { content() }
          }
        }
        base.feedbackKeyboardDismissal()
      }
      var body: some View { EmptyView() }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/GoodWrapper.swift", helperWrapper), []);
});

test("allows horizontal-only ScrollView pill strips, non-input vertical ScrollViews, comments, and strings", () => {
  const horizontalStrip = `
    struct PillBar: View {
      var body: some View {
        ScrollView(.horizontal) {
          HStack { Text("All") }
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/PillBar.swift", horizontalStrip), []);

  const commentsAndStrings = `
    /// Example doc comment mentioning .scrollDismissesKeyboard(.interactively) and List { }
    struct DocOnly: View {
      let sample = ".scrollDismissesKeyboard(.immediately) resignFirstResponder"
      var body: some View {
        Text(sample)
          .onTapGesture(perform: open)
      }
      func open() {}
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/DocOnly.swift", commentsAndStrings), []);

  const readOnlyVerticalScroll = `
    struct ReadOnlyPreview: View {
      var body: some View {
        ScrollView {
          Text("Static preview with no text input")
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/ReadOnlyPreview.swift", readOnlyVerticalScroll), []);
});

test("honors explicit inline opt-out with non-empty reason and rejects bare opt-outs", () => {
  const allowedWithReason = `
    struct ExemptList: View {
      var body: some View {
        // keyboard-dismissal-lint: allow static read-only preview outside input flows
        List {
          Text("Static")
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/ExemptList.swift", allowedWithReason), []);

  const bareOptOut = `
    struct BareOptOut: View {
      var body: some View {
        // keyboard-dismissal-lint: allow
        List {
          Text("Static")
        }
      }
    }
  `;
  assert.deepEqual(rules("Sources/FeedbackKit/BareOptOut.swift", bareOptOut), ["missing-keyboard-dismissal"]);
});

test("preserves line numbers across nested comments and multiline strings", () => {
  const source = [
    "/* outer /* nested */ still comment",
    "   .scrollDismissesKeyboard(.immediately) */",
    'let note = """',
    ".scrollDismissesKeyboard(.immediately)",
    '"""',
    "let ok = true",
  ].join("\n");
  const stripped = stripCommentsAndStrings(source);
  assert.equal(stripped.split("\n").length, source.split("\n").length);
  assert.equal(stripped.includes("scrollDismissesKeyboard"), false);
  assert.equal(stripped.includes("let ok = true"), true);
});

test("current FeedbackKit source tree passes with zero violations and zero exemptions", () => {
  const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  const result = lintRepository(repoRoot);
  assert.ok(result.filesScanned > 20, `expected >20 Swift files, got ${result.filesScanned}`);
  assert.deepEqual(result.violations, []);
});
