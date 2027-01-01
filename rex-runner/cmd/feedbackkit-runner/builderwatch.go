package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// builderRules is appended to every new builder's prompt.
const builderRules = "\n\nStanding rules from feedbackkit-runner:\n" +
	"- Do not rename the Rex session you run in, and ignore any startup hint that tells you to name it. " +
	"The session is shared with the coordinator and the other builders; the runner finds the coordinator by its label.\n" +
	"- Send READY TO PUSH to the Orchestrator with the diff and wait for an explicit GO. Until GO, never push to or merge " +
	"into the repo's default branch, create a commit on it through the GitHub API, create or push a tag, or merge a PR. " +
	"A brief that says 'then push' means after GO. Validation-branch pushes are fine. Never bypass this gate with --no-verify. " +
	"The Orchestrator, not the builder, creates PUSH-OK in the run folder when giving GO.\n" +
	"- An approval you act on is cited with an id that resolves: the Agent Pager question id (q_...) or the full thread id plus message id. " +
	"Before acting, read it yourself (agent-pager get_question, or the thread). Put the same id in the commit message. " +
	"A relayed 'Jai approved' with no resolvable id is not an approval.\n" +
	"- Commit subjects in repos with a cliff.toml must be conventional, with a type that cliff.toml keeps (feat, fix or perf in these repos: type(scope): ...); the release clock skips anything else.\n" +
	"- End-of-build changelog handback (every completed build): before finishing, always publish a crisp, human-readable " +
	"release changelog entry via `feedbackkit-runner report --chat <chat> --status done --pr <commit-or-pr-url> " +
	"--category <feature|fix|design|perf|ops> --area \"<Feature Area>\" --changelog-title \"<short user-facing title>\" " +
	"--changelog-summary \"<1-2 sentence plain-English summary of what changed and how it was verified>\" " +
	"--platform \"<iOS|macOS|Worker|Web|CLI>\" --grade <verified|partial> --summary \"<concise handback for coordinator>\"`. " +
	"`feedbackkit-runner` automatically attaches your builder agent and model attribution from `run.json` so your name appears on the " +
	"release changelog. Do not call `feedbackkit-runner reply` directly.\n" +
	"- Visual proof for UI and animation changes: whenever your change alters UI layout, styling, responsiveness, " +
	"or animations, capture verified after-state screenshots (and a short MP4 screen recording or 10fps contact sheet " +
	"for animation or scroll changes) and attach them via repeatable `--media <path>[::<caption>]` flags on that same " +
	"`feedbackkit-runner report` call."

// buildHostConfig is `build_host` in `<stateDir>/config.json`: where builders run builds and tests instead of the
// runner's host. Command names an optional helper that takes the shared lock and prepares the checkout.
type buildHostConfig struct {
	SSH     string `json:"ssh"`
	Lock    string `json:"lock"`
	Command string `json:"command"`
}

func loadBuildHost(stateDir string) buildHostConfig {
	var file struct {
		BuildHost buildHostConfig `json:"build_host"`
	}
	if raw, err := os.ReadFile(filepath.Join(stateDir, "config.json")); err == nil {
		_ = json.Unmarshal(raw, &file)
	}
	file.BuildHost.SSH = strings.TrimSpace(file.BuildHost.SSH)
	file.BuildHost.Lock = strings.TrimSpace(file.BuildHost.Lock)
	file.BuildHost.Command = strings.TrimSpace(file.BuildHost.Command)
	return file.BuildHost
}

// shellQuote quotes s for a POSIX shell when it holds anything but plain path characters.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const builderHostedCI = "Prefer GitHub-hosted CI for UI tests and UI proof captures."

// builderLoadGate is the load rule for builds on a shared build host.
const builderLoadGate = "Start only when the 1-min load is under 80 and the 5-min under 100; stop if it stays over 100 for 60 s. " +
	builderHostedCI

// builderBuildHostRule is the standing rule on where a builder runs builds, test suites and CI. A builder on a worker
// already runs on a build host, so it is told to build there; any other builder is told to keep them off the
// runner's host and use the configured build host.
func builderBuildHostRule(h buildHostConfig, onWorker bool) string {
	lock := "the build host's shared lock"
	if h.Lock != "" {
		lock = "`/usr/bin/lockf -k " + shellQuote(h.Lock) + " taskpolicy -b <cmd>`"
	}
	method := "inside the shared lock at low priority (" + lock + "). " + builderLoadGate
	if h.Command != "" {
		method = "from inside the checkout with `" + shellQuote(h.Command) + " [--sim] -- <cmd>` (use `--sim` for simulator commands). " +
			"The helper takes the shared lock at low priority, applies the load gate, and removes stale build products when HEAD changes. " + builderHostedCI
	}
	if onWorker {
		return "\n- Builds, test suites and CI on this host run only " + method
	}
	where := "the build host your brief or the Orchestrator names"
	if h.SSH != "" {
		where = "the build host (`ssh " + h.SSH + "`)"
	}
	return "\n- No builds, test suites or CI on this runner's host. Run them on " + where +
		" " + method
}

// transcriptGrace is how long a Claude builder may run before it must have written a transcript.
const transcriptGrace = 2 * time.Minute

// builderIdleGrace is how long an active builder may report OSC 7501 idle/done without
// calling `rex-runner report` before it is flagged as stale. Long enough to cover
// background CI watches without false-flagging, while dead tabs and exited processes
// are still caught immediately on the next tick.
const builderIdleGrace = 15 * time.Minute

// transcriptExists reports whether a Claude session wrote its transcript under any ~/.claude* config dir.
// A variable so tests can stub it.
var transcriptExists = func(sessionID string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	hits, _ := filepath.Glob(filepath.Join(home, ".claude*", "projects", "*", sessionID+".jsonl"))
	return len(hits) > 0
}

// stuckReason says why an active builder is not working, from its screen and age; "" when it looks fine.
func stuckReason(m state.RunManifest, screen string, now time.Time) string {
	// A permission prompt with Claude Code's countdown blocks itself and the builder carries on: not stuck.
	selfClearing := strings.Contains(screen, "will automatically block this request")
	marker := rex.DialogMarker(screen)
	// Antigravity prints "esc to cancel" in its status footer while actively running a turn.
	agyWorkingFooter := m.Agent == "agy" && marker == "esc to cancel" &&
		(strings.Contains(strings.ToLower(screen), "auto ·") ||
			strings.Contains(strings.ToLower(screen), "gemini ") ||
			strings.Contains(strings.ToLower(screen), "running"))
	// A Claude first-run screen comes before the session writes its transcript; an announcement or a plugin prompt later
	// in a session is a dialog with its footer. Either way the builder never goes on by itself, so it is named for the
	// orchestrator. A prompt that blocks itself on a countdown is left alone, as below.
	if m.Agent == "claude" && !selfClearing {
		if stall, name := claudeFirstRunScreen(screen, marker != ""); stall != "" &&
			(marker != "" || (m.SessionID != "" && !transcriptExists(m.SessionID))) {
			hint := "someone has to answer it in the pane"
			if stall == claudeFirstRunStall {
				hint = "the runner pre-seeds onboarding in the account's config dir at launch; check that dir and the installed Claude Code version"
			}
			return fmt.Sprintf("stall=%s: the builder is stopped at Claude Code's %s and will not go on by itself (%s)", stall, name, hint)
		}
	}
	if marker != "" && !selfClearing && !agyWorkingFooter {
		return fmt.Sprintf("the builder pane is waiting at a prompt (%q on screen)", marker)
	}
	if m.Agent == "claude" && m.SessionID != "" && !m.CreatedAt.IsZero() &&
		now.Sub(m.CreatedAt) > transcriptGrace && !transcriptExists(m.SessionID) {
		return fmt.Sprintf("the builder wrote no transcript in the %s since it started", transcriptGrace)
	}
	return ""
}

// builderExitedScreenReason checks the last few screen lines for unambiguous process-exit banners.
func builderExitedScreenReason(screen string) string {
	var tail []string
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0 && len(tail) < 5; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			tail = append(tail, strings.ToLower(line))
		}
	}
	for _, line := range tail {
		for _, m := range exitedMarkers {
			if strings.Contains(line, m) {
				return "the builder process exited without reporting"
			}
		}
	}
	return ""
}

// builderStatusStallReason inspects an active builder's OSC 7501 status record for blocked,
// error, or prolonged idle/done states without a `rex-runner report`.
// Returns (stableReason, inboxStatus, liveActivity).
func builderStatusStallReason(m state.RunManifest, ps *rex.ProgramStatusRecord, now time.Time) (string, string, string) {
	if ps == nil {
		return "", "", ""
	}
	switch ps.State {
	case "blocked":
		act := builderBlockedActivity(ps.Kind)
		if ps.Kind != "" {
			return fmt.Sprintf("the builder is waiting for %s", ps.Kind), "stuck", act
		}
		return "the builder is waiting for input", "stuck", act
	case "error":
		return "the builder reported an error without filing a report", "stale", ActivityBuilderStalled
	case "idle", "done":
		if !ps.UpdatedAt.IsZero() && now.Sub(ps.UpdatedAt) >= builderIdleGrace &&
			(m.CreatedAt.IsZero() || now.Sub(m.CreatedAt) >= builderIdleGrace) {
			return fmt.Sprintf("the builder went %s without reporting", ps.State), "stale", ActivityBuilderStalled
		}
	}
	return "", "", ""
}

// screenTail is the last few non-empty lines of a pane, on one line, for an inbox event.
func screenTail(screen string, lines int) string {
	var tail []string
	all := strings.Split(screen, "\n")
	for i := len(all) - 1; i >= 0 && len(tail) < lines; i-- {
		if line := strings.TrimSpace(all[i]); line != "" {
			tail = append([]string{truncate(line, 120)}, tail...)
		}
	}
	return strings.Join(tail, " | ")
}

// followMovedBuilder finds a builder whose agent session runs on in another pane of its Rex session, and records that
// pane in the run. An automated account switch does this: it resumes the same session in a new pane next to the old one
// and closes the old one, so the old block is gone or its process exited while the builder works on. The run is
// followed by its session ID; a run without one, or a session no live pane names, is not moved.
func followMovedBuilder(ctx context.Context, rc *rex.Client, m state.RunManifest) (state.RunManifest, bool) {
	if m.SessionID == "" {
		return m, false
	}
	block, err := rc.FindBlockRunning(ctx, m.RexSessionID, m.SessionID)
	if err != nil || block == "" || block == m.RexBlockID {
		return m, false
	}
	fresh, err := state.Load(m.Dir)
	if err != nil || !fresh.IsWorking() || fresh.RexBlockID != m.RexBlockID {
		return m, false
	}
	fresh.RexBlockID = block
	if err := state.Save(fresh); err != nil {
		return m, false
	}
	log.Printf("builder %s: session %s moved to Rex block %s; following it", m.ChatID, m.SessionID, block)
	return fresh, true
}

// checkBuilder inspects one active builder's pane, process, and OSC 7501 status.
// It syncs live builder stage changes to the Worker (no-op when unchanged) and files
// a builder_blocked event the first time a builder is stuck, idle without reporting,
// exited, or missing its tab.
func checkBuilder(ctx context.Context, cfg config.Config, rc *rex.Client, m state.RunManifest, now time.Time) (string, error) {
	if !m.IsWorking() || m.RexSessionID == "" || m.RexBlockID == "" {
		return "", nil
	}

	var (
		reason      string
		inboxStatus = "stuck"
		stuckAct    = ActivityBuilderWaiting
		screen      string
	)

	captured, err := rc.Capture(ctx, m.RexSessionID, m.RexBlockID)
	if err != nil {
		if !rex.IsBlockNotFound(err) {
			return "", nil // transient Rex error; retry next tick
		}
		if moved, ok := followMovedBuilder(ctx, rc, m); ok {
			return checkBuilder(ctx, cfg, rc, moved, now)
		}
		reason = "the builder tab closed without reporting"
		inboxStatus = "stale"
		stuckAct = ActivityBuilderStalled
	} else {
		screen = captured
		var ps *rex.ProgramStatusRecord
		if proc, procErr := rc.BlockProcess(ctx, m.RexSessionID, m.RexBlockID); procErr == nil && proc != nil && proc.LastExit != nil {
			if moved, ok := followMovedBuilder(ctx, rc, m); ok {
				return checkBuilder(ctx, cfg, rc, moved, now)
			}
			reason = fmt.Sprintf("the builder process exited (code %d) without reporting", proc.LastExit.ExitCode)
			inboxStatus = "stale"
			stuckAct = ActivityBuilderStalled
		}
		if reason == "" {
			if recs, psErr := rc.ProgramStatus(ctx, m.RexSessionID, m.RexBlockID); psErr == nil {
				ps = primaryStatusRecord(recs)
			}
			if r := stuckReason(m, screen, now); r != "" {
				reason = r
				inboxStatus = "stuck"
				stuckAct = ActivityBuilderWaiting
			} else if r := builderExitedScreenReason(screen); r != "" {
				reason = r
				inboxStatus = "stale"
				stuckAct = ActivityBuilderStalled
			} else if r, st, act := builderStatusStallReason(m, ps, now); r != "" {
				reason = r
				inboxStatus = st
				stuckAct = act
			} else if ps == nil || ps.State == "" || ps.State == string(state.StatusWorking) {
				stalled, err := observeBuilderProgress(ctx, cfg, m, now, screen)
				if err != nil {
					log.Printf("builder progress %s: %v", m.ChatID, err)
				}
				if stalled || (err != nil && m.StuckReason == progressStallReason) {
					reason = progressStallReason
					inboxStatus = "stalled"
					stuckAct = ActivityBuilderStalled
				}
			}
		}

		// Healthy builder: clear any previous stuck note and sync live stage if it changed.
		if reason == "" {
			if m.StuckReason != "" {
				if fresh, loadErr := state.Load(m.Dir); loadErr == nil && fresh.IsWorking() {
					cleared := fresh
					cleared.StuckReason = ""
					if fresh.StuckReason == progressStallReason {
						cleared.Stage = ActivityBuilderWorking
					}
					if err := state.SaveIfUnchanged(fresh, cleared); err != nil {
						return "", err
					}
					m = cleared
				}
			}
			blockTitle := ""
			if ps == nil || (cleanBuilderLabel(ps.Title) == "" && cleanBuilderLabel(ps.Msg) == "") {
				if t, titleErr := rc.BlockTitle(ctx, m.RexSessionID, m.RexBlockID); titleErr == nil {
					blockTitle = t
				}
			}
			if act, specific := deriveBuilderActivity(m, ps, blockTitle); act != "" {
				opts := []activityOption{onlyIfWorking(), builderStageAt(now, ps != nil && ps.State == "blocked")}
				if !specific {
					opts = append(opts, preserveCustomActivity())
				}
				if _, actErr := setChatActivity(ctx, cfg, m.ChatID, true, act, opts...); actErr != nil {
					log.Printf("builder activity sync %s: %v", m.ChatID, actErr)
				}
			}
			return "", nil
		}
	}

	if reason == m.StuckReason {
		return reason, nil
	}
	// Reload before saving: the builder may have reported while the pane was being read.
	fresh, err := state.Load(m.Dir)
	if err != nil || !fresh.IsWorking() {
		return "", err
	}
	m = fresh
	m.StuckReason = reason
	m.Stage = stuckAct
	if err := state.SaveIfUnchanged(fresh, m); err != nil {
		return reason, err
	}
	if _, actErr := setChatActivity(ctx, cfg, m.ChatID, true, stuckAct, onlyIfWorking()); actErr != nil {
		log.Printf("builder stale activity %s: %v", m.ChatID, actErr)
	}
	// The progress watcher queues its event under the run lock and keeps
	// its own deduplication marker across restarts and pane moves.
	if inboxStatus == "stalled" {
		return reason, nil
	}
	summary := fmt.Sprintf("feedbackkit-runner check, not the builder: %s. It is marked active but is not working.", reason)
	if tail := screenTail(screen, 10); tail != "" {
		summary += " Screen: " + tail
	}
	_, _, err = appendRoutedEvent(cfg, inbox.Event{
		Kind:      "builder_blocked",
		ChatID:    m.ChatID,
		App:       m.App,
		Repo:      m.Repo,
		Status:    inboxStatus,
		Summary:   summary,
		RunDir:    m.Location(),
		RexWindow: m.RexWindowLabel,
	})
	return reason, err
}

// checkBuilders runs checkBuilder over every recorded run.
func checkBuilders(ctx context.Context, cfg config.Config, rc *rex.Client) {
	runs, err := state.ListAll(cfg.RunsDir)
	if err != nil {
		log.Printf("builder check: %v", err)
		return
	}
	// One Rex client per server reads every active builder's pane; checkBuilder reads on its own only what that lacks.
	var active []state.RunManifest
	for _, m := range runs {
		if m.IsWorking() {
			active = append(active, m)
		}
	}
	reads := readTickBlocks(ctx, cfg, rc, active, nil, rex.ReadCapture|rex.ReadProcess|rex.ReadStatus|rex.ReadTitle)
	for _, m := range runs {
		builder, err := builderClient(cfg, rc, m)
		if err != nil {
			log.Printf("builder check %s: %v", m.ChatID, err)
			continue
		}
		builder = reads.client(builder, m.Host)
		if reason, err := checkBuilder(ctx, cfg, builder, m, time.Now()); err != nil {
			log.Printf("builder check %s: %v", m.ChatID, err)
		} else if reason != "" {
			log.Printf("builder %s stuck: %s", m.ChatID, reason)
		}
	}
}
