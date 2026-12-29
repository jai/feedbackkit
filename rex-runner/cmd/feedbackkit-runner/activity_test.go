package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

type recordedAgentPost struct {
	IsWorking bool
	Activity  *string
	HasAct    bool
	Messages  int
	Shipped   bool
}

func testWorkerServer(t *testing.T) (config.Config, *[]recordedAgentPost, *sync.Mutex) {
	t.Helper()
	var (
		mu    sync.Mutex
		posts []recordedAgentPost
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runner/agent":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				IsWorking bool              `json:"isWorking"`
				Activity  *string           `json:"activity"`
				Messages  []json.RawMessage `json:"messages"`
				Shipped   json.RawMessage   `json:"shipped"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("invalid /runner/agent JSON: %v", err)
			}
			mu.Lock()
			posts = append(posts, recordedAgentPost{
				IsWorking: body.IsWorking,
				Activity:  body.Activity,
				HasAct:    body.Activity != nil,
				Messages:  len(body.Messages),
				Shipped:   len(body.Shipped) > 0 && string(body.Shipped) != "null",
			})
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/runner/result":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	cfg := config.Config{
		SessionName: "feedback-loop",
		CoordWindow: "coordinator",
		CoordDir:    filepath.Join(root, "coord"),
		StateDir:    filepath.Join(root, "state"),
		RunsDir:     filepath.Join(root, "runs"),
		WorkerURL:   srv.URL,
		RunnerToken: "test-token",
	}
	return cfg, &posts, &mu
}

// fakeLiveAgentBlockCall answers `rex block call` for a pane whose agent is up, at rest, and takes every
// batch: the agent is in the foreground and its OSC 7501 status shows a finished turn stamped after the send.
func fakeLiveAgentBlockCall(args []string) ([]byte, bool) {
	if len(args) < 2 || args[0] != "block" || args[1] != "call" {
		return nil, false
	}
	method := args[len(args)-1]
	blockID := ""
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-b" {
			blockID = args[i+1]
		}
	}
	switch method {
	case "process":
		if strings.Contains(blockID, "orch") {
			return []byte(`{"foreground":{"pid":2,"name":"antigravity","argv0":"antigravity"},"last_exit":null}`), true
		}
		return []byte(`{"foreground":{"pid":1,"name":"2.1.337","argv0":"claude"},"last_exit":null}`), true
	case "program_status":
		return []byte(`{"records":[{"state":"done","updated_at":"` + time.Now().Add(time.Minute).Format(time.RFC3339Nano) + `"}]}`), true
	}
	return nil, false
}

func fakeCoordRexClient(t *testing.T, onSend func(prompt string)) *rex.Client {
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
					return []byte(`{"windows":[{"window_id":"window:coord","label":"coordinator","focused_block_id":"block:coord"}]}`), nil
				}
			case "capture":
				return []byte("ready\n> \n"), nil
			case "api":
				if onSend != nil {
					onSend(pastedText(stdin))
				}
			}
			return nil, nil
		},
	}
}

func assertLastActivity(t *testing.T, posts *[]recordedAgentPost, mu *sync.Mutex, wantCount int, wantWorking bool, wantAct string) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if len(*posts) != wantCount {
		t.Fatalf("post count = %d, want %d (posts=%+v)", len(*posts), wantCount, *posts)
	}
	got := (*posts)[len(*posts)-1]
	if got.IsWorking != wantWorking {
		t.Fatalf("post[%d].IsWorking = %v, want %v", len(*posts)-1, got.IsWorking, wantWorking)
	}
	gotAct := ""
	if got.Activity != nil {
		gotAct = *got.Activity
	}
	if gotAct != wantAct {
		t.Fatalf("post[%d].Activity = %q, want %q", len(*posts)-1, gotAct, wantAct)
	}
	if !wantWorking && got.HasAct {
		t.Fatalf("post[%d] expected nil activity when not working, got %q", len(*posts)-1, gotAct)
	}
}

func TestLifecycleActivityTransitions(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	ctx := context.Background()
	chatID := "fb_lifecycle_1"
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)

	var drainedPrompts []string
	coordRC := fakeCoordRexClient(t, func(prompt string) {
		drainedPrompts = append(drainedPrompts, prompt)
	})

	// 1. Claim sets "Queued for coordinator" (NOT "Coordinator reviewing").
	item := worker.WorkItem{Chat: chatID, Message: "m1", App: "demo-app", Login: "octocat", Repo: "owner/repo", Role: "owner", First: true}
	claimed := &worker.ClaimResponse{Chat: chatID, App: "demo-app", Login: "octocat", Repo: "owner/repo", Role: "owner", Text: "Please fix sync"}
	if err := handleClaimedWork(ctx, cfg, wc, item, claimed); err != nil {
		t.Fatalf("handleClaimedWork: %v", err)
	}
	assertLastActivity(t, posts, mu, 1, true, ActivityQueuedForCoordinator)

	// 2. Drain delivers [new_chat] to coordinator -> flips to "Coordinator reviewing".
	n, err := drainInbox(ctx, cfg, coordRC)
	if err != nil || n != 1 {
		t.Fatalf("drainInbox(new_chat): n=%d err=%v", n, err)
	}
	assertLastActivity(t, posts, mu, 2, true, ActivityCoordinatorReviewing)

	// 3. Spawn sets "Builder starting" and queues a "spawned" inbox event.
	runDir := filepath.Join(cfg.RunsDir, chatID)
	m := state.RunManifest{
		ChatID:         chatID,
		App:            "demo-app",
		Repo:           "owner/repo",
		Dir:            runDir,
		Agent:          "agy",
		RexSessionID:   "session:1",
		RexWindowID:    "window:b1",
		RexWindowLabel: chatID,
		RexBlockID:     "block:b1",
		Status:         state.StatusActive,
		Stage:          ActivityBuilderStarting,
	}
	if err := state.Save(m); err != nil {
		t.Fatalf("save run manifest: %v", err)
	}
	if err := updateSpawnActivity(ctx, cfg, chatID, ""); err != nil {
		t.Fatalf("updateSpawnActivity: %v", err)
	}
	assertLastActivity(t, posts, mu, 3, true, ActivityBuilderStarting)

	// Draining a "spawned" event must NOT overwrite "Builder starting".
	if _, err := inbox.New(cfg.StateDir).Append(inbox.Event{Kind: "spawned", ChatID: chatID, Summary: "tab opened"}); err != nil {
		t.Fatal(err)
	}
	if n, err := drainInbox(ctx, cfg, coordRC); err != nil || n != 1 {
		t.Fatalf("drainInbox(spawned): n=%d err=%v", n, err)
	}
	assertLastActivity(t, posts, mu, 3, true, ActivityBuilderStarting)

	// 4. Live builder OSC 7501 working event immediately advances "Builder starting" -> "Building · Run unit tests".
	tracker := newBuilderTracker()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	tracker.now = func() time.Time { return now }
	if pushed := tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{
		BlockID:   "block:b1",
		State:     "working",
		App:       "demo-agent",
		Msg:       "Run unit tests",
		UpdatedAt: now,
	}); !pushed {
		t.Fatal("expected initial working OSC 7501 event to push")
	}
	assertLastActivity(t, posts, mu, 4, true, "Building · Run unit tests")

	// Polling checkBuilder with the same OSC 7501 status must NOT spam the Worker.
	builderRC := &rex.Client{
		Bin: "rex",
		Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
			if args[0] == "capture" {
				return []byte("Running tests...\n"), nil
			}
			if args[0] == "block" && args[1] == "call" {
				switch args[len(args)-1] {
				case "process":
					return []byte(`{"last_exit":null}`), nil
				case "program_status":
					return []byte(`{"records":[{"state":"working","msg":"Run unit tests","updated_at":"2026-12-05T10:00:00Z"}]}`), nil
				}
			}
			return nil, nil
		},
	}
	if reason, err := checkBuilder(ctx, cfg, builderRC, m, now.Add(30*time.Second)); err != nil || reason != "" {
		t.Fatalf("checkBuilder healthy: reason=%q err=%v", reason, err)
	}
	assertLastActivity(t, posts, mu, 4, true, "Building · Run unit tests")

	// 5. Builder finishes via `report --status done` -> "Queued for verification".
	if err := cmdReport(ctx, cfg, []string{"--chat", chatID, "--status", "done", "--summary", "All tests pass"}); err != nil {
		t.Fatalf("cmdReport done: %v", err)
	}
	assertLastActivity(t, posts, mu, 5, true, ActivityQueuedForVerification)

	// 6. Drain delivers [builder_update status=done] -> "Coordinator verifying".
	if n, err := drainInbox(ctx, cfg, coordRC); err != nil || n != 1 {
		t.Fatalf("drainInbox(builder_update): n=%d err=%v", n, err)
	}
	assertLastActivity(t, posts, mu, 6, true, ActivityCoordinatorVerifying)

	// 7. Coordinator replies with working=false -> clears activity cleanly.
	if err := cmdReply(ctx, cfg, []string{"--chat", chatID, "--text", "Shipped and verified!"}); err != nil {
		t.Fatalf("cmdReply: %v", err)
	}
	assertLastActivity(t, posts, mu, 7, false, "")
	if len(drainedPrompts) != 3 {
		t.Fatalf("expected 3 drained batches, got %d", len(drainedPrompts))
	}
}

func TestSpawnPreservesCustomCoordinatorActivity(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	ctx := context.Background()
	chatID := "fb_custom_spawn"

	// Coordinator sets a specific working activity before calling spawn.
	if err := cmdReply(ctx, cfg, []string{
		"--chat", chatID, "--app", "demo-app", "--login", "octocat",
		"--text", "On it!", "--working", "--activity", "Fixing login redirect",
	}); err != nil {
		t.Fatal(err)
	}
	assertLastActivity(t, posts, mu, 1, true, "Fixing login redirect")

	// spawn without --activity preserves the coordinator's specific activity.
	if err := updateSpawnActivity(ctx, cfg, chatID, ""); err != nil {
		t.Fatal(err)
	}
	assertLastActivity(t, posts, mu, 1, true, "Fixing login redirect")

	// spawn with explicit --activity overrides it.
	if err := updateSpawnActivity(ctx, cfg, chatID, "Compiling targets"); err != nil {
		t.Fatal(err)
	}
	assertLastActivity(t, posts, mu, 2, true, "Compiling targets")

	// Suffixed builder chat IDs resolve to the base FeedbackKit chat record.
	baseChat := "fb_1122334455667788"
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
		ChatID: baseChat, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityCoordinatorReviewing,
	}); err != nil {
		t.Fatal(err)
	}
	if err := updateSpawnActivity(ctx, cfg, baseChat+"_fix", ""); err != nil {
		t.Fatal(err)
	}
	assertLastActivity(t, posts, mu, 3, true, ActivityBuilderStarting)
}

func TestBuilderTrackerDebouncesWorkingAndPushesBlockedImmediately(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	ctx := context.Background()
	chatID := "fb_debounce"

	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
		ChatID:   chatID,
		App:      "demo-app",
		Login:    "octocat",
		Working:  true,
		Activity: ActivityBuilderStarting,
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(state.RunManifest{
		ChatID:       chatID,
		App:          "demo-app",
		Repo:         "owner/repo",
		Dir:          filepath.Join(cfg.RunsDir, chatID),
		Agent:        "agy",
		RexSessionID: "session:1",
		RexBlockID:   "block:deb",
		Status:       state.StatusActive,
		Stage:        ActivityBuilderStarting,
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	tracker := newBuilderTracker()
	tracker.now = func() time.Time { return now }

	// Transition from "Builder starting" pushes immediately.
	if !tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: "block:deb", State: "working", Msg: "Inspect config"}) {
		t.Fatal("expected first working event to push")
	}
	assertLastActivity(t, posts, mu, 1, true, "Building · Inspect config")

	// Rapid tool change 2s later is debounced.
	now = now.Add(2 * time.Second)
	if tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: "block:deb", State: "working", Msg: "Edit handler"}) {
		t.Fatal("expected rapid working update to be debounced")
	}
	assertLastActivity(t, posts, mu, 1, true, "Building · Inspect config")

	// After minInterval passes, a changed stage pushes.
	now = now.Add(builderUpdateInterval)
	if !tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: "block:deb", State: "working", Msg: "Run test suite"}) {
		t.Fatal("expected post-interval working update to push")
	}
	assertLastActivity(t, posts, mu, 2, true, "Building · Run test suite")

	// Identical stage after another interval is a no-op.
	now = now.Add(builderUpdateInterval)
	if tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: "block:deb", State: "working", Msg: "Run test suite"}) {
		t.Fatal("expected identical stage to be a no-op")
	}
	assertLastActivity(t, posts, mu, 2, true, "Building · Run test suite")

	// A background task's status is not the builder's stage.
	if tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: "block:deb", ID: "b1", State: "working", Title: "Wait 25 minutes"}) {
		t.Fatal("expected a background task's event to push nothing")
	}
	assertLastActivity(t, posts, mu, 2, true, "Building · Run test suite")

	// Blocked state pushes immediately even within the debounce window.
	now = now.Add(1 * time.Second)
	if !tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: "block:deb", State: "blocked", Kind: "permission"}) {
		t.Fatal("expected blocked event to push immediately")
	}
	assertLastActivity(t, posts, mu, 3, true, ActivityBuilderWaitingPerm)
}

// Invariant: builders that share a chat change its stage at most once per builderUpdateInterval, whether the event stream
// or the periodic check reports them. A blocked builder still shows at once.
func TestBuildersSharingAChatShareItsStageLimit(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	ctx := context.Background()
	const chatID = "fb_50a09cbadaccc84b"
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
		ChatID: chatID, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityBuilderStarting,
	}); err != nil {
		t.Fatal(err)
	}
	var runs []state.RunManifest
	for _, id := range []string{chatID, chatID + "_second"} {
		m := state.RunManifest{
			ChatID: id, App: "demo-app", Repo: "owner/repo", Dir: filepath.Join(cfg.RunsDir, id), Agent: "claude",
			RexSessionID: "session:1", RexBlockID: "block:" + id, Status: state.StatusActive,
		}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, m)
	}

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tracker := newBuilderTracker()
	tracker.now = func() time.Time { return now }
	msg := ""
	rc := &rex.Client{Bin: "rex", Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
		switch args[len(args)-1] {
		case "process":
			return []byte(`{"last_exit":null}`), nil
		case "program_status":
			return []byte(`{"records":[{"state":"working","msg":"` + msg + `","updated_at":"` + now.Format(time.RFC3339) + `"}]}`), nil
		}
		return []byte("working\n"), nil
	}}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(*posts)
	}

	var changes []time.Time
	for second := range 90 {
		for i, m := range runs {
			before := count()
			msg = fmt.Sprintf("Builder %d step %d", i, second)
			if second%10 == 9 {
				if reason, err := checkBuilder(ctx, cfg, rc, m, now); err != nil || reason != "" {
					t.Fatalf("checkBuilder: reason=%q err=%v", reason, err)
				}
			} else {
				tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: m.RexBlockID, State: "working", Msg: msg})
			}
			if count() > before {
				changes = append(changes, now)
			}
		}
		now = now.Add(time.Second)
	}
	if len(changes) != 6 { // 90 s at one change every 15 s
		t.Fatalf("the stage changed %d times, want 6: %v", len(changes), changes)
	}
	for i := 1; i < len(changes); i++ {
		if gap := changes[i].Sub(changes[i-1]); gap < builderUpdateInterval {
			t.Fatalf("two changes %v apart: %v", gap, changes)
		}
	}

	blocked := rex.ProgramStatusEvent{BlockID: runs[1].RexBlockID, State: "blocked", Kind: "permission"}
	tracker.HandleStatusEvent(ctx, cfg, rex.ProgramStatusEvent{BlockID: runs[0].RexBlockID, State: "working", Msg: "Last step"})
	before := count()
	if !tracker.HandleStatusEvent(ctx, cfg, blocked) {
		t.Fatal("a blocked builder must show at once")
	}
	assertLastActivity(t, posts, mu, before+1, true, ActivityBuilderWaitingPerm)
}

func TestBuilderWatchStaleAndDeadDetection(t *testing.T) {
	t.Run("missing tab flags stale and drains to coordinator reviewing without re-clobbering", func(t *testing.T) {
		cfg, posts, mu := testWorkerServer(t)
		ctx := context.Background()
		chatID := "fb_dead_tab"

		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
			ChatID: chatID, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityBuilderWorking,
		}); err != nil {
			t.Fatal(err)
		}
		m := state.RunManifest{
			ChatID: chatID, App: "demo-app", Repo: "owner/repo",
			Dir: filepath.Join(cfg.RunsDir, chatID), Agent: "agy",
			RexSessionID: "session:1", RexBlockID: "block:gone", Status: state.StatusActive,
		}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}

		goneRC := &rex.Client{
			Bin: "rex",
			Exec: func(_ context.Context, _ []byte, _ string, _ ...string) ([]byte, error) {
				return nil, errors.New(`rex capture: exit status 1 (Error: block target "block:gone" not found)`)
			},
		}

		now := time.Now().UTC()
		reason, err := checkBuilder(ctx, cfg, goneRC, m, now)
		if err != nil || !strings.Contains(reason, "closed without reporting") {
			t.Fatalf("checkBuilder dead tab: reason=%q err=%v", reason, err)
		}
		assertLastActivity(t, posts, mu, 1, true, ActivityBuilderStalled)

		pending, _, err := inbox.New(cfg.StateDir).Pending()
		if err != nil || len(pending) != 1 || pending[0].Kind != "builder_blocked" || pending[0].Status != "stale" {
			t.Fatalf("unexpected inbox pending: %+v err=%v", pending, err)
		}

		// Draining builder_blocked flips the chat to "Coordinator reviewing".
		if n, err := drainInbox(ctx, cfg, fakeCoordRexClient(t, nil)); err != nil || n != 1 {
			t.Fatalf("drainInbox: n=%d err=%v", n, err)
		}
		assertLastActivity(t, posts, mu, 2, true, ActivityCoordinatorReviewing)

		// Subsequent checkBuilder sees unchanged StuckReason -> no duplicate inbox event and no clobbering.
		reloaded, err := state.Load(m.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if reason2, err := checkBuilder(ctx, cfg, goneRC, reloaded, now.Add(time.Minute)); err != nil || reason2 != reason {
			t.Fatalf("second checkBuilder: reason=%q err=%v", reason2, err)
		}
		assertLastActivity(t, posts, mu, 2, true, ActivityCoordinatorReviewing)
		if rem, _, _ := inbox.New(cfg.StateDir).Pending(); len(rem) != 0 {
			t.Fatalf("expected no duplicate inbox events, got %d", len(rem))
		}
	})

	t.Run("exited process flags stale", func(t *testing.T) {
		cfg, posts, mu := testWorkerServer(t)
		ctx := context.Background()
		chatID := "fb_exited_proc"

		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
			ChatID: chatID, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityBuilderWorking,
		}); err != nil {
			t.Fatal(err)
		}
		m := state.RunManifest{
			ChatID: chatID, App: "demo-app", Repo: "owner/repo",
			Dir: filepath.Join(cfg.RunsDir, chatID), Agent: "codex",
			RexSessionID: "session:1", RexBlockID: "block:exit", Status: state.StatusActive,
		}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}
		exitRC := &rex.Client{
			Bin: "rex",
			Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
				if args[0] == "capture" {
					return []byte("done\n"), nil
				}
				if args[0] == "block" && args[len(args)-1] == "process" {
					return []byte(`{"last_exit":{"exit_code":1,"error":"exit status 1"}}`), nil
				}
				return nil, nil
			},
		}
		reason, err := checkBuilder(ctx, cfg, exitRC, m, time.Now().UTC())
		if err != nil || !strings.Contains(reason, "exited (code 1)") {
			t.Fatalf("expected exited reason, got %q err=%v", reason, err)
		}
		assertLastActivity(t, posts, mu, 1, true, ActivityBuilderStalled)
	})

	t.Run("idle without reporting waits for a full observation interval", func(t *testing.T) {
		cfg, posts, mu := testWorkerServer(t)
		ctx := context.Background()
		chatID := "fb_idle_stale"

		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
			ChatID: chatID, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityBuilderWorking,
		}); err != nil {
			t.Fatal(err)
		}
		created := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		m := state.RunManifest{
			ChatID: chatID, App: "demo-app", Repo: "owner/repo",
			Dir: filepath.Join(cfg.RunsDir, chatID), Agent: "agy",
			RexSessionID: "session:1", RexBlockID: "block:idle", Status: state.StatusActive,
			CreatedAt: created,
		}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}
		idleAt := created.Add(1 * time.Minute)
		idleRC := &rex.Client{
			Bin: "rex",
			Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
				if args[0] == "capture" {
					return []byte("finished\n> \n"), nil
				}
				if args[0] == "block" {
					switch args[len(args)-1] {
					case "process":
						return []byte(`{"last_exit":null}`), nil
					case "program_status":
						return []byte(`{"records":[{"state":"done","updated_at":"` + idleAt.Format(time.RFC3339) + `"}]}`), nil
					case "title":
						return []byte(`{"title":""}`), nil
					}
				}
				return nil, nil
			},
		}

		// 5m after idle -> within grace period (e.g. waiting on CI), not flagged yet.
		if reason, err := checkBuilder(ctx, cfg, idleRC, m, idleAt.Add(5*time.Minute)); err != nil || reason != "" {
			t.Fatalf("within grace: reason=%q err=%v", reason, err)
		}
		mu.Lock()
		if len(*posts) != 0 {
			t.Fatalf("expected 0 posts within grace, got %d", len(*posts))
		}
		mu.Unlock()

		// An old idle status alone does not prove a static pane.
		reason, err := checkBuilder(ctx, cfg, idleRC, m, idleAt.Add(16*time.Minute))
		if err != nil || reason != "" {
			t.Fatalf("within observation interval: reason=%q err=%v", reason, err)
		}
		if _, err := checkBuilder(ctx, cfg, idleRC, m, idleAt.Add(65*time.Minute)); err != nil {
			t.Fatal(err)
		}
		events, _, err := inbox.New(cfg.StateDir).Pending()
		if err != nil || len(events) != 1 || events[0].Status != "stalled" {
			t.Fatal(events, err)
		}
	})

	t.Run("finished chat is not resurrected to working by background poll", func(t *testing.T) {
		cfg, posts, mu := testWorkerServer(t)
		ctx := context.Background()
		chatID := "fb_already_done"

		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
			ChatID: chatID, App: "demo-app", Login: "octocat", Working: false, Activity: "",
		}); err != nil {
			t.Fatal(err)
		}
		m := state.RunManifest{
			ChatID: chatID, App: "demo-app", Repo: "owner/repo",
			Dir: filepath.Join(cfg.RunsDir, chatID), Agent: "agy",
			RexSessionID: "session:1", RexBlockID: "block:old", Status: state.StatusActive,
		}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}
		rc := &rex.Client{
			Bin: "rex",
			Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
				if args[0] == "capture" {
					return []byte("working\n"), nil
				}
				if args[0] == "block" {
					switch args[len(args)-1] {
					case "process":
						return []byte(`{"last_exit":null}`), nil
					case "program_status":
						return []byte(`{"records":[{"state":"working","msg":"Still open","updated_at":"2026-12-05T12:00:00Z"}]}`), nil
					}
				}
				return nil, nil
			},
		}
		if _, err := checkBuilder(ctx, cfg, rc, m, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(*posts) != 0 {
			t.Fatalf("expected finished chat to stay untouched, got %+v", *posts)
		}
	})
}

func TestReportActiveStageUpdatesRunAndWorkerWithoutSpam(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	ctx := context.Background()
	chatID := "fb_stage_report"

	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
		ChatID: chatID, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityBuilderStarting,
	}); err != nil {
		t.Fatal(err)
	}
	m := state.RunManifest{
		ChatID: chatID, App: "demo-app", Repo: "owner/repo",
		Dir: filepath.Join(cfg.RunsDir, chatID), Agent: "claude",
		RexSessionID: "session:1", RexBlockID: "block:s1", Status: state.StatusActive,
		Stage: ActivityBuilderStarting,
	}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}

	if err := cmdReport(ctx, cfg, []string{
		"--chat", chatID, "--status", "active",
		"--stage", "Running integration tests",
		"--summary", "Unit tests passed, running integration suite",
	}); err != nil {
		t.Fatal(err)
	}
	assertLastActivity(t, posts, mu, 1, true, "Running integration tests")

	// Reload manifest and run checkBuilder: explicit run.json stage wins and triggers 0 extra posts.
	reloaded, err := state.Load(m.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Stage != "Running integration tests" {
		t.Fatalf("run.json Stage = %q, want %q", reloaded.Stage, "Running integration tests")
	}
	rc := &rex.Client{
		Bin: "rex",
		Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
			if args[0] == "capture" {
				return []byte("testing\n"), nil
			}
			if args[0] == "block" {
				switch args[len(args)-1] {
				case "process":
					return []byte(`{"last_exit":null}`), nil
				case "program_status":
					return []byte(`{"records":[{"state":"working","updated_at":"2026-12-05T12:00:00Z"}]}`), nil
				case "title":
					return []byte(`{"title":"Claude Code"}`), nil
				}
			}
			return nil, nil
		},
	}
	if _, err := checkBuilder(ctx, cfg, rc, reloaded, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	assertLastActivity(t, posts, mu, 1, true, "Running integration tests")
}

func TestNormalizeAndCleanBuilderLabel(t *testing.T) {
	if got := cleanBuilderLabel("\x1b[32m⠋ Fix header spacing\x1b[0m"); got != "Fix header spacing" {
		t.Fatalf("cleanBuilderLabel spinner/ANSI = %q", got)
	}
	for _, generic := range []string{"Claude Code", "zsh", "shell", "/tmp/work", "~/repo", "❯", "  "} {
		if got := cleanBuilderLabel(generic); got != "" {
			t.Fatalf("expected generic %q to be ignored, got %q", generic, got)
		}
	}
	long := strings.Repeat("🚀", 50) // 100 UTF-16 code units
	got := normalizeActivity(long)
	if units := len(utf16.Encode([]rune(got))); units > maxActivityUTF16Units {
		t.Fatalf("normalizeActivity UTF-16 length = %d, want <= %d (%q)", units, maxActivityUTF16Units, got)
	}
}
