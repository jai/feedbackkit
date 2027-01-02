# feedbackkit-runner (Go)

Nondestructive Go binary (`feedbackkit-runner`, with backwards-compatible `rex-runner` symlink) for the FeedbackKit Rex Loop. Runs in parallel with the existing Python runner (`runner/`) without modifying or claiming its chats unless apps are explicitly opted in.

## Design

- **No external Go dependencies:** standard library Go (`go 1.25+`), compiled to a single binary (`~/.local/bin/feedbackkit-runner`) with a backwards-compatible `~/.local/bin/rex-runner -> feedbackkit-runner` symlink so existing scripts and in-flight builders keep working.
- **Nondestructive by default:** `feedbackkit-runner serve` leaves `--claim-apps` empty by default so it never claims Worker messages belonging to another runner until apps are explicitly opted in via `config.json` (`claim_apps`) or `--claim-apps`.
- For an opted-in [test app](../docs/api.md#the-test-app), the Rex runner replies with `echo: <text>` and marks the message delivered without involving a coordinator, builder, or issue tracker.
- **Per-run isolation & reboot recovery:** every spawned builder gets its own folder (`~/Developer/feedback-runs/<chat>/`) and `run.json` manifest (`chat_id`, `repo`, `agent`, `session_id`, `rex_window_id`, `status`). `feedbackkit-runner boot` restores the `feedback-loop` Rex session, Tab 1 coordinator, optional Tab 2 orchestrator, and any unfinished Claude, Codex, or Antigravity builder tabs.
- **Serialized FIFO inbox (2-layer or 3-layer):**
  - **2-layer mode (default, 100% backwards-compatible):** all events append to `inbox.jsonl` (file-locked) and drain into Tab 1 (`coordinator`) when OSC 7501 reports `idle` or `done`.
  - **3-layer mode (`"orchestrator_enabled": true` in `config.json` or `FEEDBACK_ORCHESTRATOR_ENABLED=1`):**
    - **Tab 1 (Coordinator Main, `inbox.jsonl`):** receives ONLY `[new_chat]`, `[user_reply]`, and clean `[orchestrator_report]` handbacks. Delegates work via `feedbackkit-runner delegate --chat <id> --brief "..."`.
    - **Tab 2 (Orchestrator, `orchestrator.inbox.jsonl`, default `agy` `gemini-4-neon-high`):** receives `[main_brief]` delegations and ALL noisy `[spawned]`, `[builder_update]`, `[builder_blocked]`, and `[reap_notice]` builder traffic. Manages builders, checks CI, bounces failures back silently, and escalates to Tab 1 via `feedbackkit-runner report --to main --chat <id> ...` only when verified done or genuinely needing user input.
- **The runner types into its own tabs:** it pastes a batch through Rex only while the agent is at rest, its input box is empty and the same process holds the tab, and checks the process again before Enter. The batch stays queued until OSC 7501 confirms the turn. After three unconfirmed sends the runner alerts, then tries again every hour with a new alert; it never gives up. If a draft blocks delivery, it alerts once every 10 minutes per tab and leaves the draft untouched.
- **Drain waits for the prompt:** before typing, drain reads the target pane. If its last lines show a dialog or menu (`Esc not now`, `Enter to confirm`, `Esc to cancel`, `Enter to select`), nothing is sent or acked; events stay queued and an alert goes out at most every 10 minutes (`FEEDBACK_ALERT_CMD <message>`, else a macOS notification).
- **The sender's whole text reaches the coordinator:** an event's summary line shows the first 240 bytes of a message. When that is not all of it, the event also carries the full text, line breaks kept (`full message:`), or, over 4,000 characters, the path of a file with it (`<runs dir>/_shots/<chat>/<message>-message.txt`). `serve` also keeps every message in the chat's record, `<state dir>/chats/<chat>.json`, under `user_messages` (id, text, sent time, attachments); `messages` there is the agent's side only.
- **The live status stream triggers, it never holds back:** `serve` follows `rex events` to drain a tab the moment it comes to rest, update a builder's stage and show each tab's state. A missed event costs nothing: a drain runs every 5 seconds anyway and asks the tab itself whether the agent is at rest. A chat's builder stage changes at most every 15 seconds, however many builders share the chat; a blocked builder shows at once.
- **A shell left running does not hold the inbox:** once Claude Code's turn is over, a shell it started keeps its status at `working` (`1 shell still running`). Drain reads that tab as at rest, and ignores background tasks' own records unless one is `blocked`.
- **Attachments reach the builders:** a claim is the one time the Worker hands over a message's screenshots (inline) and names its videos. `serve` saves both under `<runs dir>/_shots/<chat>/` and lists the saved paths on the inbox event's `attached:` line.

## Safe cleanup

Every 30 seconds, `serve` checks builders with a working or missing pane status for screen changes and transcript growth. After 60 minutes
without either, it sends one `builder_blocked` event with status `stalled` and the last screen lines. Another
event requires fresh progress followed by another stall. Set `--builder-stall-after` to a positive duration
such as `90m` to change the threshold. The check leaves the builder running. Time while `serve` is down counts
toward the threshold. After an hour offline, the first unchanged observation can trigger the alert immediately.
An idle or done pane without a report still raises the existing `stale` event after 15 minutes.

Every 10 minutes, `serve` checks up to eight eligible runs by default, resuming after the last one checked.
It considers reported terminal runs idle for 24 hours and leftovers from earlier reaps. An active progress update,
an incomplete handback or a failed launch without a report cannot qualify by age.
A shipped evaluation for that exact finished run can release its checkout on the next sweep.
The evaluation must be at least as recent as the last builder report. The runner keeps `run.json` and proof media.
A blocked or abandoned evaluation protects the checkout from routine sweeps.
Uncommitted, stashed or unpushed work, shared worktrees and unverifiable Git origins prevent cleanup.

The Worker protects deleted chats throughout Undo. After the 30-day purge, each tick can also process one
owned cleanup request, including suffixed follow-ups. The controller acknowledges it only after all matching
builders confirm removal. Pending dispatches, missing manifests and failed checks leave the request outstanding.
Remote builders recheck through the controller before removal. Preview with `reap --dry-run` after deploying
the Worker and updating both runner binaries. The preview lists every pending page and shows the relative paths and estimated bytes for each
`would-remove` decision. Review protected and skipped runs too. A preview never removes files, changes a manifest
or acknowledges requests. A scheduled sweep still processes at most one owned purge request per tick.

The checkout host checks the working directory, live PIDs, agent session and Rex block before cleanup.
A live process, a moved block or an inconclusive lookup keeps the checkout. Older Orca sessions are checked
by agent session and path. Manual `--include-active` and `--stop-held` flags cannot override these protections.
The runner leaves blocked, kept and relinquished runs with their owners.
Upgrade both controller and worker for remote cleanup. Mixed versions refuse remote reaps.

For checkouts left on a former controller, store a protected inventory in
`cleanup-remote-inventory.json` under the current controller's runs root.
`cleanup-list --root <controller-runs-root>` shows remote paths and source hashes separately
from local runs, even when the paths are identical. These records have no cleanup authority.
The controller skips their exact app/run matches and leaves pending app/chat purges unacknowledged.
A checkout-host evaluator must independently verify current placement and eligibility.

Use `scripts/cleanup-inventory.py` to stage a reviewed listing, optionally supplement it with a
load-gated, metadata-only capture, and prepare a hashed backup before applying or undoing an
inventory installation. A source with a live builder or uncertain liveness stays a reference.
The script leaves the original run folders and service lifecycle alone.


## Remote builders

The controller keeps issue gates, workspace filing and both inboxes. A worker runs the same installed binary over
SSH and opens only builder tabs in its dedicated Rex session. Each machine uses its own agent sign-ins, account
selection, Git identity and installed Git template. Never transfer login files or runner credentials.

- Add `--batch-c` only for tasks requiring **none** of iOS Simulator, xcodebuild, apple-lint, Docker or Mac UI.
  This is a scheduling declaration independent of `--kind feature|fix|read-only`. Unclassified work stays local.
  Use a new `fb_` run ID (a suffix is fine), no `--dir`, and Codex or Claude.
- `spawn --host local` stays here. `--host <configured SSH alias>` requires eligibility and successful admission.
  The default `--host auto` selects the worker for eligible tasks above the configured local load threshold.
  A selected worker's refusal stops the spawn. Check both machines before retrying an interrupted dispatch.
- In the controller's private `config.json`, set `remote_builder` with `ssh`, `rex` (worker Rex server),
  `workspace_host` (worker thread-service ID for mapped apps), `load_command` (argv printing local one-minute load)
  and `load_above` (positive threshold to enable automatic placement).
- In the worker's private config, set `builder_worker` with `controller` (return SSH alias), `rex` (its own server),
  and `load_command` (argv printing JSON with `sampled_at` in RFC 3339, `cpu_busy_30m`, `swap_gb`, `mem_pressure`).
  Both login shells need the runner on PATH and noninteractive SSH. Set `git_template_dir` on both machines and
  run `make install` on each. The worker refuses missing or stale readings (over 15 minutes), CPU over 90%,
  swap over 4 GB, pressure over 60%, or all its slots occupied (`builder_worker.max_builders` in the worker's config.json, default 2). Admission is serialized on the worker.
- `status` lists the remote location. `capture --chat <run-id>` and the builder watch use that host's Rex server.
  The controller's run folder is only an index. The Orchestrator reviews the diff and creates `PUSH-OK` on the
  **worker** in the displayed directory when granting GO. Use `report` with the exact run ID on the worker.
  Reports return to the controller for normal checks and `drain`. Remote reports cannot upload local media.
  `reap` checks the exact run and block on the worker before it can close a window or remove files.

### Pause new placements

On the controller, run `feedbackkit-runner cordon --host local` or substitute the remote SSH alias.
Use `status` or `status --json` to list cordons and `uncordon --host local` to lift one manually.
Cordons persist in `cordons.json` in the state directory and leave running builders alone.
Explicit placement on a cordoned host fails. Automatic placement uses another eligible host if available and enabled.
If none is eligible, the spawn fails. Remote admission and Batch C restrictions still apply.

Add `--until-load 60` to lift a cordon on the first spawn or status check that observes a 15-minute
load average strictly below 60. The controller reads the third average from `sysctl -n vm.loadavg`.
For a remote host, the worker reads `load_15m` from its configured load command's fresh JSON sample.
If this field is absent, the worker reads its own system average. Failed or stale probes retain the cordon.

## Filing builder threads at spawn

Set `workspace_filing` in the private config with `host` (thread service host ID), `apps` (app slug to workspace name)
and `command` (an argument array for the local adapter). Unmapped apps skip filing. Feature builders keep the Codex
`gpt-6.3-astra` default and existing account fallback.

The runner invokes the command with `list <host>` to get a JSON array of threads with `host`, `id` (runtime:session),
`cwd` and `started_at` (RFC 3339). It matches the new builder by host, agent, run folder and start time. Ambiguous
matches stay pending. With `add`, the adapter receives `{"method":"add","workspace":"…","item":"thread:host/runtime:session"}`
on stdin and must exit successfully only after membership is applied. Make adding an existing member idempotent.
Late registrations and failed adds retry on the builder watch without starting another builder. Handoff cancels filing.

## Handing off a builder

Run `feedbackkit-runner relinquish --run <directory>` to hand that run to its owner. Its tab and files stay in place.
Status lists it as `relinquished`. The runner stops monitoring, capturing, resuming and cleaning it up, and rejects
reports from it. Use a new directory for any further runner work on the same chat. Unmanaged threads need no handoff.

## Configuration (`<state dir>/config.json`)

All runtime keys hot-reload in `serve` without a restart (environment variables take precedence):

- `claim_apps`: list of app slugs opted into claiming
- `coord_agent`, `coord_model`, `coord_launcher`, `coord_effort`: Tab 1 coordinator settings. `coord_effort` (`low` to `max`) is for Claude only and applies at the next launch. The `/about` dashboard names the model set here, not one read from the tab, so after a change it is ahead of the tab until the next launch
- `orchestrator_enabled` (`bool`, default `false`): toggle 3-layer event routing
- `orchestrator_window` (default `"orchestrator"`), `orchestrator_dir` (default `~/Developer/feedback-orchestrator`), `orchestrator_agent` (default `"agy"`), `orchestrator_model` (default `"gemini-4-neon-high"`), `orchestrator_launcher`, `orchestrator_effort`: Tab 2 orchestrator settings
- `orchestrator_address_command`, `orchestrator_address_host`: optionally publish the current orchestrator thread address. Set the command as an argument array in local configuration and supply the host ID. The runner uses the live Rex SessionStart resume record and appends the full thread address as the command's final argument. A nonzero exit is retried on the next watchdog tick.
- `builder_agent`, `builder_model`, `builder_config_dir`: default builder settings. `builder_model` applies to `builder_agent` only; a builder spawned on another agent without `--model` runs that agent's own default model. Spawning a Claude builder marks the runs folder as trusted for its account, so it does not stop at the folder trust prompt
- `build_host`: `ssh` names the remote build host and `lock` its shared lock file. Optionally set `command` to a helper executable (for example `builder-build`) to tell builders to run it from inside the checkout with `[--sim] -- <cmd>`. The helper manages the lock, load limits and stale build products. Leaving it empty keeps the lock-based instructions.
- `codex_accounts`: map short aliases to the absolute paths of existing, authenticated `CODEX_HOME` directories on this host. The runner checks subscription quota before starting a builder, skips unavailable profiles, and picks the one with the fewest runner allocations tracked in its state, using available quota to break ties. With no usable configured account, the runner uses the default Codex invocation and records `codex_account: default` plus `codex_account_reason`. When Astra came from the runner default, it uses Sol if the default profile’s cached model catalog lacks Astra. `run.json` records the alias so a resume stays on the same profile.
- Claude account of a new session: when `claude-switch pick` names an account and has a usage reading for it, the builder or tab starts on that account through `claude-switch`. A builder keeps the settings and sessions of `builder_config_dir` (needs a `claude-switch` with `--config-dir`). Otherwise the account is the one of `builder_config_dir`, `coord_launcher` or `orchestrator_launcher`. A session keeps its account when it is resumed, unless that account is out
- `git_includes`: `{"<GitHub owner>": "/full/path/to/a/gitconfig"}`. Builders get that git config file in every clone of the owner's repos, whatever the form of the remote. Use it for a commit address that differs from the machine's; the address stays in that file
- `git_template_dir`: `"/full/path/to/a/folder"`. git copies this folder into the `.git` of every clone a builder makes (`init.templateDir`), so `hooks/pre-commit` and `hooks/pre-push` in it run in clones where nobody installed hooks. It replaces git's own template and changes new clones only. Not set: git's own template
- `public_git`: set `repos` to the public GitHub repos to protect, `identity` to an object with `name` and `email`, and `allowed_emails` to the permitted addresses (including the identity email). With `git_template_dir` configured, run `make install` to copy the policy into that template for new clones. Matching clones use the configured identity, and their pre-push hook checks author and committer emails on new commits and the tagger email on new annotated tags.
- `dependency_consumers`, `dependency_aliases`: two-hop kit-to-app release tracking for `sync-releases`
- `public_base_url` (or `FEEDBACKKIT_PUBLIC_URL`): browser-facing origin for links the runner hands out, such as `changelog updated -> <url>/changelog#<chat>`. Set it when people reach the Worker through a sign-in proxy on another hostname; API calls still use `FEEDBACKKIT_URL`. Empty falls back to the Worker URL

## Issues for bug chats

With `"issues": {"enabled": true}` in `config.json`, every bug a Feedback chat reports gets a GitHub issue on the
chat's repo, and the runner holds the work to it. Off by default; the setting hot-reloads, so turning it off is the
roll back.

- **Triage at claim.** A new chat's first message is sorted before the coordinator sees it. `[Release Clock]` alarms
  and test pings need no model. Anything else goes to the judges in `issues.judge_order` (default
  `["codex", "claude"]`), each tried when the one before fails. Codex runs a temporary, read-only session on the
  default local account (`issues.model`, default `gpt-6.2-sol`; `issues.command`), reading the prompt from stdin
  with apps, hooks and the shell disabled. Claude runs `claude -p` with no tools, MCP servers, settings files, hooks,
  slash commands or saved session (`issues.claude_model`, default `claude-sonnet-5-5`; `issues.claude_command`), on
  the account in `issues.config_dir`, else the builder account's config dir; API keys in the runner's environment
  are dropped. Only the final message reaches the existing classification and matching parsers. The classify prompt
  names the chat's app and its repo's GitHub description, so the message's words are read in that app's sense, and
  the first message's screenshots go with it as images (Codex `--image`; Claude as image blocks of one stream-json
  message): up to four JPEG, PNG, GIF or WebP files (by name and by their bytes) of at most 3.75 MB each. The judge
  uses a screenshot only to tell which screen and control it shows and never copies its other text; a judge that
  refuses the screenshots (anything but a usage limit, sign-in, timeout or missing CLI) is asked once more with the
  words alone. The live judge eval
  (`internal/issues/judgeeval_test.go`, off unless `FEEDBACKKIT_JUDGE_EVAL` names the judges) checks the prompt
  against reports it got wrong and controls it must keep passing. Requests get no issue. A failed or invalid answer leaves triage pending, and its status names each judge's reason
  (`usage limit until <time>`, `not signed in`, `not installed`, `timed out`, or the exit status), never the CLI's
  output: Codex echoes the prompt, which is private feedback, to stderr.
- **One issue per bug.** The model compares a bug with the repo's issues labeled `feedback` or `bug`, open and
  closed, from the last 180 days. At 0.8 or more the chat joins the matched issue: a closed one is reopened with the
  `regression` label. From 0.5 the new issue says `Possibly related: #N`. The chat is told which issue it has, and the
  coordinator's event names it.
- **Undo.** The sender's reply `not #N`, or `feedbackkit-runner issue unlink --chat <id>`, closes #N again as it was,
  takes off `regression`, and opens the chat's own issue. The override is kept in the chat record.
- **Public repos.** The issue text is a fixed template (symptom, expected, where, first seen, the chat ID), never the
  agent's. On a public repo, or one whose visibility is unknown, every field passes a deny-list gate: emails, phone
  numbers, @-names, URLs, host names, IP addresses, home paths, owner/repo and branch names, money, health words, and the private
  `issues.deny_names` and `issues.deny_patterns`. Anything found, and the issue says only "A bug reported from the
  app. The details are private." Private repos also get the first message as sent. No issue gets screenshots.
- **Gates.** `delegate` and `spawn` refuse a chat whose triage is pending. `report --status done` refuses a bug chat
  until a commit that says `Refs owner/repo#N` changes a test file, unless `--no-fix-reason "..."` says why there is
  no fix. Chats from before issue tracking have no triage and pass.
- **Release clock.** In a repo whose default branch has a `cliff.toml`, `report --status done` also asks the
  release clock's own question of the chat's fix commits on that branch, merges aside, for each component a commit
  changes. The components and their paths come from `.github/workflows/generate-release-candidate.yml`: a job matrix
  of `component`, `tag` and `paths`, or shell case arms of `--include-path` globs (in the workflow or a script it
  sources, with `<component>-v` tags). A change to a component ships when the component's newest release tag
  (`<tag>X.Y.Z`, by version) has the commit, or when a commit that git-cliff 2.14.2 keeps with that `cliff.toml`,
  anyone's, changes the component's paths after that tag. While a candidate (`rc-<component>-vX.Y.Z-<hash>`, newer
  than the release) is being released (its Actions run is queued or in progress, or its first attempt failed in
  the last 30 minutes, which the watchdog re-runs), the candidate takes the tag's place; a dead candidate does not.
  Repos judged by folder read their kit candidates (`rc-kit-v`, `rc-sdk-v`) with their `v` releases. Tests, `.github/`, `docs/` and root
  Markdown files inside component paths ship with a release but need none of their own. Reverts after the tag cancel as the candidate script
  cancels them. A file in no component is not judged. A repo whose workflow lists no paths (feedbackkit's
  `kit-release.sh`, and repos whose clock runs git-cliff on the whole repo) is judged by top-level folder, against
  each release tag prefix, and the refusal says so. A workflow that may list a component the check cannot read
  refuses. The refusal names each commit's full SHA,
  subject, reason and unshipped components, and the patterns the file keeps. `replace_command` preprocessors are
  left out (they only make more commits release). A file, branch, tag or commit that cannot be read refuses with
  "try again"; a setting the check does not follow refuses and names it; a repo without a `cliff.toml` is not
  checked.
- **Closing.** Every 10 minutes `serve` retries pending triage and closes each issue once a commit that references
  it is in a release, none on the default branch waits for one, and no run of the chat (`<chat>` or `<chat>_x`) is
  active or blocked, with a `Fixed in <tag>` comment. A fix that ships in steps stays open until its run reports done.
- **Daily audit.** Once a day from `issues.audit_hour` (default 2) in `issues.audit_tz` (default UTC), `serve` lists
  pending triage, bugs with no issue, bugs reported done without a fix, issues closed with no release tag, and fixes
  with no test named after the issue (a warning). The list goes to `<runs dir>/_issue-audit/<day>.md` and, when it is
  not empty, to the orchestrator as an `issue_audit` event.

```sh
feedbackkit-runner issue show --chat fb_x
feedbackkit-runner issue triage --chat fb_x           # retry a pending triage
feedbackkit-runner issue open --chat fb_x [--closed] [--dry-run] [--no-reply] [--text "..."] [--first-seen 2026-01-02]  # it is a bug
feedbackkit-runner issue skip --chat fb_x --reason "a question"                                # it is not
feedbackkit-runner issue unlink --chat fb_x
feedbackkit-runner issue link --chat fb_x --issue N [--repo owner/name] [--replace] [--closed] [--dry-run] [--no-reply]
feedbackkit-runner issue open --no-chat --from list.jsonl [--source name] [--limit N] [--dry-run]
feedbackkit-runner issue audit [--days 7]
feedbackkit-runner issue close-released
```

`--first-seen` dates the issue's "First seen" line for a chat whose record keeps no time, such as one from before
the runner kept messages. `--closed` is for a chat that already finished: its new issue is closed at once, and a closed match is linked, not
reopened. `--dry-run` prints the decision and the issue text and writes nothing.

`issue link` ties a chat to an issue you name, with no model: for a bug that already has an issue the matching would
not find, such as one without the `feedback` label. The issue gets the `feedback` and `bug` labels it lacks; a closed
one is reopened as a regression unless `--closed` says the chat finished. `--replace` moves a chat already tracked
elsewhere: an issue it opened is closed as not planned, one it reopened goes back to how it was, unless another chat
still tracks it.

`issue open --no-chat` is for bugs that no chat's own issue covers: one an agent found, or a second bug raised in a
chat whose issue is about another. It reads a list, one JSON row a line:

```json
{"row": 12, "chat": "fb_0123456789abcdef", "primary": false, "repo": "owner/name", "existing_issue": 0, "related": 0,
 "title": "...", "symptom": "...", "expected": "...", "area": "...", "labels": ["overhaul"], "closed": false,
 "first_seen": "2026-01-02T00:00:00Z"}
```

- A `primary` row with a chat is that chat's own bug and is skipped: `issue open --chat` or `issue link` covers it.
- A row with `existing_issue` gets no new issue; that issue gets the labels it lacks.
- A row with `"state": "released"` and no `existing_issue` is a bug already fixed and released: it gets no issue.
  Any other `state` (lower-case, such as `open` or `on-main`) is the list's own information and changes nothing.
- Rows with the same `group` are one bug: they share one issue, written from the group's first row.
- Any other row gets a new issue from the same template and gate as a chat's, with `Possibly related: #N` (from
  `related`, or the chat's own issue), the row's labels, and a hidden marker holding a hash of the list and row names (never the names: they would skip the gate). A `closed`
  row's issue is closed at once.
- The run stops at the first bad row or failed write. Each new issue is read back (title, labels, state) before
  `issue-rows.json` in the state dir records it, so a rerun skips it. Before it opens an issue the run records that it
  is about to; a rerun that finds that note reads every issue the repo got since then for the row's marker, so an
  issue opened but not recorded is found, not opened again. `--limit N` writes at most N rows, for batches. `--dry-run` prints every row's plan and issue text.

## Build & Install

```sh
cd rex-runner
make test
make install   # atomically installs ~/.local/bin/feedbackkit-runner and symlinks ~/.local/bin/rex-runner -> feedbackkit-runner
```

To enable the builder push gate, set `git_template_dir` in the runner's `config.json` to the absolute path
of the installed template (by default `$HOME/.local/share/feedbackkit-runner/git-template`, with `$HOME` expanded).
Git copies the hook into new builder clones. It requires Python 3.

Builders send READY TO PUSH with the diff and wait for the Orchestrator's GO.
When giving GO, the Orchestrator creates an empty `PUSH-OK` file beside the builder's `run.json`.
The hook checks for that file before updating remote `main` or `master` from inside a feedback run.

- GitHub API commits bypass local Git hooks and are covered by the standing rule.
- `git push --no-verify` skips the hook and is forbidden by the standing rule.
- Clones made before the template was enabled retain their existing hooks.

## Commands

```sh
feedbackkit-runner status --json
feedbackkit-runner boot
feedbackkit-runner delegate --chat fb-1a2b3c4d --brief "Fix font size and verify CI"
feedbackkit-runner spawn --chat fb-1a2b3c4d --app demo --repo owner/repo --agent agy --prompt "Fix font size"
feedbackkit-runner spawn --chat fb-1a2b3c4d --app demo --repo owner/repo --kind feature --prompt "Add font-size controls"
feedbackkit-runner report --chat fb-1a2b3c4d --status done --summary "Merged fix and verified CI"
feedbackkit-runner report --to main --chat fb-1a2b3c4d --status done --summary "Verified CI green; ready to reply"
feedbackkit-runner reply --chat fb-1a2b3c4d --text "Which screen do you mean?" --ask
feedbackkit-runner drain --target auto
feedbackkit-runner reap --dry-run
feedbackkit-runner serve --claim-apps ""
feedbackkit-runner version   # git commit, build time and dirty flag, also in `status`; "unknown" unless built with make
feedbackkit-runner lanes --repo owner/repo --base origin-main-sha --head branch-head-sha [--dispatch --ref branch [--mac-lane file.yml]] [--json]
```

`lanes` is the GO step's lane list for any repo: every workflow a merge to the default branch starts. It reads the
workflows at base and head through the GitHub API (no clone) and applies each one's `on.push` filter (branches,
tags, `paths` / `paths-ignore` with GitHub's `*`, `**` and `!` rules) to the base...head diff, renames counted as a
delete and an add. A lane without `workflow_dispatch` can't run before the merge and is flagged; a filter it can't
read fails the command instead of dropping a lane. `--dispatch` runs non-Mac lanes and the Mac lanes that fit on a pushed branch and prints the
run ids. It starts none when any lane can't be dispatched or the branch isn't at `--head`. Workflows named for side
effects (release, deploy, publish, notify, upload, sync, cleanup) are never dispatched, wherever the word appears
(`generate-release-candidate.yml` too), unless the name starts with `test-` or `lint-`: a check lane such as
`lint-release-clock.yml` is dispatched whatever part it checks. `release/pr-lanes.mjs` in
jai/prhub, which this matches otherwise, dispatches only `test-*` and `lint-*`. Every push lane in this repo has
`workflow_dispatch`, and a unit test keeps it that way.

Both `lanes --dispatch` and the guard count builder jobs and releases across the shared
`xcode-27` pool. Set `--mac-pool-repos` to the same comma-separated list on both commands.
The default is `jai/agentchatkit,jai/durable-networking,jai/feedbackkit,jai/prhub`. A
Mac release in any member blocks the batch until completion, including prerequisites
and environment approvals. Linux-only batches skip the check.

The runner counts online runners including busy ones, and reserves one for releases.
If the runner list is unavailable or empty, both commands use `--mac-pool-size` (default
3, minimum 2). The runner logs the size and source on first use and when either changes.
For cancellations the guard uses the larger of the live and configured sizes, so a
temporary drop during a restart does not cancel queued work.

The pool admits at most one UI run. A workflow or local reusable workflow whose name
starts with `test-ui-` is UI, regardless of case. Both UI and short workflows count
against the same job limit. With three runners a two-device UI matrix runs alone.
One UI job leaves room for one short job, and two short jobs fit without UI.

Dispatch counts matrix entries before posting and lists later lanes that lack room as
waiting. Each waiting lane includes a reason in text and JSON. Rerun with
`--mac-lane file.yml` to start one lane. A static workflow wider
than both the configured and live budgets gets a permanent refusal. A live dip only
defers Mac work. Linux lanes can still start. The guard cancels queued builders
with a known oversized matrix, even when alone.
A dynamic matrix or remote reusable workflow of unknown width may run only by itself,
reserving all builder slots. Its actual width can still take the release runner.
The runner reads local workflows at the run's commit and caches remote workflows
pinned to a tag or full SHA for the process lifetime. Restart `serve` after moving
a tag. Branches, failed reads and malformed remote YAML leave the width unresolved.
For a builder, the guard counts queued, in-progress, waiting, pending and requested
jobs whose labels match a runner in the pool. When the runner list is unavailable,
it uses the workflow's Mac label rules. A known workflow width minus completed
pool jobs sets a minimum so prerequisites and expanding matrices retain their slots.
An empty list uses the full workflow estimate. An unresolved workflow reserves
all builder slots even when some jobs are listed.

`serve --mac-guard-repos owner/repo,owner/another` opts those repositories into cancellation. The default
is off so an operator can choose which queues the runner may change. The guard checks the shared pool
every minute while Mac work is active. When idle, it waits one minute, then two between
scans. A local Mac dispatch wakes it on the next minute tick. The guard checks all five active statuses
so older runs stay visible. It uses GitHub ETags for those lists and logs GETs, unchanged responses,
POSTs and the next delay. The guard revalidates the run and job lists it uses for
planning. It reads the run and jobs afresh before cancellation.
If GitHub rate-limits a list request, the guard respects the reset or retry time before polling again.
The guard keeps the oldest runs that fit the budget and requests cancellation of the newest excess queued runs.
An active Mac release takes priority over all queued builders. The guard rereads the run and all its jobs before
each request. Cancellation requires a literal Mac label in the workflow or a Mac label on a listed job.
If the runner cannot read a builder’s `run.json`, it skips the guard pass for all repositories.
A started job protects the entire run. GitHub has no atomic queued-only cancellation, so a job
can still start between the last read and the request. The guard logs each request and sends its ID and reason
to the matching builder's Rex tab, or to the coordinator inbox when ownership is ambiguous.
It never cancels a push run or a dispatch on main or the default branch.

Use `spawn --kind feature|fix|read-only` for task-specific defaults. Feedback triage supplies feature or fix when the
caller leaves the kind out. Features default to Codex GPT-6.3 Astra, high reasoning, and the standard service tier.
Fix and read-only tasks default to Codex GPT-6.2 Sol. Explicit agent, model, and effort overrides still apply.

`spawn --effort low|medium|high|xhigh|persistent` sets the builder's reasoning effort. `persistent` requires a Codex builder using GPT-6.3 Astra. Outside Codex feature runs, omitting effort leaves the agent’s default. Claude Code and Antigravity take `--effort <level>`; Codex gets
`-c model_reasoning_effort=<level>`, on `codex resume` too. `run.json` keeps `requested_effort` and `effort` (what the
command line carries, also when the builder is resumed), and `eval-record` fills `requested_effort` / `actual_effort`
from it. The current evaluation schema accepts low, medium, high, and xhigh.
