# CI workflow

FeedbackKit follows Jai's personal CI standard ([personal-ci-standard.md](https://github.com/jai/skills/blob/main/jstack/skills/personal-projects/references/personal-ci-standard.md), Part 1). This file is Part 2 for this repo: what FeedbackKit runs, where, and each deviation from Part 1.

## Release scope and compatibility

`kit` names FeedbackKit's existing co-versioned source release: Swift SDK, Feedback Worker and Python/menu runner all come from the same `vX.Y.Z` tag. The sample Worker and Demo are test/example consumers. This preserves the existing public SwiftPM tags, the Python updater's latest-source-release lookup and the floating `runner-menu` prerelease asset (`FeedbackKitRunner.zip`).

`lint-kit`, `test-unit-kit` and `test-integration-kit` run on affected trusted `main` pushes, reusable RC calls and manual dispatch. `test-ui-kit` runs from `release` (and manual dispatch), with complete iOS and macOS test plans. `lint-workflows` runs actionlint when workflow files change.

`generate-release-candidate` is dispatch-only for the external clock; the release clock dispatches it every three hours. It reads conventional commits with git-cliff over the kit's paths only (`scripts/kit-release.sh`: `rex-runner/` is internal tooling installed from `main`, so its commits never bump the kit or reach its notes), skips reverted commits and a candidate whose kit paths match the last release, and retains `rc-kit-v<version>-<commit>`. A queued/running kit release prevents another candidate. `release` runs lint and units first, then integration, then UI after cheaper gates. Only after all pass does publishing acquire an App token and tag the tested commit `vX.Y.Z`. Source-release publication starts `deploy-kit` to deploy the authenticated Worker/migrations and publish the menu asset. `deploy-sample` retains the explicit manual deploy/teardown interface for the example backend.

## Test boundaries and ownership

- Go runner: the separate `rex-runner` workflow runs `go vet` and uncached race tests on Ubuntu for pull requests and pushes to `main` that touch `rex-runner/` or the workflow itself. Locally, `make rex-runner-lint` and `make rex-runner-test` also run under `lint-kit` and `test-unit-kit`. Both environments select Go from `rex-runner/go.mod`.
- Swift `FeedbackKitTests`: isolated request/delivery/sample logic, scripted HTTP, injected clock/build/preferences. `FeedbackKitIntegrationTests`: real preferences and local ACP/REST interactions. `FeedbackKitRenderingTests`: macOS pixel-rendering UI checks, run in the macOS UI lane before the app plan. Shared chat delivery tick rendering, generic controls and screenshot viewer gestures belong to AgentChatKit.
- Worker: pure units with network disabled and shuffled order; local integration tests use actual SQLite/migrations or server/adapter contracts.
- Sample Worker: isolated authentication/config units, network disabled and shuffled.
- Python runner: isolated units with sockets disabled and shuffled; filesystem/Git/process integrations stay separate. Standard-library `unittest discover` still discovers all tests without pytest installed.
- Menu core: isolated policy/decoding cases. Bundle compilation belongs to lint/build, not a unit test.
- Demo UI: full `SDK-iOS` and `SDK-macOS` targets against mock data or the matching local ACP dev host; only Feedback-owned screen flows and adapters remain.

## Test pyramid and RC escapes

`scripts/test_pyramid.py` (the same file in each personal repo) counts each component's tests per layer from `test-layers.json`, which maps every test folder to the runner and layer it runs in. Each component's lint fails when a layer gets more tests than a lower one beyond the gaps recorded in its `baseline`, or when a file declares tests that no suite owns. `python3 -I scripts/test_pyramid.py count --files` lists the counts; `suspects` lists files that may sit in the wrong layer; `baseline` records a gap that shrank.

A test that first fails at a release candidate escaped the push checks. Its fix commit carries the trailer `RC-Escape: <TestClass/testMethod>`, adds a test in a lower layer that fails without the fix: UI tests run only at the release candidate, so the lower-layer test, which runs on every push, is the push-side fix. Lint checks each such commit of the push (`escapes`).

## Preparation, validation and cleanup

Run `mise trust`, then `make worker-setup sample-setup runner-setup`. Node 26.13.1, Python 3.14 and Python test packages are pinned. `make setup` also installs pre-commit/pre-push hooks.

Before commit, `make fix FILES=...` fixes staged files and the hook stages the results. Staged paths select which components to lint and type-check, including deleted files and both sides of a move. Swift and Xcode changes, including package and lint configuration, run `make lint-swift` for Apple lint, both Swift builds and the public API check. Changes to `worker/src/token.ts` also select the sample Worker. Both test pyramids are checked on every commit.

Before push, `make test-unit-kit` runs isolated units on matching paths. The CI lint job still runs the full `make lint-kit`.

### apple-lint

`scripts/apple-lint.mjs` runs the pinned [apple-lint](https://github.com/jai/apple-lint) release in `make kit-lint`; in CI, `lint-kit` runs it on Linux too. `.apple-lint.json` sets what it checks here. Two rules matter most in this kit:

- **`missing-keyboard-dismissal` and `raw-keyboard-dismissal`**: a scrollable container that can hold text input applies `.feedbackKeyboardDismissal()`, and nothing outside `FeedbackKeyboardDismissal.swift` dismisses the keyboard.
- **`no-main-thread-heavy-call`**: `FeedbackSearchIndex.build` stays off the main actor.

An exception is `// apple-lint: allow <rule>: <reason>`. `apple-lint-baseline.json` lists known debt and can only shrink.

Native Swift/AppKit checks, native UI and the menu bundle use GitHub-hosted `xcode-27` runners. Workflow lint, release metadata and Worker deployment run on hosted Ubuntu. Main lint also compiles both Demo platforms and the menu bundle, so every shipped target is built.

Each job prepares its dependencies, then runs its named target. Integration/UI prepares a matching ACP host and checks its ready signal; cleanup stops only its recorded PID. UI creates/deletes its own simulator and, on failure, uploads original xcresult bundles, host logs and optional screenshots before cleanup, retained three days. GitHub discards each job's VM afterward.

`make lint` runs all lint targets. `make all-tests` runs the three layers with UI destination/local host explicitly prepared.

## Deviations from Part 1

Each names what it changes in `personal-ci-standard.md`, why, and Jai's approval.

- **Co-versioned `kit` releases as `v<version>`** (Swift SDK, Worker and Python/menu runner share one `vX.Y.Z` tag for SwiftPM and updater compatibility). Approved by Jai, 2026-11-29.
- **`deploy-sample.yml`** provides explicit manual deploy/teardown for the example `sample-worker/` outside the standard table. Approved by Jai, 2026-11-29.
- **`deploy-kit.yml` triggers on `release: [published]`** rather than `push: tags: ["v*"]` so the GitHub Release exists before publishing the `runner-menu` asset. Approved by Jai, 2026-11-29.
- **`deploy-kit.yml` goes forward only.** The `forward-only` job refuses a release tag that is equal to, or an ancestor of, another `vX.Y.Z` tag. The one way back is a manual run with `rollback=true`, a `tag` and a required `reason`; the run summary records it. Added 2026-12-17 on Jai's direction after a Worker release went backwards (jai/agent-pager).
- **`test-ui-kit.yml` runs on RCs and manual dispatch only**, not on `main` pushes, to keep hosted Mac usage bounded. Approved by Jai, 2026-11-29.
- **Test pyramid and RC-escape checks in lint.** Each `lint-<component>` also runs `scripts/test_pyramid.py check` (fails on a new or growing layer inversion against `test-layers.json`) and `escapes` (an `RC-Escape:` fix commit must add a lower-layer test). Part 1 has no such check. Why: iOS RC 1.40.4/1.41.0 failed on a Mac UI test the push selection skipped (2705285b). Approved by Jai, 2026-12-12, Agent Pager question q_01M9KWC921AH03A1706N8WCGMG: "Approve all three changes now".
