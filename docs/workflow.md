# CI workflow

FeedbackKit follows Jai's personal CI standard ([personal-ci-standard.md](https://github.com/jai/skills/blob/main/jstack/skills/personal-projects/references/personal-ci-standard.md), Part 1). This file is Part 2 for this repo: what FeedbackKit runs, where, and each deviation from Part 1.

## Release scope and compatibility

`kit` names FeedbackKit's existing co-versioned source release: Swift SDK, Feedback Worker and Python/menu runner all come from the same `vX.Y.Z` tag. The sample Worker and Demo are test/example consumers. This preserves the existing public SwiftPM tags, the Python updater's latest-source-release lookup and the floating `runner-menu` prerelease asset (`FeedbackKitRunner.zip`).

`lint-kit`, `test-unit-kit` and `test-integration-kit` run on affected trusted `main` pushes, reusable RC calls and manual dispatch. `test-ui-kit` runs from `release` (and manual dispatch), with complete iOS and macOS test plans. `lint-workflows` runs actionlint when workflow files change.

`generate-release-candidate` is dispatch-only for the external clock; the release clock dispatches it every three hours. It reads conventional commits with git-cliff, skips an unchanged candidate, and retains `rc-kit-v<version>-<commit>`. A queued/running kit release prevents another candidate. `release` runs lint and units first, then integration, then UI after cheaper gates. Only after all pass does publishing acquire an App token and tag the tested commit `vX.Y.Z`. Source-release publication starts `deploy-kit` to deploy the authenticated Worker/migrations and publish the menu asset. `deploy-sample` retains the explicit manual deploy/teardown interface for the example backend.

## Test boundaries and ownership

- Swift `FeedbackKitTests`: isolated request/delivery/sample logic, scripted HTTP, injected clock/build/preferences. `FeedbackKitIntegrationTests`: real preferences and local ACP/REST interactions. `FeedbackKitRenderingTests`: macOS pixel-rendering UI checks, run in the macOS UI lane before the app plan. Shared chat delivery tick rendering, generic controls and screenshot viewer gestures belong to AgentChatKit.
- Worker: pure units with network disabled and shuffled order; local integration tests use actual SQLite/migrations or server/adapter contracts.
- Sample Worker: isolated authentication/config units, network disabled and shuffled.
- Python runner: isolated units with sockets disabled and shuffled; filesystem/Git/process integrations stay separate. Standard-library `unittest discover` still discovers all tests without pytest installed.
- Menu core: isolated policy/decoding cases. Bundle compilation belongs to lint/build, not a unit test.
- Demo UI: full `SDK-iOS` and `SDK-macOS` targets against mock data or the matching local ACP dev host; only Feedback-owned screen flows and adapters remain.

## Preparation, validation and cleanup

Run `mise trust`, then `make worker-setup sample-setup runner-setup`. Node 26.13.1, Python 3.14 and Python test packages are pinned. `make setup` also installs pre-commit/pre-push hooks. Before commit the native tools fix only staged files, stage their output, then `make lint-kit` validates formatting, static analysis (including `scripts/keyboard-dismissal-lint.mjs`), typechecks, package/menu builds and public API compatibility. Before push `make test-unit-kit` runs isolated units only (including `scripts/keyboard-dismissal-lint.test.mjs`). `make fix FILES=...` is the same native-fix entry point.

### Keyboard-dismissal CI lint guard

`scripts/keyboard-dismissal-lint.mjs` runs as part of `make kit-lint` (`lint-kit` in CI and pre-commit) and its unit suite (`scripts/keyboard-dismissal-lint.test.mjs`) runs in `make kit-test` (`test-unit-kit` in CI and pre-push). It enforces two invariants across `Sources/FeedbackKit/`:

1. **Sanctioned helper required on scrollable input containers (`missing-keyboard-dismissal`)**: every vertical scrollable container capable of hosting text input (`List`, `Form`, `ChatView`, `ChatScroll`, `ChatThreadList`, or vertical `ScrollView` in a file with text/search input) must apply `.feedbackKeyboardDismissal()`. Horizontal-only pill strips (`ScrollView(.horizontal)`) are excluded automatically.
2. **No raw dismissal outside the helper (`raw-scroll-dismisses-keyboard`, `raw-keyboard-dismiss-action`)**: raw `.scrollDismissesKeyboard(...)`, `.dismissesKeyboard(...)`, `resignFirstResponder`, `.endEditing(...)`, and naive `.onTapGesture` focus-clearing blocks are forbidden outside `Sources/FeedbackKit/FeedbackKeyboardDismissal.swift`.

Genuine read-only exceptions may opt out inline with `// keyboard-dismissal-lint: allow <reason>` (a non-empty reason is required; bare opt-outs fail CI).

Native Swift/AppKit checks, native UI and the menu bundle use GitHub-hosted `xcode-27` runners. Workflow lint, release metadata and Worker deployment run on hosted Ubuntu. Main lint also compiles both Demo platforms and the menu bundle, so every shipped target is built.

Each job prepares its dependencies, then runs its named target. Integration/UI prepares a matching ACP host and checks its ready signal; cleanup stops only its recorded PID. UI creates/deletes its own simulator and, on failure, uploads original xcresult bundles, host logs and optional screenshots before cleanup, retained three days. GitHub discards each job's VM afterward.

`make lint` runs all lint targets. `make all-tests` runs the three layers with UI destination/local host explicitly prepared.

## Deviations from Part 1

Each names what it changes in `personal-ci-standard.md`, why, and Jai's approval.

- **Co-versioned `kit` releases as `v<version>`** (Swift SDK, Worker and Python/menu runner share one `vX.Y.Z` tag for SwiftPM and updater compatibility). Approved by Jai, 2026-11-29.
- **`deploy-sample.yml`** provides explicit manual deploy/teardown for the example `sample-worker/` outside the standard table. Approved by Jai, 2026-11-29.
- **`deploy-kit.yml` triggers on `release: [published]`** rather than `push: tags: ["v*"]` so the GitHub Release exists before publishing the `runner-menu` asset. Approved by Jai, 2026-11-29.
- **`test-ui-kit.yml` runs on RCs and manual dispatch only**, not on `main` pushes, to keep hosted Mac usage bounded. Approved by Jai, 2026-11-29.
