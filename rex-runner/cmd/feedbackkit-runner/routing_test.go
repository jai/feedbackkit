package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func fakeThreeLayerRexClient(t *testing.T, onSend func(blockID, prompt string)) *rex.Client {
	t.Helper()
	return &rex.Client{
		Bin: "rex",
		Exec: func(_ context.Context, stdin []byte, _ string, args ...string) ([]byte, error) {
			if len(args) == 0 {
				return nil, nil
			}
			if out, ok := fakeLiveAgentBlockCall(args); ok {
				return out, nil
			}
			switch args[0] {
			case "ls":
				return []byte(`{"sessions":[{"session_id":"session:1","label":"feedback-loop"}]}`), nil
			case "window":
				if len(args) > 1 && args[1] == "ls" {
					return []byte(`{"windows":[` +
						`{"window_id":"window:main","label":"coordinator","focused_block_id":"block:main"},` +
						`{"window_id":"window:orch","label":"orchestrator","focused_block_id":"block:orch"}` +
						`]}`), nil
				}
			case "capture":
				return []byte("ready\n> \n"), nil
			case "target-exec":
				var job inboxJob
				if err := json.Unmarshal(stdin, &job); err != nil {
					return nil, err
				}
				if onSend != nil {
					onSend(job.BlockID, job.Text)
				}
				return []byte(`{"status":"submitted"}`), nil
			}
			return nil, nil
		},
	}
}

func TestThreeLayerRoutingIsolationAndLifecycle(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	cfg.OrchestratorEnabled = true
	cfg.OrchestratorWindow = "orchestrator"
	cfg.OrchestratorDir = filepath.Join(filepath.Dir(cfg.CoordDir), "orch")
	cfg.OrchestratorAgent = "agy"
	cfg.OrchestratorModel = config.DefaultOrchestratorModel

	ctx := context.Background()
	chatID := "fb_0123456789abcdef"
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)

	type sentMsg struct {
		blockID string
		prompt  string
	}
	var sent []sentMsg
	rc := fakeThreeLayerRexClient(t, func(blockID, prompt string) {
		sent = append(sent, sentMsg{blockID: blockID, prompt: prompt})
	})

	// 1. Incoming user message routes ONLY to Tab 1 (main) inbox.
	item := worker.WorkItem{Chat: chatID, Message: "m1", App: "demo-app", Login: "octocat", Repo: "owner/repo", Role: "owner", First: true}
	claimed := &worker.ClaimResponse{Chat: chatID, App: "demo-app", Login: "octocat", Repo: "owner/repo", Role: "owner", Text: "Add dark mode"}
	if err := handleClaimedWork(ctx, cfg, wc, item, claimed); err != nil {
		t.Fatalf("handleClaimedWork: %v", err)
	}
	assertLastActivity(t, posts, mu, 1, true, ActivityQueuedForCoordinator)
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending(); len(evs) != 1 || evs[0].Kind != "new_chat" {
		t.Fatalf("expected [new_chat] on main inbox, got %+v", evs)
	}
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Pending(); len(evs) != 0 {
		t.Fatalf("expected 0 events on orchestrator inbox, got %+v", evs)
	}

	// 2. Drain Tab 1 delivers [new_chat] to block:main.
	if n, err := drainInbox(ctx, cfg, rc); err != nil || n != 1 {
		t.Fatalf("drainInbox(main): n=%d err=%v", n, err)
	}
	assertLastActivity(t, posts, mu, 2, true, ActivityCoordinatorReviewing)
	if len(sent) != 1 || sent[0].blockID != "block:main" || !strings.Contains(sent[0].prompt, "[new_chat]") {
		t.Fatalf("unexpected Tab 1 delivery: %+v", sent)
	}

	// 3. Tab 1 delegates to Tab 2 Orchestrator via `delegate`.
	if err := cmdDelegate(ctx, cfg, []string{"--chat", chatID, "--brief", "Implement dark mode and verify CI"}); err != nil {
		t.Fatalf("cmdDelegate: %v", err)
	}
	assertLastActivity(t, posts, mu, 3, true, ActivityQueuedForOrchestrator)
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending(); len(evs) != 0 {
		t.Fatalf("Tab 1 must NOT receive [main_brief], got %+v", evs)
	}
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Pending(); len(evs) != 1 || evs[0].Kind != "main_brief" || evs[0].App != "demo-app" || evs[0].Repo != "owner/repo" {
		t.Fatalf("expected enriched [main_brief] on orchestrator inbox, got %+v", evs)
	}

	// 4. Drain Tab 2 delivers [main_brief] to block:orch -> "Orchestrator reviewing".
	if n, err := drainOrchestratorInbox(ctx, cfg, rc); err != nil || n != 1 {
		t.Fatalf("drainOrchestratorInbox(main_brief): n=%d err=%v", n, err)
	}
	assertLastActivity(t, posts, mu, 4, true, ActivityOrchestratorReviewing)
	if len(sent) != 2 || sent[1].blockID != "block:orch" || !strings.Contains(sent[1].prompt, "[feedbackkit-runner orchestrator inbox: 1 event(s)]") {
		t.Fatalf("unexpected Tab 2 delivery: %+v", sent[1])
	}

	// 5. Builder spawns & reports progress/blocked/done: ALL go strictly to Tab 2, ZERO to Tab 1.
	runDir := filepath.Join(cfg.RunsDir, chatID)
	m := state.RunManifest{
		ChatID: chatID, App: "demo-app", Repo: "owner/repo",
		Dir: runDir, Agent: "agy", Model: "gemini-4-neon-high",
		RexSessionID: "session:1", RexWindowID: "window:b1", RexWindowLabel: chatID, RexBlockID: "block:b1",
		Status: state.StatusActive, Stage: ActivityBuilderStarting,
	}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	if _, _, err := appendRoutedEvent(cfg, inbox.Event{Kind: "spawned", ChatID: chatID, Summary: "Builder tab opened"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdReport(ctx, cfg, []string{"--chat", chatID, "--status", "blocked", "--summary", "Flaky test"}); err != nil {
		t.Fatalf("cmdReport blocked: %v", err)
	}
	if err := cmdReport(ctx, cfg, []string{"--chat", chatID, "--status", "done", "--pr", "owner/repo@abc1234", "--summary", "Fixed & tests pass"}); err != nil {
		t.Fatalf("cmdReport done: %v", err)
	}
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending(); len(evs) != 0 {
		t.Fatalf("Tab 1 must NEVER see builder chatter, got %+v", evs)
	}
	orchPending, _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Pending()
	if err != nil || len(orchPending) != 3 {
		t.Fatalf("expected 3 builder events on orchestrator inbox, got %+v err=%v", orchPending, err)
	}
	if orchPending[0].Kind != "spawned" || orchPending[1].Kind != "builder_blocked" || orchPending[2].Kind != "builder_update" {
		t.Fatalf("unexpected orchestrator event order: %+v", orchPending)
	}

	// 6. Drain Tab 2 processes builder chatter -> "Orchestrator verifying".
	if n, err := drainOrchestratorInbox(ctx, cfg, rc); err != nil || n != 3 {
		t.Fatalf("drainOrchestratorInbox(builders): n=%d err=%v", n, err)
	}
	mu.Lock()
	lastAct := *(*posts)[len(*posts)-1].Activity
	mu.Unlock()
	if lastAct != ActivityOrchestratorVerifying {
		t.Fatalf("expected %q after draining builder_update(done) to orchestrator, got %q", ActivityOrchestratorVerifying, lastAct)
	}

	// 7. Orchestrator verifies CI and escalates clean handback to Tab 1 via `report --to main`.
	// Calling with --status active must NOT overwrite builder's completed run.json status.
	if err := cmdReport(ctx, cfg, []string{
		"--to", "main", "--chat", chatID, "--status", "done",
		"--summary", "Verified CI green on abc1234; ready to reply to user.",
	}); err != nil {
		t.Fatalf("cmdReport --to main: %v", err)
	}
	reloaded, err := state.Load(runDir)
	if err != nil || reloaded.Status != state.StatusDone || reloaded.PR != "owner/repo@abc1234" {
		t.Fatalf("builder run.json should remain intact after --to main, got %+v err=%v", reloaded, err)
	}
	mainPending, _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending()
	if err != nil || len(mainPending) != 1 || mainPending[0].Kind != "orchestrator_report" || mainPending[0].PR != "owner/repo@abc1234" {
		t.Fatalf("expected [orchestrator_report] with preserved PR on main inbox, got %+v err=%v", mainPending, err)
	}
	if orchRem, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Pending(); len(orchRem) != 0 {
		t.Fatalf("expected 0 remaining orchestrator events, got %+v", orchRem)
	}

	// 8. Drain Tab 1 delivers [orchestrator_report] -> "Coordinator reviewing".
	if n, err := drainInbox(ctx, cfg, rc); err != nil || n != 1 {
		t.Fatalf("drainInbox(orchestrator_report): n=%d err=%v", n, err)
	}
	mu.Lock()
	finalAct := *(*posts)[len(*posts)-1].Activity
	mu.Unlock()
	if finalAct != ActivityCoordinatorReviewing {
		t.Fatalf("expected %q after main drained orchestrator_report, got %q", ActivityCoordinatorReviewing, finalAct)
	}
	if !strings.Contains(sent[len(sent)-1].prompt, "[orchestrator_report]") {
		t.Fatalf("expected [orchestrator_report] delivered to Tab 1, got:\n%s", sent[len(sent)-1].prompt)
	}
}

func TestReportWorkerManifestOnController(t *testing.T) {
	for _, tc := range []struct {
		name   string
		to     string
		target inbox.Target
		kind   string
	}{
		{"builder report", "auto", inbox.TargetOrchestrator, "builder_update"},
		{"orchestrator handback", "main", inbox.TargetMain, "orchestrator_report"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REX_BLOCK", "")
			root := t.TempDir()
			cfg := config.Config{StateDir: root, RunsDir: filepath.Join(root, "runs"), OrchestratorEnabled: true}
			if err := os.WriteFile(filepath.Join(cfg.StateDir, "config.json"), []byte(`{"orchestrator_enabled":true}`), 0600); err != nil {
				t.Fatal(err)
			}
			const chatID, summary, pr = "fb_test", "Verified the fix", "owner/repo@abc1234"
			runDir := filepath.Join(cfg.RunsDir, chatID)
			if err := state.Save(state.RunManifest{
				ChatID: chatID, Dir: runDir, Worker: true, RexBlockID: "block:builder",
				Status: state.StatusActive, Stage: ActivityBuilderStarting,
			}); err != nil {
				t.Fatal(err)
			}
			before, err := state.Load(runDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := cmdReport(context.Background(), cfg, []string{
				"--chat", chatID, "--to", tc.to, "--status", "done", "--summary", summary, "--pr", pr,
			}); err != nil {
				t.Fatalf("cmdReport: %v", err)
			}
			for _, target := range []inbox.Target{inbox.TargetMain, inbox.TargetOrchestrator} {
				events, _, err := inbox.ForTarget(cfg.StateDir, target).Pending()
				if err != nil {
					t.Fatal(err)
				}
				if target != tc.target {
					if len(events) != 0 {
						t.Fatalf("unexpected events on %s inbox: %+v", target, events)
					}
					continue
				}
				if len(events) != 1 || events[0].Kind != tc.kind || events[0].ChatID != chatID ||
					events[0].Status != "done" || events[0].Summary != summary || events[0].PR != pr {
					t.Fatalf("wrong report on %s inbox: %+v", target, events)
				}
			}
			after, err := state.Load(runDir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.to == "main" {
				if after != before {
					t.Fatalf("handback changed builder manifest: %+v", after)
				}
			} else if !after.Worker || after.Status != state.StatusDone || after.Summary != summary || after.PR != pr ||
				after.Stage != ActivityQueuedForVerification || after.ReportPending {
				t.Fatalf("builder report did not update manifest as a local run: %+v", after)
			}
		})
	}
}

func TestReportWithWorkerPlacementForwardsToController(t *testing.T) {
	t.Setenv("REX_BLOCK", "")
	root := t.TempDir()
	cfg := config.Config{StateDir: root, RunsDir: filepath.Join(root, "runs"), OrchestratorEnabled: true}
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "config.json"), []byte(`{"builder_worker":{"controller":"controller","controller_runner":"test-runner"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	requestPath := filepath.Join(root, "request.json")
	t.Setenv("TEST_REPORT_REQUEST", requestPath)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	const ssh = `#!/bin/sh
[ "$8" = 'controller' ] && [ "$9" = "\$SHELL -lc 'exec test-runner _report'" ] || exit 2
cat > "$TEST_REPORT_REQUEST"
`
	if err := os.WriteFile(filepath.Join(root, "ssh"), []byte(ssh), 0700); err != nil {
		t.Fatal(err)
	}
	const chatID, block, summary, stage, pr = "fb_test", "block:builder", "Verified the fix", "Finished review", "owner/repo@abc1234"
	runDir := filepath.Join(cfg.RunsDir, chatID)
	if err := state.Save(state.RunManifest{
		ChatID: chatID, Dir: runDir, Worker: true, RexBlockID: block,
		Status: state.StatusActive, Stage: ActivityBuilderStarting,
	}); err != nil {
		t.Fatal(err)
	}
	args := []string{"--chat", chatID, "--status", "done", "--summary", summary, "--stage", stage, "--pr", pr}
	if err := cmdReport(context.Background(), cfg, args); err != nil {
		t.Fatalf("cmdReport: %v", err)
	}
	raw, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	var req reportRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	if req.Block != block || !slices.Equal(req.Args, args) {
		t.Fatalf("wrong forwarded report: %+v", req)
	}
	for _, target := range []inbox.Target{inbox.TargetMain, inbox.TargetOrchestrator} {
		if events, _, err := inbox.ForTarget(cfg.StateDir, target).Pending(); err != nil || len(events) != 0 {
			t.Fatalf("unexpected events on %s inbox: %+v, err=%v", target, events, err)
		}
	}
	after, err := state.Load(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Worker || after.Status != state.StatusDone || after.Summary != summary || after.Stage != stage || after.PR != pr {
		t.Fatalf("forwarded report did not update worker manifest: %+v", after)
	}
}

func TestTwoLayerModeRejectsDelegateAndKeepsMainRouting(t *testing.T) {
	cfg, _, _ := testWorkerServer(t)
	cfg.OrchestratorEnabled = false
	ctx := context.Background()

	if err := cmdDelegate(ctx, cfg, []string{"--chat", "fb_1", "--brief", "do work"}); err == nil {
		t.Fatal("expected delegate to fail when orchestrator_enabled=false")
	}
	if err := cmdReport(ctx, cfg, []string{"--to", "orchestrator", "--chat", "fb_1", "--summary", "hi"}); err == nil {
		t.Fatal("expected report --to orchestrator to fail when orchestrator_enabled=false")
	}
	if err := cmdReport(ctx, cfg, []string{"--chat", "fb_1", "--status", "done", "--summary", "2-layer report"}); err != nil {
		t.Fatalf("2-layer report failed: %v", err)
	}
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending(); len(evs) != 1 || evs[0].Kind != "builder_update" {
		t.Fatalf("2-layer report should stay on main inbox, got %+v", evs)
	}
	if evs, _, _ := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Pending(); len(evs) != 0 {
		t.Fatalf("2-layer mode should not write to orchestrator inbox, got %+v", evs)
	}
}

func TestEnsureOrchestratorAndWatchdogAndStatus(t *testing.T) {
	tmp := t.TempDir()
	origAgy := resolveAgyBin
	origSettings := agySettingsPath
	resolveAgyBin = func() string { return "/opt/homebrew/bin/agy" }
	agySettingsPath = func() string { return filepath.Join(tmp, "agy-settings.json") }
	defer func() {
		resolveAgyBin = origAgy
		agySettingsPath = origSettings
	}()

	var createdArgs []string
	orchPresent := false
	rc := &rex.Client{
		Bin: "rex",
		Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
			joined := strings.Join(args, " ")
			switch {
			case joined == "ls --json":
				return []byte(`{"sessions":[{"session_id":"sess-1","label":"feedback-loop"}]}`), nil
			case strings.HasPrefix(joined, "window ls"):
				if orchPresent {
					return []byte(`{"windows":[` +
						`{"window_id":"win-main","label":"fable-coordinator","focused_block_id":"blk-main"},` +
						`{"window_id":"win-orch","label":"orchestrator","focused_block_id":"blk-orch"}` +
						`]}`), nil
				}
				return []byte(`{"windows":[{"window_id":"win-main","label":"fable-coordinator","focused_block_id":"blk-main"}]}`), nil
			case strings.HasPrefix(joined, "window new"):
				createdArgs = append([]string(nil), args...)
				orchPresent = true
				return []byte(`{"window_id":"win-orch","block_id":"blk-orch"}`), nil
			case strings.HasPrefix(joined, "capture "):
				return []byte("auto · Gemini 4 Neon · high\n>\n"), nil
			case strings.HasPrefix(joined, "block call "):
				out, _ := fakeLiveAgentBlockCall(args)
				return out, nil
			default:
				t.Fatalf("unexpected rex call: %v", args)
				return nil, nil
			}
		},
	}

	cfg := config.Config{
		SessionName:         "feedback-loop",
		CoordWindow:         "fable-coordinator",
		CoordDir:            filepath.Join(tmp, "coord"),
		OrchestratorEnabled: true,
		OrchestratorWindow:  "orchestrator",
		OrchestratorDir:     filepath.Join(tmp, "orch"),
		OrchestratorAgent:   "agy",
		OrchestratorModel:   config.DefaultOrchestratorModel,
		StateDir:            filepath.Join(tmp, "state"),
		RunsDir:             filepath.Join(tmp, "runs"),
	}

	orch, err := ensureOrchestrator(context.Background(), cfg, rc)
	if err != nil {
		t.Fatalf("ensureOrchestrator: %v", err)
	}
	if orch.SessionID != "sess-1" || orch.WindowID != "win-orch" || orch.BlockID != "blk-orch" {
		t.Fatalf("unexpected orch window: %+v", orch)
	}
	wantTail := []string{"--", "env", "REX_SESSION_NAMING=false", "/opt/homebrew/bin/agy", "--dangerously-skip-permissions", "--model", "gemini-4-neon-high"}
	if len(createdArgs) < len(wantTail) || !reflect.DeepEqual(createdArgs[len(createdArgs)-len(wantTail):], wantTail) {
		t.Fatalf("unexpected orchestrator launch args: %q", createdArgs)
	}

	// Healthy orchestrator watchdog check makes no restart.
	wd := newCoordWatchdog()
	wd.now = func() time.Time { return time.Date(2026, 12, 5, 16, 0, 0, 0, time.UTC) }
	next, changed, err := wd.checkTab(context.Background(), cfg, rc, orchestratorTabSpec(cfg), orch)
	if err != nil || changed || next != orch {
		t.Fatalf("healthy orch watchdog: next=%+v changed=%v err=%v", next, changed, err)
	}

	// Status reports both tabs and separate inbox depths.
	if _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Append(inbox.Event{Kind: "main_brief", ChatID: "fb_1", Summary: "go"}); err != nil {
		t.Fatal(err)
	}
	snap, err := buildStatus(context.Background(), cfg, rc)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.OrchestratorEnabled || snap.OrchestratorWindowID != "win-orch" || snap.OrchestratorBlockID != "blk-orch" || snap.OrchestratorInboxPending != 1 || snap.InboxPending != 0 {
		t.Fatalf("unexpected 3-layer status snapshot: %+v", snap)
	}
}
