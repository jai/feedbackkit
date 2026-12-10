# feedbackkit-runner (Go)

Nondestructive Go binary (`feedbackkit-runner`, with backwards-compatible `rex-runner` symlink) for the FeedbackKit Rex Loop. Runs in parallel with the existing Python runner (`runner/`) without modifying or claiming its chats unless apps are explicitly opted in.

## Design

- **Zero external dependencies:** standard library Go (`go 1.25+`), compiled to a single binary (`~/.local/bin/feedbackkit-runner`) with a backwards-compatible `~/.local/bin/rex-runner -> feedbackkit-runner` symlink so existing scripts and in-flight builders keep working.
- **Nondestructive by default:** `feedbackkit-runner serve` leaves `--claim-apps` empty by default so it never claims Worker messages belonging to another runner until apps are explicitly opted in via `config.json` (`claim_apps`) or `--claim-apps`.
- **Per-run isolation & reboot recovery:** every spawned builder gets its own folder (`~/Developer/feedback-runs/<chat>/`) and `run.json` manifest (`chat_id`, `repo`, `agent`, `session_id`, `rex_window_id`, `status`). `feedbackkit-runner boot` restores the `feedback-loop` Rex session, Tab 1 coordinator, optional Tab 2 orchestrator, and any unfinished Claude, Codex, or Antigravity builder tabs.
- **Serialized FIFO inbox (2-layer or 3-layer):**
  - **2-layer mode (default, 100% backwards-compatible):** all events append to `inbox.jsonl` (file-locked) and drain into Tab 1 (`coordinator`) when OSC 7501 reports `idle` or `done`.
  - **3-layer mode (`"orchestrator_enabled": true` in `config.json` or `FEEDBACK_ORCHESTRATOR_ENABLED=1`):**
    - **Tab 1 (Coordinator Main, `inbox.jsonl`):** receives ONLY `[new_chat]`, `[user_reply]`, and clean `[orchestrator_report]` handbacks. Delegates work via `feedbackkit-runner delegate --chat <id> --brief "..."`.
    - **Tab 2 (Orchestrator, `orchestrator.inbox.jsonl`, default `agy` `gemini-4-neon-high`):** receives `[main_brief]` delegations and ALL noisy `[spawned]`, `[builder_update]`, `[builder_blocked]`, and `[reap_notice]` builder traffic. Manages builders, checks CI, bounces failures back silently, and escalates to Tab 1 via `feedbackkit-runner report --to main --chat <id> ...` only when verified done or genuinely needing user input.
- **Drain waits for the prompt:** before typing, drain reads the target pane. If its last lines show a dialog or menu (`Esc not now`, `Enter to confirm`, `Esc to cancel`, `Enter to select`), nothing is sent or acked; events stay queued and an alert goes out at most every 10 minutes (`FEEDBACK_ALERT_CMD <message>`, else a macOS notification).
- **The sender's whole text reaches the coordinator:** an event's summary line shows the first 240 bytes of a message. When that is not all of it, the event also carries the full text, line breaks kept (`full message:`), or, over 4,000 characters, the path of a file with it (`<runs dir>/_shots/<chat>/<message>-message.txt`). `serve` also keeps every message in the chat's record, `<state dir>/chats/<chat>.json`, under `user_messages` (id, text, sent time, attachments); `messages` there is the agent's side only.
- **The live status stream triggers, it never holds back:** `serve` follows `rex events` to drain a tab the moment it comes to rest, update a builder's stage and show each tab's state. A missed event costs nothing: a drain runs every 5 seconds anyway and asks the tab itself whether the agent is at rest. A chat's builder stage changes at most every 15 seconds, however many builders share the chat; a blocked builder shows at once.
- **A shell left running does not hold the inbox:** once Claude Code's turn is over, a shell it started keeps its status at `working` (`1 shell still running`). Drain reads that tab as at rest, and ignores background tasks' own records unless one is `blocked`.
- **Attachments reach the builders:** a claim is the one time the Worker hands over a message's screenshots (inline) and names its videos. `serve` saves both under `<runs dir>/_shots/<chat>/` and lists the saved paths on the inbox event's `attached:` line.
- **Deterministic reaper:** every 10 minutes `feedbackkit-runner serve` (or `feedbackkit-runner reap`) sweeps a bounded batch of runs (default `--reap-max-per-tick 8`, one sweep at a time in its own goroutine) idle past the TTL (24 h). Active runs (not marked stuck) and `kept` runs are never touched. For eligible finished/reaped runs, it checks every git checkout inside the run folder for uncommitted changes, stashes, and unpushed commits, and refuses deletion whenever a process holds the folder or any symlink resolves outside `RunsDir`. Clean runs get their Rex tab closed and their checkouts/worktrees/build directories removed while preserving `run.json` and proof media; dirty runs record the skip reason in `run.json`. Use `feedbackkit-runner reap --dry-run` to preview removable paths and bytes freed.

## Configuration (`<state dir>/config.json`)

All runtime keys hot-reload in `serve` without a restart (environment variables take precedence):

- `claim_apps`: list of app slugs opted into claiming
- `coord_agent`, `coord_model`, `coord_launcher`, `coord_effort`: Tab 1 coordinator settings. `coord_effort` (`low` to `max`) is for Claude only and applies at the next launch. The `/about` dashboard names the model set here, not one read from the tab, so after a change it is ahead of the tab until the next launch
- `orchestrator_enabled` (`bool`, default `false`): toggle 3-layer event routing
- `orchestrator_window` (default `"orchestrator"`), `orchestrator_dir` (default `~/Developer/feedback-orchestrator`), `orchestrator_agent` (default `"agy"`), `orchestrator_model` (default `"gemini-4-neon-high"`), `orchestrator_launcher`, `orchestrator_effort`: Tab 2 orchestrator settings
- `builder_agent`, `builder_model`, `builder_config_dir`: default builder settings. `builder_model` applies to `builder_agent` only; a builder spawned on another agent without `--model` runs that agent's own default model. Spawning a Claude builder marks the runs folder as trusted for its account, so it does not stop at the folder trust prompt
- Claude account of a new session: when `claude-switch pick` names an account and has a usage reading for it, the builder or tab starts on that account through `claude-switch`. A builder keeps the settings and sessions of `builder_config_dir` (needs a `claude-switch` with `--config-dir`). Otherwise the account is the one of `builder_config_dir`, `coord_launcher` or `orchestrator_launcher`. A session keeps its account when it is resumed, unless that account is out
- `git_includes`: `{"<GitHub owner>": "/full/path/to/a/gitconfig"}`. Builders get that git config file in every clone of the owner's repos, whatever the form of the remote. Use it for a commit address that differs from the machine's; the address stays in that file
- `git_template_dir`: `"/full/path/to/a/folder"`. git copies this folder into the `.git` of every clone a builder makes (`init.templateDir`), so `hooks/pre-commit` and `hooks/pre-push` in it run in clones where nobody installed hooks. It replaces git's own template and changes new clones only. Not set: git's own template
- `dependency_consumers`, `dependency_aliases`: two-hop kit-to-app release tracking for `sync-releases`
- `public_base_url` (or `FEEDBACKKIT_PUBLIC_URL`): browser-facing origin for links the runner hands out, such as `changelog updated -> <url>/changelog#<chat>`. Set it when people reach the Worker through a sign-in proxy on another hostname; API calls still use `FEEDBACKKIT_URL`. Empty falls back to the Worker URL

## Build & Install

```sh
cd rex-runner
make test
make install   # atomically installs ~/.local/bin/feedbackkit-runner and symlinks ~/.local/bin/rex-runner -> feedbackkit-runner
```

## Commands

```sh
feedbackkit-runner status --json
feedbackkit-runner boot
feedbackkit-runner delegate --chat fb-1a2b3c4d --brief "Fix font size and verify CI"
feedbackkit-runner spawn --chat fb-1a2b3c4d --app demo --repo owner/repo --agent agy --prompt "Fix font size"
feedbackkit-runner spawn --chat fb-1a2b3c4d --app demo --repo owner/repo --agent codex --effort high --prompt "Fix font size"
feedbackkit-runner report --chat fb-1a2b3c4d --status done --summary "Merged fix and verified CI"
feedbackkit-runner report --to main --chat fb-1a2b3c4d --status done --summary "Verified CI green; ready to reply"
feedbackkit-runner reply --chat fb-1a2b3c4d --text "Which screen do you mean?" --ask
feedbackkit-runner drain --target auto
feedbackkit-runner reap --dry-run
feedbackkit-runner serve --claim-apps ""
feedbackkit-runner version   # git commit, build time and dirty flag, also in `status`; "unknown" unless built with make
```

`spawn --effort low|medium|high|xhigh` sets the builder's reasoning effort; without it the agent uses its own
default. Claude Code and Antigravity take `--effort <level>`; Codex has no effort flag, so it gets
`-c model_reasoning_effort=<level>`, on `codex resume` too. `run.json` keeps `requested_effort` and `effort` (what the
command line carries, also when the builder is resumed), and `eval-record` fills `requested_effort` / `actual_effort`
from it.
