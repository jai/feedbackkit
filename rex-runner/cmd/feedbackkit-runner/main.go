package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
	"github.com/jai/feedbackkit/rex-runner/internal/media"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	if os.Args[1] == "version" || os.Args[1] == "--version" {
		fmt.Println(currentVersion())
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if os.Args[1] == "cleanup-list" {
		os.Exit(exitCleanupList(ctx, os.Args[2:], os.Stdout, os.Stderr))
	}
	if os.Args[1] == "lanes" {
		os.Exit(exitLanes(ctx, os.Args[2:], os.Stdout, os.Stderr))
	}
	cfg := config.ApplyRuntimeOverrides(config.Default())
	_ = cfg.LoadCredentials()

	var err error
	switch os.Args[1] {
	case "capture":
		err = cmdCapture(ctx, cfg, os.Args[2:])
	case "_check-reap":
		err = confirmReap(ctx, cfg)
	case "_builder":
		err = cmdWorker(ctx, cfg)
	case "_report":
		var req reportRequest
		if err = json.NewDecoder(os.Stdin).Decode(&req); err == nil {
			if req.Block == "" {
				err = errors.New("missing remote builder block")
			} else {
				err = receiveReport(ctx, cfg, req.Args, req.Block)
			}
		}
	case "cordon", "uncordon":
		err = cmdCordon(cfg, os.Args[1], os.Args[2:])
	case "status":
		err = cmdStatus(ctx, cfg, os.Args[2:])
	case "push-status":
		err = cmdPushStatus(ctx, cfg, os.Args[2:])
	case "boot":
		err = cmdBoot(ctx, cfg, os.Args[2:])
	case "delegate":
		err = cmdDelegate(ctx, cfg, os.Args[2:])
	case "relinquish":
		err = cmdRelinquish(os.Args[2:])
	case "spawn":
		err = cmdSpawn(ctx, cfg, os.Args[2:])
	case "report":
		err = cmdReport(ctx, cfg, os.Args[2:])
	case "reply":
		err = cmdReply(ctx, cfg, os.Args[2:])
	case "eval-record":
		err = cmdEvalRecord(ctx, cfg, os.Args[2:])
	case "issue":
		err = cmdIssue(ctx, cfg, os.Args[2:])
	case "sync-releases":
		err = cmdSyncReleases(ctx, cfg, os.Args[2:])
	case "drain":
		err = cmdDrain(ctx, cfg, os.Args[2:])
	case "reap":
		err = cmdReap(ctx, cfg, os.Args[2:])
	case "serve":
		err = cmdServe(ctx, cfg, os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "feedbackkit-runner %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `feedbackkit-runner — nondestructive Go runner for the FeedbackKit Rex Loop (legacy alias: rex-runner)

Usage:
  feedbackkit-runner <command> [flags]

Commands:
  status         Show Rex session, coordinator, optional orchestrator, inbox depth, and builder runs
  cordon         Refuse new builders on a host, optionally until its 15-minute load falls
  uncordon       Allow new builders on a host again
  capture        Read a local or remote builder pane by --chat
  push-status    Publish sanitized Rex status snapshot to Worker (/about live dashboard)
  boot           Ensure feedback-loop session, Tab 1 coordinator, optional Tab 2 orchestrator, and resume unfinished runs
  delegate       Enqueue a [main_brief] task from Tab 1 Coordinator to Tab 2 Orchestrator (3-layer mode)
  spawn          Create an isolated run folder + run.json, open a Rex tab, enqueue inbox
  relinquish     Hand an existing --run directory to its owner without closing its pane
  report         Record builder progress/completion (or orchestrator handback via --to main), upload visual proof media, and enqueue inbox
  reply          Post a user-facing reply/status/area/after-media back to the FeedbackKit Worker (phone/app)
  eval-record    Record a strongly-typed BuilderRunEval to the FeedbackKit Worker (POST /evals)
  issue          Issues for bug chats: show | triage | open [--no-chat --from] | skip | link | unlink | audit | close-released (config.json issues.enabled)
  sync-releases  Promote on_main shipped commits to their GitHub Release tags across /board and /changelog
  drain          Deliver queued inbox events to coordinator/orchestrator Rex blocks and ack cursors
  lanes          List every workflow a merge to the default branch starts (--dispatch runs them on a branch)
  cleanup-list   List paused cleanup evidence across explicitly supplied roots (read-only)
  reap           Deterministically close/prune clean, pushed runs idle past TTL
  serve          Run the long-lived wake-up loop (boot + OSC 7501 drain + reap + optional opt-in Worker poll)
  version        Show the git commit, build time and dirty flag of this binary
`)
}

// appendRoutedEvent appends ev to the inbox owned by its kind under the current 2-layer / 3-layer config.
func appendRoutedEvent(cfg config.Config, ev inbox.Event) (inbox.Target, inbox.Event, error) {
	target := inbox.Route(cfg.OrchestratorEnabled, ev.Kind)
	saved, err := inbox.ForTarget(cfg.StateDir, target).Append(ev)
	return target, saved, err
}

type statusSnapshot struct {
	Cordons                  cordons             `json:"cordons,omitempty"`
	Version                  versionInfo         `json:"version"`
	SessionName              string              `json:"session_name"`
	SessionID                string              `json:"session_id,omitempty"`
	CoordWindowID            string              `json:"coord_window_id,omitempty"`
	CoordBlockID             string              `json:"coord_block_id,omitempty"`
	InboxPending             int                 `json:"inbox_pending"`
	OrchestratorEnabled      bool                `json:"orchestrator_enabled,omitempty"`
	OrchestratorWindow       string              `json:"orchestrator_window,omitempty"`
	OrchestratorWindowID     string              `json:"orchestrator_window_id,omitempty"`
	OrchestratorBlockID      string              `json:"orchestrator_block_id,omitempty"`
	OrchestratorInboxPending int                 `json:"orchestrator_inbox_pending,omitempty"`
	Runs                     []state.RunManifest `json:"runs"`
	ClaimApps                []string            `json:"claim_apps"`
	GeneratedAtUTC           time.Time           `json:"generated_at_utc"`
}

func buildStatus(ctx context.Context, cfg config.Config, rc *rex.Client) (statusSnapshot, error) {
	orchSpec := orchestratorTabSpec(cfg)
	snap := statusSnapshot{
		Version:             currentVersion(),
		SessionName:         cfg.SessionName,
		OrchestratorEnabled: cfg.OrchestratorEnabled,
		Runs:                []state.RunManifest{},
		ClaimApps:           []string{},
		GeneratedAtUTC:      time.Now().UTC(),
	}
	if cfg.OrchestratorEnabled {
		snap.OrchestratorWindow = orchSpec.WindowLabel
	}
	if sess, err := findCoordSession(ctx, cfg, rc); err == nil && sess != nil {
		snap.SessionID = sess.SessionID
		if wins, err := rc.ListWindows(ctx, sess.SessionID); err == nil {
			for _, w := range wins {
				if w.Label == cfg.CoordWindow {
					snap.CoordWindowID = w.WindowID
					snap.CoordBlockID = w.FocusedBlockID
				}
				if w.Label == orchSpec.WindowLabel {
					snap.OrchestratorWindow = w.Label
					snap.OrchestratorWindowID = w.WindowID
					snap.OrchestratorBlockID = w.FocusedBlockID
				}
			}
		}
	}
	if pending, _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending(); err == nil {
		snap.InboxPending = len(pending)
	}
	if pending, _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Pending(); err == nil {
		snap.OrchestratorInboxPending = len(pending)
	}
	if runs, err := state.ListAll(cfg.RunsDir); err == nil && len(runs) > 0 {
		snap.Runs = runs
	}
	for app := range cfg.ClaimApps {
		snap.ClaimApps = append(snap.ClaimApps, app)
	}
	sort.Strings(snap.ClaimApps)
	return snap, nil
}

func pushLiveStatus(ctx context.Context, cfg config.Config, rc *rex.Client, coordState, orchState string, daemon bool) error {
	if cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return errors.New("FEEDBACKKIT_URL and FEEDBACKKIT_RUNNER_TOKEN are required")
	}
	snap, err := buildStatus(ctx, cfg, rc)
	if err != nil {
		return err
	}
	configDirs := claudeConfigDirs()
	runs := make([]worker.RexRunSummary, 0, len(snap.Runs))
	for _, r := range snap.Runs {
		model := reportedModel{Model: r.Model, Source: modelSourceConfigured}
		if r.Host == "" && r.Status != state.StatusRelinquished {
			model = sessionReportedModel(configDirs, r.Agent, r.Dir, r.SessionID, r.Model)
		}
		runs = append(runs, worker.RexRunSummary{
			ChatID:      r.ChatID,
			App:         r.App,
			Agent:       r.Agent,
			Model:       model.Model,
			ModelSource: string(model.Source),
			Status:      string(r.Status),
			UpdatedAtMs: r.UpdatedAt.UnixMilli(),
		})
	}
	if coordState == "" {
		coordState = "idle"
	}
	if cfg.OrchestratorEnabled && orchState == "" {
		orchState = "idle"
	}
	coordAgent, coordModel := tabReportedModel(configDirs, mainTabSpec(cfg))
	var orchAgent string
	var orchModel reportedModel
	if cfg.OrchestratorEnabled {
		orchAgent, orchModel = tabReportedModel(configDirs, orchestratorTabSpec(cfg))
	}
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	if err := wc.PushRexStatus(ctx, worker.RexStatusPayload{
		SessionName:              snap.SessionName,
		SessionActive:            snap.SessionID != "",
		CoordinatorActive:        snap.CoordBlockID != "",
		CoordinatorState:         coordState,
		CoordinatorAgent:         coordAgent,
		CoordinatorModel:         coordModel.Model,
		CoordinatorModelSource:   string(coordModel.Source),
		InboxPending:             snap.InboxPending,
		OrchestratorEnabled:      cfg.OrchestratorEnabled,
		OrchestratorActive:       snap.OrchestratorBlockID != "",
		OrchestratorState:        orchState,
		OrchestratorAgent:        orchAgent,
		OrchestratorModel:        orchModel.Model,
		OrchestratorModelSource:  string(orchModel.Source),
		OrchestratorInboxPending: snap.OrchestratorInboxPending,
		DaemonRunning:            daemon,
		ClaimApps:                snap.ClaimApps,
		Runs:                     runs,
	}); err != nil {
		return err
	}

	// Capture live Rex panes & recent inbox for authenticated `/about/inspect` drill-down.
	// One Rex client per server captures them all; a pane it lacks is captured on its own.
	var panes []worker.RexInspectPane
	var openRuns []state.RunManifest
	for _, r := range snap.Runs {
		if r.Status != state.StatusRelinquished && r.Status != state.StatusReaped {
			openRuns = append(openRuns, r)
		}
	}
	tabs := []rex.BlockRef{
		{SessionID: snap.SessionID, BlockID: snap.CoordBlockID},
		{SessionID: snap.SessionID, BlockID: snap.OrchestratorBlockID},
	}
	reads := readTickBlocks(ctx, cfg, rc, openRuns, tabs, rex.ReadCapture)
	rc = reads.client(rc, "")
	if snap.SessionID != "" && snap.CoordBlockID != "" {
		if capText, err := rc.Capture(ctx, snap.SessionID, snap.CoordBlockID); err == nil {
			panes = append(panes, worker.RexInspectPane{
				ID:      cfg.CoordWindow,
				Label:   "Coordinator Main",
				Kind:    "coordinator",
				Status:  coordState,
				Agent:   coordAgent,
				Capture: capText,
			})
		}
	}
	if snap.SessionID != "" && snap.OrchestratorBlockID != "" {
		if capText, err := rc.Capture(ctx, snap.SessionID, snap.OrchestratorBlockID); err == nil {
			orchSpec := orchestratorTabSpec(cfg)
			panes = append(panes, worker.RexInspectPane{
				ID:      orchSpec.WindowLabel,
				Label:   "Orchestrator",
				Kind:    "orchestrator",
				Status:  orchState,
				Agent:   orchSpec.Agent,
				Capture: capText,
			})
		}
	}
	for _, r := range snap.Runs {
		if r.Status == state.StatusRelinquished || r.Status == state.StatusReaped || r.RexSessionID == "" || r.RexBlockID == "" {
			continue
		}
		builder, err := builderClient(cfg, rc, r)
		if err != nil {
			continue
		}
		builder = reads.client(builder, r.Host)
		if capText, err := builder.Capture(ctx, r.RexSessionID, r.RexBlockID); err == nil {
			panes = append(panes, worker.RexInspectPane{
				ID:      r.ChatID,
				Label:   r.ChatID + " (" + r.App + ")",
				Kind:    "builder",
				Status:  string(r.Status),
				Agent:   r.Agent,
				App:     r.App,
				Capture: capText,
			})
		}
	}
	var merged []inbox.Event
	if evs, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Recent(20); err == nil {
		merged = append(merged, evs...)
	}
	if evs, err := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Recent(20); err == nil {
		merged = append(merged, evs...)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].CreatedAt.Before(merged[j].CreatedAt)
	})
	if len(merged) > 20 {
		merged = merged[len(merged)-20:]
	}
	recentInbox := make([]worker.RexInspectInboxEvent, 0, len(merged))
	for _, ev := range merged {
		recentInbox = append(recentInbox, worker.RexInspectInboxEvent{
			ID:        ev.ID,
			Kind:      ev.Kind,
			ChatID:    ev.ChatID,
			App:       ev.App,
			Status:    ev.Status,
			Summary:   ev.Summary,
			CreatedAt: ev.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	_ = wc.PushRexInspect(ctx, worker.RexInspectPayload{
		SessionName: snap.SessionName,
		Panes:       panes,
		RecentInbox: recentInbox,
	})
	return nil
}

func cmdPushStatus(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("push-status", flag.ExitOnError)
	coordState := fs.String("coord-state", "idle", "current coordinator OSC 7501 state")
	orchState := fs.String("orch-state", "idle", "current orchestrator OSC 7501 state")
	daemon := fs.Bool("daemon", false, "mark daemon_running=true")
	_ = fs.Parse(args)

	cfg.ClaimApps = config.LoadRuntimeClaimApps(cfg.StateDir, cfg.ClaimApps)
	if err := pushLiveStatus(ctx, cfg, rex.NewClient(cfg.RexBinary), *coordState, *orchState, *daemon); err != nil {
		return err
	}
	fmt.Printf("pushed Rex status + live inspect snapshot to %s\n", strings.TrimRight(cfg.WorkerURL, "/"))
	return nil
}

func cmdReply(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("reply", flag.ExitOnError)
	chatID := fs.String("chat", "", "FeedbackKit chat ID (e.g. fb_...)")
	text := fs.String("text", "", "reply text to show on Jai's phone/app")
	app := fs.String("app", "", "app slug (auto-resolved from chat record if omitted)")
	login := fs.String("login", "", "sender GitHub login (auto-resolved from chat record if omitted)")
	working := fs.Bool("working", false, "whether the agent is still actively working")
	activity := fs.String("activity", "", "optional short working status line (<=80 chars)")
	title := fs.String("title", "", "the chat's name, what it is about (<=140 chars): set once; later ones are ignored unless --rename")
	rename := fs.Bool("rename", false, "with --title: rename the chat on purpose. Never overrides a name the sender gave it")
	renameByUserRequest := fs.Bool("rename-by-user-request", false, "with --title: rename because the sender explicitly asked. Wins over any name")
	area := fs.String("area", "", "optional Feature Area tag (<=40 chars, e.g. Alerts, Workspaces, PR Diff)")
	category := fs.String("category", "", "optional changelog category override (feature|fix|design|perf|ops)")
	builderAgent := fs.String("builder-agent", "", "optional builder agent override (auto-resolved from run.json if omitted)")
	builderModel := fs.String("builder-model", "", "optional builder model override (auto-resolved from run.json if omitted)")
	var ships shipFlags
	fs.Var(&ships, "ship", "what the chat shipped: owner/repo@sha[@release-tag]; repeatable. Sets the chat's status to On main / Released; kept for later replies")
	fs.Var(&ships, "ships", "alias for --ship")
	var afterMedia mediaFlags
	fs.Var(&afterMedia, "after", "optional after-state verification screenshot or video: <path>[::<caption>]; repeatable")
	ask := fs.Bool("ask", false, "this reply asks the sender a question: the chat shows Needs you until they answer, also with --working or after a release. A later reply without --ask clears it")
	_ = fs.Parse(args)

	if *chatID == "" {
		return errors.New("--chat is required")
	}
	intent, err := titleIntentOf(*title, *rename, *renameByUserRequest)
	if err != nil {
		return err
	}
	if cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return errors.New("FEEDBACKKIT_URL and FEEDBACKKIT_RUNNER_TOKEN are required")
	}
	return postReply(ctx, cfg, replyInput{
		ChatID: *chatID, Text: *text, App: *app, Login: *login,
		Working: *working, Activity: *activity, Title: *title, TitleIntent: intent, Area: *area,
		Category: *category, BuilderAgent: *builderAgent, BuilderModel: *builderModel,
		Ships: ships, AfterMedia: afterMedia, Ask: *ask,
	})
}

// titleIntentOf reads the rename flags: none is an ordinary title (set once), and either needs a --title.
func titleIntentOf(title string, rename, byUserRequest bool) (string, error) {
	switch {
	case rename && byUserRequest:
		return "", errors.New("pass one of --rename and --rename-by-user-request")
	case (rename || byUserRequest) && strings.TrimSpace(title) == "":
		return "", errors.New("--rename and --rename-by-user-request need --title")
	case byUserRequest:
		return worker.TitleIntentRenameByUserRequest, nil
	case rename:
		return worker.TitleIntentRename, nil
	default:
		return "", nil
	}
}

// replyInput is one `rex-runner reply`: its flags, parsed.
type replyInput struct {
	ChatID, Text, App, Login string
	Working                  bool
	Activity                 string
	Title                    string
	// TitleIntent is empty (an ordinary, set-once title) or one of the worker.TitleIntent* renames.
	TitleIntent  string
	Area         string
	Category     string
	BuilderAgent string
	BuilderModel string
	Ships        []string
	AfterMedia   []string
	Ask          bool
}

// postReply records the reply on the chat's record and posts the chat's whole agent side to the Worker.
func postReply(ctx context.Context, cfg config.Config, in replyInput) error {
	var (
		rec             state.ChatRecord
		msgCount        int
		normalizedTitle = normalizeTitle(in.Title, 140)
		normalizedArea  = normalizeTitle(in.Area, 40)
		builderAgent    = strings.TrimSpace(in.BuilderAgent)
		builderModel    = strings.TrimSpace(in.BuilderModel)
	)
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	if err := state.WithChatLock(cfg.StateDir, in.ChatID, func() error {
		loaded, err := state.LoadChat(cfg.StateDir, in.ChatID)
		if err != nil {
			if !os.IsNotExist(err) {
				return err
			}
			loaded = state.ChatRecord{ChatID: in.ChatID}
		}
		if in.App != "" {
			loaded.App = in.App
		}
		if in.Login != "" {
			loaded.Login = in.Login
		}
		if loaded.App == "" || loaded.Login == "" {
			return errors.New("chat app/login unknown; pass --app and --login")
		}
		if strings.TrimSpace(in.Text) != "" {
			now := time.Now().UTC()
			loaded.Messages = append(loaded.Messages, state.ChatReply{
				ID:   fmt.Sprintf("rex-%d", now.UnixNano()),
				Text: strings.TrimSpace(in.Text),
				At:   now.Format(time.RFC3339),
			})
		}
		if len(in.Ships) > 0 {
			landed, err := resolveShipped(in.Ships)
			if err != nil {
				return err
			}
			loaded.Shipped = landed
		}
		// The latest reply says whether a question is open.
		loaded.Asks = in.Ask
		if normalizedTitle != "" && loaded.Title == "" {
			// Kept until the Worker says what the name is now; it, not this reply, decides (worker/src/title-owner.ts).
			loaded.Title = normalizedTitle
		}
		if normalizedArea != "" {
			loaded.Area = normalizedArea
		}
		var act *string
		normAct := ""
		if in.Working {
			if s := normalizeActivity(in.Activity); s != "" {
				normAct = s
				act = &s
			}
		}
		loaded.Working = in.Working
		loaded.Activity = normAct
		// Stage explicit shipped commits until the Worker verifies they belong to this chat.
		if len(in.Ships) == 0 {
			if err := state.SaveChat(cfg.StateDir, loaded); err != nil {
				return err
			}
		}
		msgs := make([]worker.AgentMessage, 0, len(loaded.Messages))
		for _, m := range loaded.Messages {
			msgs = append(msgs, worker.AgentMessage{ID: m.ID, Text: m.Text, At: m.At})
		}
		if builderAgent == "" && builderModel == "" {
			if run, ok := findLatestRunForChat(cfg.RunsDir, loaded.ChatID); ok {
				builderAgent = strings.TrimSpace(run.Agent)
				builderModel = strings.TrimSpace(run.Model)
			}
		}
		answer, err := wc.PostAgentAnswer(ctx, worker.AgentSidePayload{
			App:          loaded.App,
			Login:        loaded.Login,
			Chat:         loaded.ChatID,
			Messages:     msgs,
			IsWorking:    in.Working,
			Activity:     act,
			Thread:       nil,
			Shipped:      loaded.Shipped,
			Asks:         loaded.Asks,
			Title:        normalizedTitle,
			TitleIntent:  in.TitleIntent,
			Area:         normalizedArea,
			BuilderAgent: builderAgent,
			BuilderModel: builderModel,
		})
		if err != nil {
			return err
		}
		titleChanged := answer.Title != "" && answer.Title != loaded.Title
		if titleChanged {
			loaded.Title = answer.Title
		}
		if len(in.Ships) > 0 || titleChanged {
			if err := state.SaveChat(cfg.StateDir, loaded); err != nil {
				return err
			}
		}
		if normalizedTitle != "" && answer.Title != "" && answer.Title != normalizedTitle {
			fmt.Fprintf(os.Stderr, "title kept as %q (set by %s): names are set once; pass --rename, or --rename-by-user-request when the sender asked\n", answer.Title, answer.TitleSetBy)
		}
		rec = loaded
		msgCount = len(msgs)
		return nil
	}); err != nil {
		return err
	}
	if len(in.AfterMedia) > 0 {
		if _, err := uploadChangelogMediaSpecs(ctx, wc, rec.ChatID, "after", "", in.AfterMedia); err != nil {
			return err
		}
	}
	if strings.TrimSpace(in.Category) != "" || (len(in.AfterMedia) > 0 && (normalizedTitle != "" || normalizedArea != "")) {
		if err := wc.UpsertChangelogEntry(ctx, worker.ChangelogEntryPayload{
			ChatID:       rec.ChatID,
			Headline:     normalizedTitle,
			Category:     strings.TrimSpace(in.Category),
			Area:         normalizedArea,
			BuilderAgent: builderAgent,
			BuilderModel: builderModel,
		}); err != nil {
			return err
		}
	}
	fmt.Printf("replied to %s (%s/%s): %d message(s) working=%v asks=%v\n", rec.ChatID, rec.App, rec.Login, msgCount, in.Working, rec.Asks)
	return nil
}

func cmdStatus(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "output JSON snapshot")
	_ = fs.Parse(args)

	snap, err := buildStatus(ctx, cfg, rex.NewClient(cfg.RexBinary))
	if err != nil {
		return err
	}
	p, err := readPlacement(cfg)
	if err != nil {
		return err
	}
	snap.Cordons, err = activeCordons(ctx, cfg, p.Remote)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(snap)
	}
	fmt.Printf("version:     %s\n", snap.Version)
	fmt.Printf("session:     %s (%s)\n", snap.SessionName, orNone(snap.SessionID))
	fmt.Printf("coordinator: %s (window=%s block=%s)\n", cfg.CoordWindow, orNone(snap.CoordWindowID), orNone(snap.CoordBlockID))
	fmt.Printf("inbox:       %d pending event(s)\n", snap.InboxPending)
	if snap.OrchestratorEnabled || snap.OrchestratorWindowID != "" || snap.OrchestratorInboxPending > 0 {
		orchWin := snap.OrchestratorWindow
		if orchWin == "" {
			orchWin = orchestratorTabSpec(cfg).WindowLabel
		}
		fmt.Printf("orchestrator:%s %s (enabled=%v window=%s block=%s)\n", "", orchWin, snap.OrchestratorEnabled, orNone(snap.OrchestratorWindowID), orNone(snap.OrchestratorBlockID))
		fmt.Printf("orch inbox:  %d pending event(s)\n", snap.OrchestratorInboxPending)
	}
	fmt.Printf("cordons:     %d\n", len(snap.Cordons))
	for host, c := range snap.Cordons {
		fmt.Printf("  - %s", host)
		if c.UntilLoad > 0 {
			fmt.Printf(" until 15-minute load < %g", c.UntilLoad)
		}
		fmt.Println()
	}
	fmt.Printf("runs:        %d recorded in %s\n", len(snap.Runs), cfg.RunsDir)
	for _, r := range snap.Runs {
		fmt.Printf("  - %-14s [%s] agent=%-6s repo=%s tab=%s dir=%s\n", r.ChatID, r.Status, r.Agent, r.Repo, orNone(r.RexWindowLabel), r.Location())
	}
	return nil
}

func ensureCoordinator(ctx context.Context, cfg config.Config, rc *rex.Client) (rex.CreatedWindow, error) {
	return ensurePersistentTab(ctx, cfg, rc, mainTabSpec(cfg))
}

func ensureOrchestrator(ctx context.Context, cfg config.Config, rc *rex.Client) (rex.CreatedWindow, error) {
	return ensurePersistentTab(ctx, cfg, rc, orchestratorTabSpec(cfg))
}

func ensurePersistentTab(ctx context.Context, cfg config.Config, rc *rex.Client, spec persistentTabSpec) (tab rex.CreatedWindow, err error) {
	err = withTabLimitBaseline(cfg.StateDir, spec, func(path string) error {
		tab, err = findOrLaunchPersistentTab(ctx, cfg, rc, spec, path)
		return err
	})
	return tab, err
}

func findOrLaunchPersistentTab(ctx context.Context, cfg config.Config, rc *rex.Client, spec persistentTabSpec, baselinePath string) (rex.CreatedWindow, error) {
	var (
		sessionID     string
		hasTranscript bool
	)
	if strings.EqualFold(strings.TrimSpace(spec.Agent), "agy") {
		if err := os.MkdirAll(spec.Dir, 0o755); err != nil {
			return rex.CreatedWindow{}, fmt.Errorf("%s dir: %w", spec.Role, err)
		}
		if err := ensureAgyTrustedWorkspace(spec.Dir); err != nil {
			log.Printf("trust agy %s dir %s: %v", spec.Role, spec.Dir, err)
		}
		hasTranscript = agyCoordStarted(spec.Dir)
	} else {
		var err error
		sessionID, err = ensureCoordSessionID(spec.Dir)
		if err != nil {
			return rex.CreatedWindow{}, fmt.Errorf("%s session id: %w", spec.Role, err)
		}
		hasTranscript = coordTranscriptExists(spec.Dir, sessionID)
	}
	cmdArgs := tabCommand(cfg, spec, sessionID, hasTranscript)
	recordLaunch := func(created rex.CreatedWindow, err error) (rex.CreatedWindow, error) {
		if err != nil {
			return created, err
		}
		now := time.Now().UTC()
		if err := state.WriteAtomic(baselinePath, tabLimitBaseline{BlockID: created.BlockID, LaunchedAt: now}); err != nil {
			return created, fmt.Errorf("record %s launch: %w", spec.Role, err)
		}
		if strings.EqualFold(strings.TrimSpace(spec.Agent), "agy") {
			_ = os.WriteFile(filepath.Join(spec.Dir, ".agy-started"), []byte(now.Format(time.RFC3339)+"\n"), 0o600)
		}
		return created, nil
	}

	sess, err := findCoordSession(ctx, cfg, rc)
	if err != nil {
		return rex.CreatedWindow{}, err
	}
	if sess == nil {
		if spec.Target != inbox.TargetMain {
			// Ensure Tab 1 creates the shared feedback-loop session first so Tab 1 stays index 1.
			coord, err := ensureCoordinator(ctx, cfg, rc)
			if err != nil {
				return rex.CreatedWindow{}, err
			}
			sess = &rex.Session{SessionID: coord.SessionID, Label: cfg.SessionName}
		} else {
			return recordLaunch(rc.NewSession(ctx, cfg.SessionName, spec.WindowLabel, spec.Dir, cmdArgs))
		}
	}
	wins, err := rc.ListWindows(ctx, sess.SessionID)
	if err != nil {
		return rex.CreatedWindow{}, err
	}
	for _, w := range wins {
		if w.Label == spec.WindowLabel {
			return rex.CreatedWindow{
				SessionID: sess.SessionID,
				WindowID:  w.WindowID,
				BlockID:   w.FocusedBlockID,
			}, nil
		}
	}
	return recordLaunch(rc.NewWindow(ctx, sess.SessionID, spec.WindowLabel, spec.Dir, false, cmdArgs))
}

// findCoordSession finds the coordinator's Rex session by label and remembers its ID. Agents in the session
// rename it (Rex asks every agent to name its session); when the label is gone but the remembered session is
// still there, it is renamed back and used, so a rename never starts a second coordinator.
func findCoordSession(ctx context.Context, cfg config.Config, rc *rex.Client) (*rex.Session, error) {
	sessions, err := rc.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	saved := filepath.Join(cfg.StateDir, "coordinator-session")
	for i := range sessions {
		if sessions[i].Label == cfg.SessionName {
			if raw, _ := os.ReadFile(saved); strings.TrimSpace(string(raw)) != sessions[i].SessionID {
				_ = os.WriteFile(saved, []byte(sessions[i].SessionID+"\n"), 0o600)
			}
			return &sessions[i], nil
		}
	}
	raw, _ := os.ReadFile(saved)
	id := strings.TrimSpace(string(raw))
	if id == "" {
		return nil, nil
	}
	for i := range sessions {
		if sessions[i].SessionID == id {
			log.Printf("coordinator session %s was renamed to %q; renaming back to %q", id, sessions[i].Label, cfg.SessionName)
			if err := rc.RenameSession(ctx, id, cfg.SessionName); err != nil {
				log.Printf("rename back failed: %v", err)
			}
			sessions[i].Label = cfg.SessionName
			return &sessions[i], nil
		}
	}
	return nil, nil
}

// builderCommand is the builder's command line. launch picks the account of a Claude builder: `claude-switch` with an
// account, or the sign-in of its config dir. REX_SESSION_NAMING=false is read by the Rex
// SessionStart hook in that home: builders share one Rex session, so they must not be told to name it.
func builderCommand(agent, model, effort, sessionID, prompt string, launch claudeLaunch, resume bool) ([]string, error) {
	effortArgs, err := builderEffortArgs(agent, model, effort)
	if err != nil {
		return nil, err
	}
	switch agent {
	case "claude":
		args := []string{"env", "REX_SESSION_NAMING=false"}
		resumed := resume && sessionID != ""
		switch {
		case launch.Account != "" && resumed:
			// claude-switch keeps the session on its account unless that account is out.
			args = append(args, launch.SwitchBin, "resume", sessionID, "--next")
			args = append(append(args, launch.switchConfigDirArgs()...), "--")
		case launch.Account != "":
			args = append(args, launch.SwitchBin, "run", "--account", launch.Account)
			args = append(append(args, launch.switchConfigDirArgs()...), "--")
		case launch.ConfigDir != "":
			args = append(args, "CLAUDE_CONFIG_DIR="+launch.ConfigDir, "claude")
		default:
			args = append(args, "claude")
		}
		args = append(args, "--dangerously-skip-permissions")
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, effortArgs...)
		if resumed && launch.Account == "" {
			args = append(args, "--resume", sessionID)
		} else if !resumed && sessionID != "" {
			args = append(args, "--session-id", sessionID)
		}
		if !resume && prompt != "" {
			args = append(args, prompt)
		}
		return args, nil
	case "codex":
		return codexBuilderCommand(model, effortArgs, sessionID, prompt, "", false, resume), nil
	case "agy":
		args := []string{"env", "REX_SESSION_NAMING=false", resolveAgyBin(), "--dangerously-skip-permissions"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, effortArgs...)
		if resume {
			if sessionID != "" {
				args = append(args, "--conversation", sessionID)
			} else {
				args = append(args, "--continue")
			}
		} else if prompt != "" {
			args = append(args, "-i", prompt)
		}
		return args, nil
	default:
		return nil, fmt.Errorf("unsupported agent %q (expected claude, codex, or agy)", agent)
	}
}

func codexBuilderCommand(model string, effortArgs []string, sessionID, prompt, home string, standard, resume bool) []string {
	var args []string
	if resume {
		args = append(args, "resume")
	}
	args = append(args, "--yolo")
	if model != "" {
		args = append(args, "--model", model)
	}
	if standard {
		args = append(args, "-c", `service_tier="default"`)
	}
	args = append(args, effortArgs...)
	switch {
	case resume && sessionID != "":
		args = append(args, sessionID)
	case resume:
		args = append(args, "--last")
	case prompt != "":
		args = append(args, prompt)
	}
	if home != "" || standard {
		return codexArgs(home, args...)
	}
	return append([]string{"codex"}, args...)
}

func resumeBuilderCommand(cfg config.Config, m state.RunManifest) ([]string, error) {
	if m.Agent != "codex" || (m.CodexAccount == "" && m.BuilderKind != "feature") {
		return builderCommand(m.Agent, m.Model, m.Effort, m.SessionID, "", builderLaunch(cfg, m.ClaudeAccount), true)
	}
	home := ""
	if m.CodexAccount != "" && m.CodexAccount != codexDefaultAccount {
		homes, err := config.LoadCodexAccounts(cfg.StateDir)
		if err != nil {
			return nil, err
		}
		home = homes[m.CodexAccount]
		if home == "" {
			return nil, fmt.Errorf("Codex resume needs the configured account %q", m.CodexAccount)
		}
	}
	effortArgs, err := builderEffortArgs(m.Agent, m.Model, m.Effort)
	if err != nil {
		return nil, err
	}
	return codexBuilderCommand(m.Model, effortArgs, m.SessionID, "", home, m.BuilderKind == "feature", true), nil
}

// BuilderEfforts are the reasoning efforts `spawn --effort` accepts across builders.
var BuilderEfforts = []string{"low", "medium", "high", "xhigh", "persistent"}

// builderEffortFlags is how each builder agent is given a reasoning effort on its command line:
//   - claude: `--effort <level>` (Claude Code; the same flag the coordinator tab gets)
//   - agy: `--effort <level>` (Antigravity CLI)
//   - codex: `-c model_reasoning_effort=<level>`: Codex has no effort flag, only this config override, which
//     `codex resume` takes too
var builderEffortFlags = map[string]func(level string) []string{
	"claude": func(level string) []string { return []string{"--effort", level} },
	"agy":    func(level string) []string { return []string{"--effort", level} },
	"codex":  func(level string) []string { return []string{"-c", "model_reasoning_effort=" + level} },
}

// builderEffortArgs answers the arguments that give agent the effort; none for "" (the agent's own default).
func builderEffortArgs(agent, model, effort string) ([]string, error) {
	if effort == "" {
		return nil, nil
	}
	if !slices.Contains(BuilderEfforts, effort) {
		return nil, fmt.Errorf("unsupported effort %q (expected %s)", effort, strings.Join(BuilderEfforts, ", "))
	}
	if effort == "persistent" && (agent != "codex" || model != codexFeatureModel) {
		return nil, fmt.Errorf("effort %q requires Codex with %s", effort, codexFeatureModel)
	}
	flags, ok := builderEffortFlags[agent]
	if !ok {
		return nil, fmt.Errorf("agent %q takes no effort", agent)
	}
	return flags(effort), nil
}

func cmdBoot(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "report what boot would start without opening Rex windows")
	withOrch := fs.Bool("orchestrator", false, "also ensure Tab 2 orchestrator even if orchestrator_enabled is false")
	_ = fs.Parse(args)

	rc := rex.NewClient(cfg.RexBinary)
	if *dryRun {
		snap, err := buildStatus(ctx, cfg, rc)
		if err != nil {
			return err
		}
		fmt.Printf("[dry-run] session=%s coord_block=%s orch_enabled=%v orch_block=%s runs=%d\n",
			orNone(snap.SessionID), orNone(snap.CoordBlockID), cfg.OrchestratorEnabled || *withOrch, orNone(snap.OrchestratorBlockID), len(snap.Runs))
		return nil
	}

	coord, err := ensureCoordinator(ctx, cfg, rc)
	if err != nil {
		return err
	}
	fmt.Printf("coordinator ready: session=%s window=%s block=%s\n", coord.SessionID, coord.WindowID, coord.BlockID)

	if cfg.OrchestratorEnabled || *withOrch {
		orch, err := ensureOrchestrator(ctx, cfg, rc)
		if err != nil {
			return err
		}
		fmt.Printf("orchestrator ready: session=%s window=%s block=%s\n", orch.SessionID, orch.WindowID, orch.BlockID)
	}

	wins, err := rc.ListWindows(ctx, coord.SessionID)
	if err != nil {
		return err
	}
	liveByID := map[string]bool{}
	liveByLabel := map[string]bool{}
	for _, w := range wins {
		liveByID[w.WindowID] = true
		liveByLabel[w.Label] = true
	}

	runs, err := state.ListAll(cfg.RunsDir)
	if err != nil {
		return err
	}
	resumed := 0
	for _, m := range runs {
		if m.Host != "" || m.Worker || m.IsTerminal() {
			continue
		}
		if liveByID[m.RexWindowID] || (m.RexWindowLabel != "" && liveByLabel[m.RexWindowLabel]) {
			continue
		}
		cmdArgs, err := resumeBuilderCommand(cfg, m)
		if err != nil {
			log.Printf("skip resume %s: %v", m.ChatID, err)
			continue
		}
		if m.Agent == "claude" {
			launch := builderLaunch(cfg, m.ClaudeAccount)
			if err := preseedClaudeOnboarding(launch.ConfigDir, installedClaudeVersion(ctx)); err != nil {
				log.Printf("preseed claude onboarding %s: %v", launch.ConfigDir, err)
			}
		}
		cmdArgs = withGitSettings(cmdArgs, config.LoadRuntimeGitIncludes(cfg.StateDir), config.LoadRuntimeGitTemplateDir(cfg.StateDir))
		label := m.RexWindowLabel
		if label == "" {
			label = m.ChatID
		}
		created, err := rc.NewWindow(ctx, coord.SessionID, label, m.Dir, false, cmdArgs)
		if err != nil {
			log.Printf("resume %s failed: %v", m.ChatID, err)
			continue
		}
		m.RexSessionID = coord.SessionID
		m.RexWindowID = created.WindowID
		m.RexWindowLabel = label
		m.RexBlockID = created.BlockID
		_ = state.Save(m)
		resumed++
		fmt.Printf("resumed %s in window=%s (%s)\n", m.ChatID, created.WindowID, m.Agent)
	}
	fmt.Printf("boot complete (%d builder run(s) resumed)\n", resumed)
	return nil
}

func cmdDelegate(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("delegate", flag.ExitOnError)
	chatID := fs.String("chat", "", "feedback chat ID (e.g. fb_...)")
	app := fs.String("app", "", "app slug (auto-resolved from chat record if omitted)")
	repo := fs.String("repo", "", "target repository (owner/name; auto-resolved from chat record if omitted)")
	brief := fs.String("brief", "", "task brief for Tab 2 Orchestrator")
	promptAlias := fs.String("prompt", "", "alias for --brief")
	summaryAlias := fs.String("summary", "", "alias for --brief")
	attachments := fs.String("attachments", "", "optional saved attachment paths forwarded to orchestrator")
	activity := fs.String("activity", "", "optional live working status line (<=80 chars)")
	requestedAgent := fs.String("requested-agent", "", "optional user-requested agent (auto-resolved from chat record)")
	requestedModel := fs.String("requested-model", "", "optional user-requested model (auto-resolved from chat record)")
	_ = fs.Parse(args)

	if strings.TrimSpace(*chatID) == "" {
		return errors.New("--chat is required")
	}
	text := strings.TrimSpace(*brief)
	if text == "" {
		text = strings.TrimSpace(*promptAlias)
	}
	if text == "" {
		text = strings.TrimSpace(*summaryAlias)
	}
	if text == "" {
		return errors.New("--brief is required")
	}
	if err := requireTriaged(cfg, *chatID); err != nil {
		return err
	}
	text += issueBriefLine(cfg, *chatID)
	if !cfg.OrchestratorEnabled {
		return errors.New("orchestrator mode is not enabled (set \"orchestrator_enabled\": true in config.json or FEEDBACK_ORCHESTRATOR_ENABLED=1)")
	}

	resolvedApp := strings.TrimSpace(*app)
	resolvedRepo := strings.TrimSpace(*repo)
	resolvedReqAgent := strings.ToLower(strings.TrimSpace(*requestedAgent))
	resolvedReqModel := strings.TrimSpace(*requestedModel)
	if resolvedApp == "" || resolvedRepo == "" || resolvedReqAgent == "" || resolvedReqModel == "" {
		lookupID := baseFeedbackChatID(*chatID)
		if lookupID == "" {
			lookupID = *chatID
		}
		if rec, err := state.LoadChat(cfg.StateDir, lookupID); err == nil {
			if resolvedApp == "" {
				resolvedApp = rec.App
			}
			if resolvedRepo == "" {
				resolvedRepo = rec.Repo
			}
			if resolvedReqAgent == "" {
				resolvedReqAgent = rec.PreferredAgent
			}
			if resolvedReqModel == "" {
				resolvedReqModel = rec.PreferredModel
			}
		}
	}

	ev, err := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Append(inbox.Event{
		Kind:           "main_brief",
		ChatID:         strings.TrimSpace(*chatID),
		App:            resolvedApp,
		Repo:           resolvedRepo,
		Status:         "delegated",
		Summary:        text,
		Attachments:    strings.TrimSpace(*attachments),
		RequestedAgent: resolvedReqAgent,
		RequestedModel: resolvedReqModel,
	})
	if err != nil {
		return err
	}
	if actErr := updateDelegateActivity(ctx, cfg, *chatID, *activity); actErr != nil {
		log.Printf("delegate activity %s: %v", *chatID, actErr)
	}
	fmt.Printf("delegated %s (main_brief) to orchestrator (chat=%s)\n", ev.ID, ev.ChatID)
	return nil
}

type spawnModelSelection struct {
	RequestedAgent    string
	RequestedModel    string
	ActualAgent       string
	ActualModel       string
	ModelFromDefault  bool
	OverriddenByAgent bool
	OverrideReason    string
}

func resolveSpawnModelSelection(
	defaultAgent, defaultModel string,
	flagAgent, flagModel string,
	agentExplicit, modelExplicit bool,
	requestedAgent, requestedModel string,
	overrideReason string,
) spawnModelSelection {
	reqAgent := strings.ToLower(strings.TrimSpace(requestedAgent))
	reqModel := strings.TrimSpace(requestedModel)
	reason := strings.TrimSpace(overrideReason)

	actualAgent := strings.ToLower(strings.TrimSpace(defaultAgent))
	actualModel := strings.TrimSpace(defaultModel)
	modelFromDefault := true
	if agentExplicit {
		actualAgent = strings.ToLower(strings.TrimSpace(flagAgent))
	} else if reqAgent != "" {
		actualAgent = reqAgent
	}
	// A model belongs to one agent: the configured default follows the default agent and the requested model
	// follows the requested agent. Any other agent runs its own default model.
	switch {
	case modelExplicit:
		actualModel = strings.TrimSpace(flagModel)
		modelFromDefault = false
	case reqModel != "" && (reqAgent == "" || actualAgent == reqAgent):
		actualModel = reqModel
		modelFromDefault = false
	case actualAgent != strings.ToLower(strings.TrimSpace(defaultAgent)):
		actualModel = config.DefaultBuilderModelFor(actualAgent)
	}

	agentDiff := reqAgent != "" && actualAgent != reqAgent
	modelDiff := reqModel != "" && actualModel != reqModel
	overridden := agentDiff || modelDiff || reason != ""
	if overridden && reason == "" {
		reason = "Overridden by coordinator/orchestrator at spawn"
	}
	return spawnModelSelection{
		RequestedAgent:    reqAgent,
		RequestedModel:    reqModel,
		ActualAgent:       actualAgent,
		ActualModel:       actualModel,
		ModelFromDefault:  modelFromDefault,
		OverriddenByAgent: overridden,
		OverrideReason:    reason,
	}
}

func cmdSpawn(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("spawn", flag.ExitOnError)
	chatID := fs.String("chat", "", "feedback chat ID (e.g. fb-1a2b3c4d)")
	app := fs.String("app", "", "app slug (e.g. notes, tasks)")
	repo := fs.String("repo", "", "target repository (owner/name)")
	branch := fs.String("branch", "", "git branch name (defaults to chat ID)")
	host := fs.String("host", "auto", "auto, local, or the configured remote SSH alias")
	batchC := fs.Bool("batch-c", false, "eligible for remote execution without Simulator, Xcode, apple-lint, Docker or Mac UI")
	kind := fs.String("kind", "", "builder task kind: feature | fix | read-only (defaults from chat triage)")
	defaultAgent := config.LoadRuntimeBuilderAgent(cfg.StateDir, cfg.BuilderAgent)
	if defaultAgent == "" {
		defaultAgent = config.DefaultBuilderAgent
	}
	defaultModel := config.LoadRuntimeBuilderModel(cfg.StateDir, cfg.BuilderModel)
	agent := fs.String("agent", defaultAgent, "builder agent: claude | codex | agy")
	model := fs.String("model", defaultModel, "optional model override")
	requestedAgent := fs.String("requested-agent", "", "optional user-requested agent (auto-resolved from chat record)")
	requestedModel := fs.String("requested-model", "", "optional user-requested model (auto-resolved from chat record)")
	overrideReason := fs.String("override-reason", "", "optional reason when overriding user-requested agent or model")
	dir := fs.String("dir", "", "working directory (defaults to <runs-dir>/<chat>)")
	prompt := fs.String("prompt", "", "initial task prompt for builder")
	activity := fs.String("activity", "", "optional initial working status line (<=80 chars)")
	effort := fs.String("effort", "", "optional reasoning effort for the builder: "+strings.Join(BuilderEfforts, " | ")+"; persistent requires Codex with "+codexFeatureModel+"; none leaves the agent's default")
	dryRun := fs.Bool("dry-run", false, "write no Rex tabs; print planned spawn")
	_ = fs.Parse(args)

	if *chatID == "" || *app == "" || *repo == "" {
		return errors.New("--chat, --app, and --repo are required")
	}
	if err := requireTriaged(cfg, *chatID); err != nil {
		return err
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	reqAgent := strings.TrimSpace(*requestedAgent)
	reqModel := strings.TrimSpace(*requestedModel)
	lookupID := baseFeedbackChatID(*chatID)
	if lookupID == "" {
		lookupID = *chatID
	}
	if rec, err := state.LoadChat(cfg.StateDir, lookupID); err == nil {
		if reqAgent == "" {
			reqAgent = rec.PreferredAgent
		}
		if reqModel == "" {
			reqModel = rec.PreferredModel
		}
		if *kind == "" && rec.Triage != nil {
			switch rec.Triage.Kind {
			case issues.KindBug:
				*kind = "fix"
			case issues.KindRequest:
				*kind = "feature"
			}
		}
	}
	switch *kind {
	case "feature":
		defaultAgent, defaultModel = "codex", codexFeatureModel
	case "fix", "read-only":
		defaultAgent, defaultModel = "codex", codexDefaultModel
	case "":
	default:
		return fmt.Errorf("unsupported builder kind %q (expected feature, fix, or read-only)", *kind)
	}

	sel := resolveSpawnModelSelection(
		defaultAgent, defaultModel,
		*agent, *model,
		setFlags["agent"], setFlags["model"],
		reqAgent, reqModel,
		*overrideReason,
	)

	job := spawnJob{ChatID: *chatID, App: *app, Repo: *repo, Branch: *branch, Dir: *dir, Kind: *kind, Prompt: *prompt,
		Activity: *activity, Effort: *effort, EffortSet: setFlags["effort"], DryRun: *dryRun, Selection: sel, BatchC: *batchC}
	if p, _ := readPlacement(cfg); p.Worker != nil {
		return errors.New("submit worker spawns via the controller")
	}
	dest, err := chooseHost(ctx, cfg, *host, job)
	if err != nil {
		return err
	}
	job.Prompt += issueBriefLine(cfg, job.ChatID)
	if dest != nil {
		return spawnRemote(ctx, cfg, *dest, job)
	}
	if m, err := state.FindByChat(cfg.RunsDir, job.ChatID); err == nil && m.Host != "" {
		return errors.New("run belongs to a remote builder, use a new chat suffix")
	}
	return spawnHere(ctx, cfg, job, nil)
}

func spawnHere(ctx context.Context, cfg config.Config, job spawnJob, worker *workerConfig) error {
	sel := job.Selection
	job.Prompt += builderRules + builderBuildHostRule(loadBuildHost(cfg.StateDir), worker != nil)
	runDir := job.Dir
	if runDir == "" {
		runDir = filepath.Join(cfg.RunsDir, job.ChatID)
	}
	if worker == nil {
		if _, err := os.Stat(filepath.Join(runDir, pendingFile)); !os.IsNotExist(err) {
			return errors.New("remote dispatch pending, run reap to reconcile")
		}
	}
	if existing, err := state.Load(runDir); err == nil && existing.Status == state.StatusRelinquished {
		return state.ErrRelinquished
	}
	sessionID := ""
	if sel.ActualAgent == "claude" {
		sessionID = newUUIDv4()
	}
	var launch claudeLaunch
	if sel.ActualAgent == "claude" {
		launch = newBuilderLaunch(ctx, cfg, sel.ActualModel)
	}
	requestedEffort := strings.ToLower(strings.TrimSpace(job.Effort))
	actualEffort := requestedEffort
	var codexSelection codexLaunch
	var cmdArgs []string
	if sel.ActualAgent == "codex" {
		feature := job.Kind == "feature"
		if sel.ActualModel == "" {
			sel.ActualModel = codexDefaultModel
		}
		if feature && !job.EffortSet {
			actualEffort = "high"
		}
		effortArgs, err := builderEffortArgs(sel.ActualAgent, sel.ActualModel, actualEffort)
		if err != nil {
			return err
		}
		codexSelection = selectCodexLaunch(ctx, cfg, sel.ActualModel, sel.ModelFromDefault, job.DryRun)
		if codexSelection.Model != sel.ActualModel {
			effortArgs, err = builderEffortArgs(sel.ActualAgent, codexSelection.Model, actualEffort)
			if err != nil {
				return err
			}
		}
		sel.ActualModel = codexSelection.Model
		cmdArgs = codexBuilderCommand(sel.ActualModel, effortArgs, "", job.Prompt, codexSelection.Home, feature, false)
	} else {
		var err error
		cmdArgs, err = builderCommand(sel.ActualAgent, sel.ActualModel, actualEffort, sessionID, job.Prompt, launch, false)
		if err != nil {
			return err
		}
	}

	cmdArgs = withGitSettings(cmdArgs, config.LoadRuntimeGitIncludes(cfg.StateDir), config.LoadRuntimeGitTemplateDir(cfg.StateDir))
	if job.DryRun {
		fmt.Printf("[dry-run] spawn chat=%s dir=%s agent=%s model=%s effort=%s account=%s account_reason=%q overridden=%v cmd=%q\n",
			job.ChatID, runDir, sel.ActualAgent, sel.ActualModel, actualEffort, codexSelection.Account, codexSelection.Reason, sel.OverriddenByAgent, strings.Join(cmdArgs, " "))
		return nil
	}
	if worker == nil && codexSelection.Reason != "" {
		fmt.Printf("Codex account=%s model=%s reason=%q\n", codexSelection.Account, codexSelection.Model, codexSelection.Reason)
	}
	if worker != nil {
		if err := os.Mkdir(runDir, 0700); err != nil {
			return err
		}
	} else if err := os.MkdirAll(runDir, 0o755); err != nil {
		return err
	}
	if sel.ActualAgent == "agy" {
		if err := ensureAgyTrustedWorkspace(runDir); err != nil {
			log.Printf("trust agy run dir %s: %v", runDir, err)
		}
	}
	if sel.ActualAgent == "claude" {
		if err := preseedClaudeOnboarding(launch.ConfigDir, installedClaudeVersion(ctx)); err != nil {
			log.Printf("preseed claude onboarding %s: %v", launch.ConfigDir, err)
		}
		// Trust covers the folders below it, so the runs folder is marked once per account. A --dir outside it is
		// left to the prompt.
		if rel, relErr := filepath.Rel(cfg.RunsDir, runDir); relErr == nil && filepath.IsLocal(rel) {
			if err := ensureClaudeTrustedDir(launch.ConfigDir, cfg.RunsDir); err != nil {
				log.Printf("trust claude runs dir %s: %v", cfg.RunsDir, err)
			}
		}
	}
	rc := rex.NewClient(cfg.RexBinary)
	var session string
	if worker != nil {
		rc = rc.OnServer(worker.Rex)
		sess, err := rc.FindSessionByLabel(ctx, workerSession)
		if err != nil {
			return err
		}
		if sess != nil {
			session = sess.SessionID
		}
	} else {
		coord, err := ensureCoordinator(ctx, cfg, rc)
		if err != nil {
			return err
		}
		session = coord.SessionID
	}
	br := job.Branch
	if br == "" {
		br = job.ChatID
	}
	initialStage := normalizeActivity(job.Activity)
	if initialStage == "" {
		initialStage = ActivityBuilderStarting
	}
	m := state.RunManifest{
		Version:           1,
		Worker:            worker != nil,
		DispatchID:        job.DispatchID,
		ChatID:            job.ChatID,
		App:               job.App,
		Repo:              job.Repo,
		Branch:            br,
		Dir:               runDir,
		Agent:             sel.ActualAgent,
		Model:             sel.ActualModel,
		RequestedAgent:    sel.RequestedAgent,
		RequestedModel:    sel.RequestedModel,
		OverriddenByAgent: sel.OverriddenByAgent,
		OverrideReason:    sel.OverrideReason,
		// Every builder agent takes an effort (builderEffortFlags), so the one asked for is the one it runs at.
		RequestedEffort:    requestedEffort,
		Effort:             actualEffort,
		CodexAccount:       codexSelection.Account,
		CodexAccountReason: codexSelection.Reason,
		BuilderKind:        job.Kind,
		SessionID:          sessionID,
		ClaudeAccount:      launch.Account,
		RexSessionID:       session,
		RexWindowLabel:     job.ChatID,
		Status:             state.StatusActive,
		Stage:              initialStage,
		CreatedAt:          time.Now().UTC(),
	}
	// The pre-push hook identifies new runs through run.json, so write it before the builder starts.
	createdManifest := false
	if _, err := os.Stat(state.ManifestPath(runDir)); errors.Is(err, os.ErrNotExist) {
		if err := state.Save(m); err != nil {
			return err
		}
		createdManifest = true
	} else if err != nil {
		return err
	}
	var created rex.CreatedWindow
	var err error
	if worker != nil && session == "" {
		created, err = rc.NewSession(ctx, workerSession, job.ChatID, runDir, cmdArgs)
		m.RexSessionID = created.SessionID
	} else {
		created, err = openBuilderWindow(ctx, cfg, rc, session, job.ChatID, runDir, cmdArgs, reportedWindowOptions(cfg, rc))
	}
	if err != nil {
		if createdManifest {
			m.Status = state.StatusFailed
			m.Stage = "Builder window failed to open"
			return errors.Join(err, state.Save(m))
		}
		return err
	}
	m.RexWindowID, m.RexBlockID = created.WindowID, created.BlockID
	if err := state.Save(m); err != nil {
		return err
	}
	if worker != nil {
		// Thread collectors record the physical working directory on external volumes.
		if resolved, e := filepath.EvalSymlinks(m.Dir); e == nil {
			m.Dir = resolved
		}
		return json.NewEncoder(os.Stdout).Encode(m)
	}
	return recordSpawn(ctx, cfg, rc, m, job)
}

func recordSpawn(ctx context.Context, cfg config.Config, rc *rex.Client, m state.RunManifest, job spawnJob) error {
	host, dir := "", m.Dir
	if m.Host != "" {
		p, err := readPlacement(cfg)
		if err != nil || p.Remote == nil {
			return errors.New("remote placement unavailable")
		}
		host, dir = p.Remote.WorkspaceHost, m.RemoteDir
	}
	filingPath := queueFiling(cfg, m, host, dir, log.Printf)
	if err := updateSpawnActivity(ctx, cfg, m.ChatID, job.Activity); err != nil {
		log.Printf("spawn activity %s: %v", m.ChatID, err)
	}
	_, _, err := appendRoutedEvent(cfg, inbox.Event{
		Kind:              "spawned",
		ChatID:            m.ChatID,
		App:               m.App,
		Repo:              m.Repo,
		Status:            string(m.Status),
		Summary:           fmt.Sprintf("Builder tab opened (%s). Prompt: %s", m.Agent, truncate(job.Prompt, 160)),
		RunDir:            m.Location(),
		RexWindow:         m.RexWindowLabel,
		RequestedAgent:    m.RequestedAgent,
		RequestedModel:    m.RequestedModel,
		OverriddenByAgent: m.OverriddenByAgent,
		OverrideReason:    m.OverrideReason,
	})
	if err != nil {
		return err
	}
	fmt.Printf("spawned %s: window=%s block=%s dir=%s\n", m.ChatID, m.RexWindowID, m.RexBlockID, m.Location())
	// Look at the new pane once it has drawn: a builder waiting at a prompt (folder trust, login) never starts.
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(8 * time.Second):
	}
	if err := fileBuilder(ctx, cfg, filingPath); err != nil {
		log.Printf("workspace filing pending for %s: %v", m.ChatID, err)
	}
	if saved, err := state.Load(m.Dir); err == nil {
		if reason, _ := checkBuilder(ctx, cfg, rc, saved, time.Now()); reason != "" {
			fmt.Printf("WARNING: %s is not working: %s\n", m.ChatID, reason)
		}
	}
	return nil
}

func cmdReport(ctx context.Context, cfg config.Config, args []string) error {
	return receiveReport(ctx, cfg, args, "")
}
func receiveReport(ctx context.Context, cfg config.Config, args []string, remoteBlock string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	chatID := fs.String("chat", "", "feedback chat ID")
	to := fs.String("to", "", "optional destination inbox override: auto (default) | orchestrator | main")
	statusStr := fs.String("status", "done", "status: active | blocked | done | failed")
	stage := fs.String("stage", "", "optional short working stage (<=80 chars) for active updates")
	summary := fs.String("summary", "", "concise update for coordinator or orchestrator")
	pr := fs.String("pr", "", "optional PR URL or commit reference")
	var media mediaFlags
	fs.Var(&media, "media", "after-state verification screenshot or video: <path>[::<caption>]; repeatable")
	mediaKind := fs.String("kind", "", "optional media kind override: image | video | contact_sheet")
	category := fs.String("category", "", "optional changelog category: feature | fix | design | perf | ops")
	changelogTitle := fs.String("changelog-title", "", "optional curated changelog headline")
	changelogSummary := fs.String("changelog-summary", "", "optional curated changelog summary")
	area := fs.String("area", "", "optional Feature Area tag (e.g. Alerts, Workspaces, PR Diff)")
	grade := fs.String("grade", "", "optional verification grade: verified | partial | unverified")
	platform := fs.String("platform", "", "optional verified platform (e.g. iOS, macOS, Worker)")
	agentOverride := fs.String("agent", "", "optional builder agent override (defaults to run.json agent)")
	modelOverride := fs.String("model", "", "optional builder model override (defaults to run.json model)")
	noFixReason := fs.String("no-fix-reason", "", "with --status done on a bug chat: why there is no fix commit (else a commit that says `Refs owner/repo#N` and changes a test is required)")
	_ = fs.Parse(args)

	if *chatID == "" || strings.TrimSpace(*summary) == "" {
		return errors.New("--chat and --summary are required")
	}
	m, err := reportRun(cfg.RunsDir, *chatID)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if m.Status == state.StatusRelinquished {
		return state.ErrRelinquished
	}
	// A run can retain its worker flag after the host becomes a controller.
	// Forward only when this runner still has a worker placement.
	if remoteBlock != "" {
		if !runID.MatchString(*chatID) || len(media) > 0 || strings.EqualFold(strings.TrimSpace(*to), "main") {
			return errors.New("invalid remote builder report")
		}
		m, err = state.Load(filepath.Join(cfg.RunsDir, *chatID))
		if err != nil || m.Host == "" || m.RexBlockID != remoteBlock || m.Status == state.StatusReaped || m.Status == state.StatusRelinquished {
			return errors.New("no corresponding remote builder")
		}
	} else if p, placementErr := readPlacement(cfg); m.Worker && placementErr != nil {
		return placementErr
	} else if p.Worker != nil {
		if !m.Worker {
			return errors.New("worker reports require the exact run ID")
		}
		if m.Status == state.StatusReaped || m.ChatID != *chatID {
			return errors.New("no matching live worker run")
		}
		switch state.RunStatus(*statusStr) {
		case state.StatusActive, state.StatusBlocked, state.StatusDone, state.StatusFailed:
		default:
			return errors.New("unsupported worker status")
		}
		if len(media) > 0 {
			return errors.New("remote reports cannot reference controller-local media")
		}
		return forwardReport(ctx, *p.Worker, m, args, *statusStr, *summary, *stage, *pr)
	}
	if *statusStr == string(state.StatusDone) {
		if err := requireFix(cfg, *chatID, *noFixReason); err != nil {
			return fmt.Errorf("report --status done refused: %w", err)
		}
	}
	dest := strings.ToLower(strings.TrimSpace(*to))
	switch dest {
	case "", "auto", "main", "orchestrator":
	default:
		return fmt.Errorf("unsupported --to %q (expected auto, orchestrator, or main)", *to)
	}
	if dest == "orchestrator" && !cfg.OrchestratorEnabled {
		return errors.New("orchestrator mode is not enabled (set \"orchestrator_enabled\": true in config.json or FEEDBACK_ORCHESTRATOR_ENABLED=1)")
	}

	isOrchToMain := dest == "main"
	kind := "builder_update"
	if isOrchToMain {
		kind = "orchestrator_report"
	} else if *statusStr == string(state.StatusBlocked) {
		kind = "builder_blocked"
	}

	// Builder reports update their own run.json; orchestrator handbacks (--to main) leave builder manifests intact.
	var pendingReport *state.RunManifest
	if err == nil && !isOrchToMain {
		m.Status = state.RunStatus(*statusStr)
		m.Summary = *summary
		if *pr != "" {
			m.PR = *pr
		}
		switch m.Status {
		case state.StatusDone:
			m.StuckReason = ""
			m.Stage = ActivityQueuedForVerification
		case state.StatusBlocked, state.StatusFailed:
			m.StuckReason = ""
			if cfg.OrchestratorEnabled {
				m.Stage = ActivityQueuedForOrchestrator
			} else {
				m.Stage = ActivityQueuedForCoordinator
			}
		case state.StatusActive:
			m.StuckReason = ""
			if norm := normalizeActivity(*stage); norm != "" {
				m.Stage = norm
			}
		}
		m.ReportedPID = 0
		if m.Status == state.StatusDone && m.Host == "" {
			m.ReportedPID = reportingPID(ctx, rex.NewClient(cfg.RexBinary), m)
		}
		m.ReportPending = m.IsTerminal()
		if saveErr := state.Save(m); saveErr != nil {
			return saveErr
		}
		if m.ReportPending {
			saved, loadErr := state.Load(m.Dir)
			if loadErr != nil {
				return loadErr
			}
			m.UpdatedAt = saved.UpdatedAt
			if m != saved {
				return errors.New("run changed before sending report")
			}
			pendingReport = &saved
		}
	}

	evApp := m.App
	evRepo := m.Repo
	evPR := strings.TrimSpace(*pr)
	if evPR == "" {
		evPR = m.PR
	}
	if evApp == "" || evRepo == "" {
		lookupID := baseFeedbackChatID(*chatID)
		if lookupID == "" {
			lookupID = *chatID
		}
		if rec, recErr := state.LoadChat(cfg.StateDir, lookupID); recErr == nil {
			if evApp == "" {
				evApp = rec.App
			}
			if evRepo == "" {
				evRepo = rec.Repo
			}
		}
	}

	builderAgent := strings.TrimSpace(*agentOverride)
	if builderAgent == "" {
		builderAgent = strings.TrimSpace(m.Agent)
	}
	builderModel := strings.TrimSpace(*modelOverride)
	if builderModel == "" {
		builderModel = strings.TrimSpace(m.Model)
	}

	var attachmentsNote string
	hasChangelogInput := len(media) > 0 ||
		strings.TrimSpace(*category) != "" ||
		strings.TrimSpace(*changelogTitle) != "" ||
		strings.TrimSpace(*changelogSummary) != "" ||
		strings.TrimSpace(*area) != "" ||
		strings.TrimSpace(*grade) != "" ||
		strings.TrimSpace(*platform) != ""

	targetChatID := strings.TrimSpace(*chatID)
	// Keep delivering the handback even when the run ID cannot be used in a changelog link.
	if hasChangelogInput && baseFeedbackChatID(targetChatID) != "" && !changelogChatIDRe.MatchString(targetChatID) {
		attachmentsNote = "changelog skipped: invalid run ID"
		log.Printf("report changelog: invalid run ID %q", targetChatID)
	}
	if hasChangelogInput && cfg.WorkerURL != "" && cfg.RunnerToken != "" && changelogChatIDRe.MatchString(targetChatID) {
		wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
		uploaded, upErr := uploadChangelogMediaSpecs(ctx, wc, targetChatID, "after", *mediaKind, media)
		if upErr != nil {
			log.Printf("report changelog media %s: %v", targetChatID, upErr)
			attachmentsNote = "visual proof upload failed"
		}
		entry := worker.ChangelogEntryPayload{
			ChatID:       targetChatID,
			Headline:     normalizeTitle(*changelogTitle, 180),
			Summary:      strings.TrimSpace(*changelogSummary),
			Category:     strings.TrimSpace(*category),
			Area:         normalizeTitle(*area, 40),
			VerifiedSHA:  extractCommitSHA(evPR),
			Platform:     strings.TrimSpace(*platform),
			Grade:        strings.TrimSpace(*grade),
			BuilderAgent: builderAgent,
			BuilderModel: builderModel,
		}
		if !feedbackChatIDRe.MatchString(targetChatID) && entry.VerifiedSHA != "" {
			entry.SourceRepo = repoFromCommitRef(evPR, evRepo)
		}
		if entryErr := wc.UpsertChangelogEntry(ctx, entry); entryErr != nil {
			log.Printf("report changelog entry %s: %v", targetChatID, entryErr)
			attachmentsNote = "changelog update failed"
		} else if upErr != nil {
			attachmentsNote += " -> " + changelogEntryURL(cfg, targetChatID)
		} else {
			link := changelogEntryURL(cfg, targetChatID)
			if len(uploaded) > 0 {
				attachmentsNote = fmt.Sprintf("%d visual proof item(s) uploaded -> %s", len(uploaded), link)
			} else {
				attachmentsNote = fmt.Sprintf("changelog updated -> %s", link)
			}
		}
	}

	target := inbox.Route(cfg.OrchestratorEnabled, kind)
	if dest == "main" {
		target = inbox.TargetMain
	} else if dest == "orchestrator" {
		target = inbox.TargetOrchestrator
	}
	ev, err := inbox.ForTarget(cfg.StateDir, target).Append(inbox.Event{
		Kind:        kind,
		ChatID:      *chatID,
		App:         evApp,
		Repo:        evRepo,
		Status:      *statusStr,
		Summary:     *summary,
		PR:          evPR,
		RunDir:      m.Location(),
		RexWindow:   m.RexWindowLabel,
		Attachments: attachmentsNote,
	})
	if err != nil {
		return err
	}
	if pendingReport != nil {
		m.ReportPending = false
		if err := state.SaveIfUnchanged(*pendingReport, m); err != nil {
			return err
		}
	}
	if isOrchToMain {
		switch state.RunStatus(*statusStr) {
		case state.StatusDone, state.StatusBlocked, state.StatusFailed:
			if _, actErr := setChatActivity(ctx, cfg, *chatID, true, ActivityQueuedForCoordinator); actErr != nil {
				log.Printf("report activity %s: %v", *chatID, actErr)
			}
		case state.StatusActive:
			if norm := normalizeActivity(*stage); norm != "" {
				if _, actErr := setChatActivity(ctx, cfg, *chatID, true, norm, onlyIfWorking()); actErr != nil {
					log.Printf("report activity %s: %v", *chatID, actErr)
				}
			}
		}
	} else if actErr := updateReportActivity(ctx, cfg, *chatID, *statusStr, *stage); actErr != nil {
		log.Printf("report activity %s: %v", *chatID, actErr)
	}
	if pendingReport != nil && m.Status == state.StatusDone && m.Host == "" {
		if saved, err := state.Load(m.Dir); err == nil && saved.Status == state.StatusDone && !saved.ReportPending {
			windowCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			note, err := closeReportedWindow(windowCtx, cfg, reportedWindowOptions(cfg, rex.NewClient(cfg.RexBinary)), saved)
			cancel()
			if err != nil {
				log.Printf("report %s: window held: %v", saved.ChatID, err)
			} else {
				log.Printf("report %s: %s", saved.ChatID, note)
			}
		}
	}
	if target == inbox.TargetOrchestrator {
		fmt.Printf("queued %s (%s) for orchestrator\n", ev.ID, ev.Kind)
	} else {
		fmt.Printf("queued %s (%s) for main coordinator\n", ev.ID, ev.Kind)
	}
	return nil
}

var errCoordinatorDialog = errors.New("coordinator pane shows a dialog or menu")

var (
	alertMu   sync.Mutex
	alertedAt = make(map[string]time.Time)
)

// alertBlockedDrain tells the person at the Mac that an inbox is held, at most once every 10 minutes:
// `FEEDBACK_ALERT_CMD <message>` when set, else a macOS notification.
func alertBlockedDrain(role string, pending int, reason string) {
	alertMu.Lock()
	defer alertMu.Unlock()
	if role == "" {
		role = "coordinator"
	}
	if time.Since(alertedAt[role]) < 10*time.Minute {
		return
	}
	alertedAt[role] = time.Now()
	sendDrainAlert(fmt.Sprintf("Feedback %s has %d inbox event(s) waiting. %s", role, pending, reason))
}

var sendDrainAlert = func(msg string) {
	log.Printf("ALERT: %s", msg)
	var cmd *exec.Cmd
	if custom := strings.TrimSpace(os.Getenv("FEEDBACK_ALERT_CMD")); custom != "" {
		cmd = exec.Command(custom, msg)
	} else {
		cmd = exec.Command("osascript", "-e", fmt.Sprintf("display notification %q with title %q", msg, "feedbackkit-runner"))
	}
	if err := cmd.Start(); err != nil {
		log.Printf("alert command failed: %v", err)
		return
	}
	go func() { _ = cmd.Wait() }()
}

func drainInbox(ctx context.Context, cfg config.Config, rc *rex.Client) (int, error) {
	return drainInboxForTarget(ctx, cfg, rc, mainTabSpec(cfg))
}

func drainOrchestratorInbox(ctx context.Context, cfg config.Config, rc *rex.Client) (int, error) {
	return drainInboxForTarget(ctx, cfg, rc, orchestratorTabSpec(cfg))
}

func drainInboxForTarget(ctx context.Context, cfg config.Config, rc *rex.Client, spec persistentTabSpec) (int, error) {
	q := inbox.ForTarget(cfg.StateDir, spec.Target)
	// One delivery per tab at a time, across the daemon and `drain`: the queue is read under the lock, so a
	// batch another process just delivered and acked is not read stale and typed again.
	unlock, ok, err := lockDelivery(q)
	if err != nil || !ok {
		return 0, err
	}
	defer unlock()
	events, nextLine, err := q.Pending()
	if err != nil || len(events) == 0 {
		return 0, err
	}
	tab, err := ensurePersistentTab(ctx, cfg, rc, spec)
	if err != nil {
		return 0, err
	}
	if tab.BlockID == "" {
		return 0, fmt.Errorf("%s Rex block ID is empty", spec.Role)
	}
	// A dialog or menu in the pane would swallow the text, so nothing is sent or acked while one is open.
	screen, downReason, err := capturePersistentTab(ctx, rc, cfg.StateDir, spec, tab)
	if err != nil {
		return 0, fmt.Errorf("read %s pane before drain: %w", spec.Role, err)
	}
	if marker := rex.DialogMarker(screen); marker != "" {
		alertBlockedDrain(spec.Role, len(events), fmt.Sprintf("Dismiss the dialog (%q) in the Rex pane to resume delivery.", marker))
		return 0, fmt.Errorf("%w (%s: %q on screen); %d event(s) kept", errCoordinatorDialog, spec.Role, marker, len(events))
	}
	// Only a live agent gets the batch, and it is acked only once the agent took it (delivery.go).
	n, err := deliverBatch(ctx, rc, spec, tab, q, events, nextLine, downReason)
	if n > 0 {
		updateDrainedChatActivitiesForTarget(ctx, cfg, spec.Target, events[:min(n, len(events))])
	}
	return n, err
}

func cmdDrain(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("drain", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "print formatted batch without sending to Rex")
	targetFlag := fs.String("target", "auto", "inbox target: auto | main | orchestrator | all")
	_ = fs.Parse(args)

	var specs []persistentTabSpec
	switch strings.ToLower(strings.TrimSpace(*targetFlag)) {
	case "", "auto":
		specs = append(specs, mainTabSpec(cfg))
		if cfg.OrchestratorEnabled {
			specs = append(specs, orchestratorTabSpec(cfg))
		}
	case "main":
		specs = append(specs, mainTabSpec(cfg))
	case "orchestrator":
		specs = append(specs, orchestratorTabSpec(cfg))
	case "all":
		specs = append(specs, mainTabSpec(cfg), orchestratorTabSpec(cfg))
	default:
		return fmt.Errorf("unsupported --target %q (expected auto, main, orchestrator, or all)", *targetFlag)
	}

	if *dryRun {
		printed := false
		for _, spec := range specs {
			events, _, err := inbox.ForTarget(cfg.StateDir, spec.Target).Pending()
			if err != nil {
				return err
			}
			if len(events) == 0 {
				continue
			}
			fmt.Println(inbox.FormatBatchFor(spec.Target, events))
			printed = true
		}
		if !printed {
			fmt.Println("inbox empty")
		}
		return nil
	}
	rc := rex.NewClient(cfg.RexBinary)
	for _, spec := range specs {
		n, err := drainInboxForTarget(ctx, cfg, rc, spec)
		if err != nil {
			return err
		}
		fmt.Printf("drained %d event(s) to %s\n", n, spec.WindowLabel)
	}
	return nil
}

func cmdReap(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("reap", flag.ExitOnError)
	ttl := fs.Duration("ttl", 24*time.Hour, "idle duration before reaping finished runs")
	dryRun := fs.Bool("dry-run", false, "report decisions, paths to remove, and bytes freed without modifying anything")
	includeActive := fs.Bool("include-active", false, "also consider active runs idle past the TTL")
	stopHeld := fs.Bool("stop-held", false, "allow closing windows and stopping processes holding eligible folders")
	limit := fs.Int("limit", 0, "maximum eligible runs to evaluate in this sweep (0 = unlimited)")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		return errors.New("reap takes no positional arguments; use --flag=false to disable a flag")
	}

	if !*dryRun {
		reconcilePending(ctx, cfg, log.Printf)
	}
	rc := rex.NewClient(cfg.RexBinary)
	decisions, err := sweepRuns(ctx, cfg, reaper.Options{
		Remote:        remoteReaper(cfg),
		RunsDir:       cfg.RunsDir,
		TTL:           *ttl,
		DryRun:        *dryRun,
		IncludeActive: *includeActive,
		StopHeld:      *stopHeld,
		MaxRuns:       *limit,
		CloseWindow:   rc.CloseWindow,
	}, new(string))
	if err != nil {
		return err
	}
	var totalBytes int64
	reapedRuns := 0
	for _, d := range decisions {
		action := d.Action
		if *dryRun && action == "window" {
			action = "would-close"
		}
		if *dryRun && (action == "reaped" || action == "wiped") {
			action = "would-remove"
			if len(d.RemovedPaths) == 0 {
				action = "empty"
			}
		}
		id := d.ChatID
		if d.CheckoutHost != "" {
			id = d.CheckoutHost + ":" + d.RunID
		}
		fmt.Printf("%-14s %-8s %s\n", id, action, d.Reason)
		if (d.Action == "reaped" || d.Action == "wiped") && action != "empty" {
			totalBytes += d.BytesFreed
			reapedRuns++
		}
		if !*dryRun && d.Action == "kept" {
			_, _, _ = appendRoutedEvent(cfg, inbox.Event{
				Kind:    "reap_notice",
				ChatID:  d.ChatID,
				Status:  "kept",
				Summary: "Reaper kept run folder: " + d.Reason,
			})
		}
	}
	if len(decisions) == 0 {
		fmt.Println("reap: no runs to evaluate")
		return nil
	}
	if *dryRun {
		fmt.Printf("dry-run total: would free %s (%d bytes) across %d run(s)\n", reaper.FormatBytes(totalBytes), totalBytes, reapedRuns)
	} else {
		fmt.Printf("reap total: freed %s (%d bytes) across %d run(s)\n", reaper.FormatBytes(totalBytes), totalBytes, reapedRuns)
	}
	return nil
}

// handleClaimedWork records a newly claimed chat or user reply, sets its live Worker
// activity to "Queued for coordinator" until inbox drain delivers it, appends the inbox
// event, and acknowledges delivery to the Worker.
func handleClaimedWork(ctx context.Context, cfg config.Config, wc *worker.Client, item worker.WorkItem, claimed *worker.ClaimResponse) error {
	kind := "new_chat"
	act := ActivityQueuedForCoordinator
	reqAgent := strings.ToLower(strings.TrimSpace(claimed.PreferredAgent))
	if reqAgent == "" {
		reqAgent = strings.ToLower(strings.TrimSpace(item.PreferredAgent))
	}
	reqModel := strings.TrimSpace(claimed.PreferredModel)
	if reqModel == "" {
		reqModel = strings.TrimSpace(item.PreferredModel)
	}
	userMsg := state.UserMessage{ID: item.Message, Text: claimed.Text, At: sentAt(item)}
	queued := false
	if err := state.WithChatLock(cfg.StateDir, claimed.Chat, func() error {
		rec, loadErr := state.LoadChat(cfg.StateDir, claimed.Chat)
		if loadErr == nil {
			kind = "user_reply"
			if queued = rec.IsQueued(item.Message); queued {
				return nil
			}
		} else {
			rec = state.ChatRecord{
				ChatID: claimed.Chat,
				App:    claimed.App,
				Login:  claimed.Login,
				Repo:   claimed.Repo,
				Role:   claimed.Role,
				Title:  claimed.Title,
			}
		}
		if reqAgent != "" || reqModel != "" {
			rec.PreferredAgent = reqAgent
			rec.PreferredModel = reqModel
		}
		// The sender wrote: a question the agent had open is answered.
		rec.Asks = false
		// Kept before anything goes over the network: the claim is the one time the Worker hands the text over.
		rec.PutUserMessage(userMsg)
		if err := state.SaveChat(cfg.StateDir, rec); err != nil {
			log.Printf("keep message %s in chat record %s: %v", userMsg.ID, claimed.Chat, err)
		}
		msgs := make([]worker.AgentMessage, 0, len(rec.Messages))
		for _, m := range rec.Messages {
			msgs = append(msgs, worker.AgentMessage{ID: m.ID, Text: m.Text, At: m.At})
		}
		if err := wc.PostAgent(ctx, worker.AgentSidePayload{
			App:       claimed.App,
			Login:     claimed.Login,
			Chat:      claimed.Chat,
			Messages:  msgs,
			IsWorking: true,
			Activity:  &act,
			Shipped:   rec.Shipped,
		}); err == nil {
			rec.Working = true
			rec.Activity = act
		} else {
			log.Printf("claim activity %s: %v", claimed.Chat, err)
		}
		return state.SaveChat(cfg.StateDir, rec)
	}); err != nil {
		// The message still has to reach the coordinator: the Worker offers it again only if no result is sent.
		log.Printf("chat record %s: %v", claimed.Chat, err)
	}
	if queued {
		// Offered again after its lease (a claim's or a result's answer was lost): queued once, its result sent again.
		log.Printf("message %s of chat %s is queued already; sending its result again", item.Message, claimed.Chat)
		_ = wc.Result(ctx, item, "delivered", "queued for coordinator")
		return nil
	}
	// Attachments too are handed over only now: saved, or never seen.
	userMsg.Attachments = claimedAttachments(ctx, cfg.RunsDir, wc, item, claimed)
	if userMsg.Attachments != "" {
		if err := keepAttachments(cfg.StateDir, claimed.Chat, userMsg); err != nil {
			log.Printf("keep attachments of %s in chat record %s: %v", userMsg.ID, claimed.Chat, err)
		}
	}
	issueNote := ""
	if issuesOn(cfg) {
		if kind == "new_chat" {
			issueNote = triageAtClaim(ctx, cfg, wc, claimed)
		} else if n, ok := notIssue(claimed.Text); ok {
			issueNote = unlinkAtReply(ctx, cfg, wc, claimed.Chat, n)
		}
	}
	excerpt, full := messageForEvent(media.Folder(cfg.RunsDir, claimed.Chat), item.Message, claimed.Text)
	if _, _, err := appendRoutedEvent(cfg, inbox.Event{
		Kind:           kind,
		ChatID:         claimed.Chat,
		App:            claimed.App,
		Repo:           claimed.Repo,
		RequestedAgent: reqAgent,
		RequestedModel: reqModel,
		Summary: fmt.Sprintf(
			"%s (%s): %s | Reply via: feedbackkit-runner reply --chat %s --title \"...\" --text \"...\" (the first --title names the chat once; add --ask when the reply asks them a question)%s",
			claimed.Login, claimed.Role, excerpt, claimed.Chat, issueNote,
		),
		Attachments:  userMsg.Attachments,
		Message:      full.Text,
		MessageFile:  full.File,
		MessageChars: full.Chars,
	}); err != nil {
		return err
	}
	if err := state.WithChatLock(cfg.StateDir, claimed.Chat, func() error {
		rec, err := state.LoadChat(cfg.StateDir, claimed.Chat)
		if err != nil {
			return err
		}
		rec.MarkQueued(item.Message)
		return state.SaveChat(cfg.StateDir, rec)
	}); err != nil {
		log.Printf("note message %s of chat %s as queued: %v", item.Message, claimed.Chat, err)
	}
	_ = wc.Result(ctx, item, "delivered", "queued for coordinator")
	return nil
}

func startInboxDrains(ctx context.Context, main, orchestrator func()) func() {
	var drains sync.WaitGroup
	drains.Go(func() { runInboxDrain(ctx, main) })
	drains.Go(func() { runInboxDrain(ctx, orchestrator) })
	return drains.Wait
}

// Each tab owns one ticker. A slow delivery can drop ticks for that tab
// without delaying the other inbox or starting overlapping deliveries.
func runInboxDrain(ctx context.Context, drain func()) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			drain()
		}
	}
}

func cmdServe(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	claimApps := fs.String("claim-apps", "", "comma-separated apps opted into Rex claiming (empty = observe only, Orca untouched)")
	reapEvery := fs.Duration("reap-every", 10*time.Minute, "periodic deterministic reaper interval")
	reapTTL := fs.Duration("reap-ttl", 24*time.Hour, "idle TTL before reaping")
	reapMaxPerTick := fs.Int("reap-max-per-tick", 8, "maximum eligible runs reaped per serve tick")
	pool := fs.Int("mac-pool-size", lanes.DefaultMacPoolSize, "Mac runner count when the repository runner list is unavailable")
	poolRepos := fs.String("mac-pool-repos", defaultMacPoolRepos, "comma-separated repositories sharing the xcode-27 pool")
	guardFlag := fs.String("mac-guard-repos", "", "comma-separated owner/repo list for queued Mac dispatch cancellation (default off)")
	stallAfter := fs.Duration("builder-stall-after", defaultBuilderStallAfter, "time without pane changes or transcript growth before reporting a stalled builder")
	_ = fs.Parse(args)
	budget, err := parseMacPool(*pool, *poolRepos)
	if err != nil {
		return err
	}
	guardRepos, err := macGuardRepos(*guardFlag)
	if err != nil {
		return err
	}
	if *stallAfter <= 0 {
		return errors.New("--builder-stall-after must be positive")
	}

	baseCfg := cfg
	baseCfg.BuilderStallAfter = *stallAfter
	baseClaimApps := config.ParseAppList(*claimApps)
	reloadCfg := func() config.Config {
		c := config.ApplyRuntimeOverrides(baseCfg)
		c.ClaimApps = config.LoadRuntimeClaimApps(c.StateDir, baseClaimApps)
		return c
	}

	var (
		cfgMu   sync.RWMutex
		liveCfg = reloadCfg()
	)
	getCfg := func() config.Config {
		cfgMu.RLock()
		defer cfgMu.RUnlock()
		return liveCfg
	}
	refreshCfg := func() config.Config {
		next := reloadCfg()
		cfgMu.Lock()
		liveCfg = next
		cfgMu.Unlock()
		return next
	}

	rc := rex.NewClient(liveCfg.RexBinary)
	coord, err := ensureCoordinator(ctx, liveCfg, rc)
	if err != nil {
		return fmt.Errorf("boot coordinator: %w", err)
	}
	var orch rex.CreatedWindow
	if liveCfg.OrchestratorEnabled {
		orch, err = ensureOrchestrator(ctx, liveCfg, rc)
		if err != nil {
			return fmt.Errorf("boot orchestrator: %w", err)
		}
	}
	log.Printf("serve started: session=%s coord_block=%s orch_enabled=%v orch_block=%s claim_apps=%v",
		coord.SessionID, coord.BlockID, liveCfg.OrchestratorEnabled, orNone(orch.BlockID), liveCfg.ClaimApps)

	var (
		mu          sync.Mutex
		mainDrainMu sync.Mutex
		orchDrainMu sync.Mutex
		coordState  = "idle"
		orchState   = "idle"
		activeOrch  = orch
	)
	bTracker := newBuilderTracker()

	// The states above are for the dashboard, and a change to rest triggers a drain at once. They never hold a drain
	// back: the stream can miss an event, so a drain asks the tab itself whether the agent is at rest (deliverBatch).
	tryDrainMain := func() {
		if !mainDrainMu.TryLock() {
			return // a drain is under way; the ticker comes back
		}
		defer mainDrainMu.Unlock()
		cur := getCfg()
		if n, err := drainInbox(ctx, cur, rc); err != nil {
			log.Printf("main drain error: %v", err)
		} else if n > 0 {
			log.Printf("drained %d event(s) to %s", n, cur.CoordWindow)
		}
	}

	tryDrainOrch := func() {
		cur := getCfg()
		if !cur.OrchestratorEnabled {
			return
		}
		if !orchDrainMu.TryLock() {
			return
		}
		defer orchDrainMu.Unlock()
		if n, err := drainOrchestratorInbox(ctx, cur, rc); err != nil {
			log.Printf("orchestrator drain error: %v", err)
		} else if n > 0 {
			log.Printf("drained %d event(s) to %s", n, orchestratorTabSpec(cur).WindowLabel)
		}
	}

	// Stream Rex OSC 7501 events for the shared feedback-loop session so each persistent tab
	// drains independently only when idle/done, while builder stage updates propagate live.
	var (
		streamMu     sync.Mutex
		streamCancel context.CancelFunc
		activeCoord  = coord
	)
	startSessionStream := func(target rex.CreatedWindow) {
		streamMu.Lock()
		if streamCancel != nil {
			streamCancel()
		}
		activeCoord = target
		sctx, scancel := context.WithCancel(ctx)
		streamCancel = scancel
		streamMu.Unlock()

		go func(c rex.CreatedWindow) {
			for sctx.Err() == nil {
				err := rc.StreamProgramStatus(sctx, c.SessionID, func(ev rex.ProgramStatusEvent) {
					if ev.BlockID == c.BlockID {
						next, ok := agentStateOf(ev)
						if !ok {
							return
						}
						mu.Lock()
						coordState = next
						mu.Unlock()
						log.Printf("coordinator status: state=%s kind=%s", next, ev.Kind)
						if readyForInbox(next) {
							go tryDrainMain() // a drain waits for the agent; the stream must not
						}
						return
					}
					mu.Lock()
					orchBlk := activeOrch.BlockID
					mu.Unlock()
					cur := getCfg()
					if cur.OrchestratorEnabled && orchBlk != "" && ev.BlockID == orchBlk {
						next, ok := agentStateOf(ev)
						if !ok {
							return
						}
						mu.Lock()
						orchState = next
						mu.Unlock()
						log.Printf("orchestrator status: state=%s kind=%s", next, ev.Kind)
						if readyForInbox(next) {
							go tryDrainOrch()
						}
						return
					}
					bTracker.HandleStatusEvent(sctx, cur, ev)
				})
				if sctx.Err() != nil {
					return
				}
				log.Printf("rex events stream ended (%v); reconnecting in 3s", err)
				select {
				case <-sctx.Done():
					return
				case <-time.After(3 * time.Second):
				}
			}
		}(target)
	}
	startSessionStream(coord)
	defer func() {
		streamMu.Lock()
		if streamCancel != nil {
			streamCancel()
		}
		streamMu.Unlock()
	}()
	watchdog := newCoordWatchdog()
	orchWatchdog := newCoordWatchdog()
	var orchAddress orchestratorAddressSync

	// Worker wake-up loop (hot-reloads config.json claim_apps so switching apps needs no restart).
	if liveCfg.WorkerURL != "" && liveCfg.RunnerToken != "" {
		wc := worker.NewClient(liveCfg.WorkerURL, liveCfg.RunnerToken)
		go func() {
			var seq *int
			for ctx.Err() == nil {
				cur := getCfg()
				activeApps := config.LoadRuntimeClaimApps(cur.StateDir, baseClaimApps)
				if len(activeApps) == 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(10 * time.Second):
						continue
					}
				}
				nextSeq, supported, err := wc.Wait(ctx, seq, 25*time.Second)
				if err != nil {
					log.Printf("worker wait error: %v", err)
					time.Sleep(5 * time.Second)
					continue
				}
				if supported {
					seq = &nextSeq
				}
				work, err := wc.Poll(ctx, true, "")
				if err != nil {
					log.Printf("worker poll error: %v", err)
					continue
				}
				handlePolledWork(ctx, cur, wc, activeApps, work, tryDrainMain)
				if !supported {
					time.Sleep(15 * time.Second)
				}
			}
		}()
	}

	// Even the first dashboard publication can stall. Start both drains
	// independently of status publication and builder checks.
	waitForDrains := startInboxDrains(ctx, tryDrainMain, tryDrainOrch)

	statusTicker := time.NewTicker(15 * time.Second)
	defer statusTicker.Stop()
	builderTicker := time.NewTicker(30 * time.Second)
	defer builderTicker.Stop()
	reapTicker := time.NewTicker(*reapEvery)
	defer reapTicker.Stop()
	syncReleasesTicker := time.NewTicker(10 * time.Minute)
	defer syncReleasesTicker.Stop()
	issueTicker := time.NewTicker(10 * time.Minute)
	defer issueTicker.Stop()
	var guardTick <-chan time.Time
	if len(guardRepos) != 0 {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		guardTick = ticker.C
	}
	var guardBusy sync.Mutex
	var guard guardSchedule
	var issueBusy sync.Mutex
	var syncReleasesBusy sync.Mutex
	var reapBusy, filingBusy sync.Mutex
	var reapCursor, cleanupCursor string

	if liveCfg.WorkerURL != "" && liveCfg.RunnerToken != "" {
		_ = pushLiveStatus(ctx, liveCfg, rc, "idle", "idle", true)
	}

	for {
		select {
		case <-ctx.Done():
			waitForDrains()
			log.Println("serve stopping cleanly")
			return nil
		case <-statusTicker.C:
			cur := refreshCfg()
			if cur.WorkerURL != "" && cur.RunnerToken != "" {
				mu.Lock()
				st := coordState
				ost := orchState
				mu.Unlock()
				if err := pushLiveStatus(ctx, cur, rc, st, ost, true); err != nil {
					log.Printf("push-status error: %v", err)
				}
			}
		case <-builderTicker.C:
			cur := refreshCfg()
			streamMu.Lock()
			curCoord := activeCoord
			streamMu.Unlock()
			if nextCoord, changed, err := watchdog.checkTab(ctx, cur, rc, mainTabSpec(cur), curCoord); err != nil {
				log.Printf("coordinator watchdog error: %v", err)
			} else if changed {
				mu.Lock()
				coordState = "idle"
				mu.Unlock()
				startSessionStream(nextCoord)
			}
			if cur.OrchestratorEnabled {
				mu.Lock()
				curOrch := activeOrch
				mu.Unlock()
				nextOrch, changed, err := orchWatchdog.checkTab(ctx, cur, rc, orchestratorTabSpec(cur), curOrch)
				if err != nil {
					log.Printf("orchestrator watchdog error: %v", err)
				} else if changed {
					mu.Lock()
					activeOrch = nextOrch
					orchState = "idle"
					mu.Unlock()
					tryDrainOrch()
				}
				if err == nil && len(cur.OrchestratorAddressCommand) > 0 && cur.OrchestratorAddressHost != "" {
					go func() {
						if err := orchAddress.sync(ctx, cur, rc, nextOrch); err != nil {
							log.Printf("orchestrator address sync: %v", err)
						}
					}()
				}
			}
			if filingBusy.TryLock() {
				go func() { defer filingBusy.Unlock(); retryFilings(ctx, cur) }()
			}
			checkBuilders(ctx, cur, rc)
		case <-guardTick:
			if guardBusy.TryLock() {
				go func(c config.Config) {
					defer guardBusy.Unlock()
					guard.run(ctx, c, rc, guardRepos, budget)
				}(getCfg())
			}
		case <-syncReleasesTicker.C:
			cur := getCfg()
			if cur.WorkerURL != "" && cur.RunnerToken != "" && syncReleasesBusy.TryLock() {
				go func(c config.Config) {
					defer syncReleasesBusy.Unlock()
					res, err := syncReleases(ctx, c, false, false)
					if err != nil {
						log.Printf("sync-releases error: %v", err)
					} else if res.Promoted > 0 {
						log.Printf("sync-releases promoted=%d checked=%d errors=%d", res.Promoted, res.Checked, res.Errors)
					}
				}(cur)
			}
		case <-issueTicker.C:
			// Pending triage, issues to close at their release tag, and the daily audit (README "Issues for bug chats").
			cur := getCfg()
			if issuesOn(cur) && issueBusy.TryLock() {
				go func(c config.Config) {
					defer issueBusy.Unlock()
					var wc *worker.Client
					if c.WorkerURL != "" && c.RunnerToken != "" {
						wc = worker.NewClient(c.WorkerURL, c.RunnerToken)
					}
					issueChores(ctx, c, wc)
				}(cur)
			}
		case <-reapTicker.C:
			// A sweep fetches from origin and waits for processes to stop, which can take
			// minutes; it runs beside the loop so inbox drains and builder checks continue.
			if !reapBusy.TryLock() {
				logReapPass(log.Printf, nil, nil, "previous pass still running")
				continue
			}
			go func(c config.Config) {
				defer reapBusy.Unlock()
				serveReapPass(ctx, c, reaper.Options{
					Remote:      remoteReaper(c),
					RunsDir:     c.RunsDir,
					TTL:         *reapTTL,
					MaxRuns:     *reapMaxPerTick,
					Cursor:      &reapCursor,
					CloseWindow: rc.CloseWindow,
				}, &cleanupCursor, log.Printf)
			}(getCfg())
		}
	}
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func truncate(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= max {
		return s
	}
	cut := max - 1
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut-- // never half a character
	}
	return s[:cut] + "…"
}

func normalizeTitle(s string, maxRunes int) string {
	normalized := strings.Join(strings.Fields(s), " ")
	if normalized == "" {
		return ""
	}
	runes := []rune(normalized)
	if len(runes) <= maxRunes {
		return normalized
	}
	return string(runes[:maxRunes-1]) + "…"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
