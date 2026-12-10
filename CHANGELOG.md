# Changelog

## [0.11.0](https://github.com/jai/feedbackkit/compare/v0.10.0...v0.11.0) (2026-11-18)


### Features

* **runner:** a message's videos are fetched with /runner/media and saved beside its screenshots, and the agent is told each one's file and length and how to make stills from it (ffmpeg, else frames.swift with AVFoundation) ([#4](https://github.com/jai/feedbackkit/issues/4)) ([03fc619](https://github.com/jai/feedbackkit/commit/03fc619eaa213e6def4dc89a74b638319a0dbb8d))
* **worker:** videos on a message: POST /v2/feedback/uploads asks for room and PUT sends the bytes raw to R2, a message names them in videos, the chat and the live stream serve them, and the runner's claim lists them for /runner/media ([#4](https://github.com/jai/feedbackkit/issues/4)) ([d2f6c37](https://github.com/jai/feedbackkit/commit/d2f6c37bcce9726a106ea0fc55f4be40264c835b))

## [0.10.0](https://github.com/jai/feedbackkit/compare/v0.9.0...v0.10.0) (2026-11-18)


### Features

* each feedback row says where it stands (Queued, Building, PR open, On main, Checks failed, Released, Needs you); a released chat ends with its release ([#20](https://github.com/jai/feedbackkit/issues/20)) ([d1be311](https://github.com/jai/feedbackkit/commit/d1be31123e8d0e0ce6840d42c44aa8e4c496d558))


### Bug Fixes

* **runner:** a full clone from before worktrees whose folder is gone counts as removed, like a worktree, instead of kept for Jai every day ([4e1e641](https://github.com/jai/feedbackkit/commit/4e1e6414f9742378c7caebc61daaf632be15a47f))

## [0.9.0](https://github.com/jai/feedbackkit/compare/v0.8.0...v0.9.0) (2026-11-16)


### Features

* archive a feedback chat on this device — a long press or right-click, "Show archived (N)", Unarchive ([#14](https://github.com/jai/feedbackkit/issues/14)) ([e1488e8](https://github.com/jai/feedbackkit/commit/e1488e8c2e4a89f87fc631f7bd9fc2e815cb2dc5))

## [0.8.0](https://github.com/jai/feedbackkit/compare/v0.7.1...v0.8.0) (2026-11-16)


### Features

* the Feedback chat uses AgentChatKit's ChatWorkingLine and ChatView emptyText ([#16](https://github.com/jai/feedbackkit/issues/16)) ([890b926](https://github.com/jai/feedbackkit/commit/890b926b992c9c033f17e2d426fcccf469c8daac))


### Bug Fixes

* take AgentChatKit 0.7.1, whose LiveChatModel no longer awaits a stored pause closure that crashed macOS 26.5 (SIGBUS) ([#17](https://github.com/jai/feedbackkit/issues/17)) ([815ed4f](https://github.com/jai/feedbackkit/commit/815ed4fdc6821c74f33a880c6ace643792aa05dc))

## [0.7.1](https://github.com/jai/feedbackkit/compare/v0.7.0...v0.7.1) (2026-11-16)


### Bug Fixes

* **runner:** the runner's and the menu bar app's installs register a launchd job only for a new or changed plist, and replace only files that changed ([#11](https://github.com/jai/feedbackkit/issues/11)) ([8c2ab72](https://github.com/jai/feedbackkit/commit/8c2ab722f28f94797742b130629b8e675f8b896c))

## [0.7.0](https://github.com/jai/feedbackkit/compare/v0.6.1...v0.7.0) (2026-11-16)


### Features

* **runner:** the runner keeps itself current — hourly, between ticks, it installs the newest FeedbackKit release that changes runner/: fetch, test, install.py, restart through launchd ([#11](https://github.com/jai/feedbackkit/issues/11)) ([a22556f](https://github.com/jai/feedbackkit/commit/a22556f928257b8367df51187b8ce58ede0f9760))
* **runner:** the runner restarts onto Agent Pager's hub when the hub files it imported change, so it never runs an old hub after a reinstall ([#11](https://github.com/jai/feedbackkit/issues/11)) ([d8af962](https://github.com/jai/feedbackkit/commit/d8af96284b23557e696feb0d1d25e188fa13925e))


### Bug Fixes

* a legacy chat whose agent is idle is read every 15 s, not every 3 s ([#12](https://github.com/jai/feedbackkit/issues/12)) ([3373e04](https://github.com/jai/feedbackkit/commit/3373e04c643e566f3b954a5541b3602ed1cec4b3))
* **runner:** a self-update removes the releases it fetched before, so the update folder holds one release ([#11](https://github.com/jai/feedbackkit/issues/11)) ([43a8240](https://github.com/jai/feedbackkit/commit/43a82408629c156beb10e470f9a4ed2552efe9d0))

## [0.6.1](https://github.com/jai/feedbackkit/compare/v0.6.0...v0.6.1) (2026-11-16)


### Bug Fixes

* a Feedback screen hosted outside a SwiftUI scene goes live — the app's own state counts as foreground, not only scenePhase ([#9](https://github.com/jai/feedbackkit/issues/9)) ([7759ddf](https://github.com/jai/feedbackkit/commit/7759ddf298324ceba1f2a405abc812e85539cee6))
* **runner:** clones it prepares commit with the personal address, not the work address ([865d19e](https://github.com/jai/feedbackkit/commit/865d19eb34040a13f28b74e8217a452181398774))

## [0.6.0](https://github.com/jai/feedbackkit/compare/v0.5.0...v0.6.0) (2026-11-16)


### Features

* a message's screenshots show as thumbnails while it sends, and open on a tap ([#4](https://github.com/jai/feedbackkit/issues/4)) ([30836b7](https://github.com/jai/feedbackkit/commit/30836b724f2405fa64ee9fc2409b05e048ad520e))
