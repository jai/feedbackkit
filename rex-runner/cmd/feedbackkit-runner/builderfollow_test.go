package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// movedBuilderRex is a Rex where an account switch resumed the builder's session in a new pane, block:new, next to
// block:other, and closed (or left exited) its old pane, block:old.
func movedBuilderRex(oldExited bool, newCommand string) *rex.Client {
	var mu sync.Mutex
	return &rex.Client{
		Bin: "rex",
		Exec: func(_ context.Context, _ []byte, name string, args ...string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			if name == "/bin/ps" {
				switch args[len(args)-1] {
				case "42":
					return []byte(newCommand), nil
				case "7":
					return []byte("zsh -l"), nil
				}
				return nil, errors.New("no such process")
			}
			block := ""
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-b" {
					block = args[i+1]
				}
			}
			switch {
			case args[0] == "capture" && block == "block:old" && !oldExited:
				return nil, errors.New(`rex capture: exit status 1 (Error: block target "block:old" not found)`)
			case args[0] == "capture":
				return []byte("working on it\n"), nil
			case args[0] == "block" && args[1] == "ls":
				return []byte(`{"blocks":[{"block_id":"block:other"},{"block_id":"block:new"}]}`), nil
			case args[0] == "block" && args[len(args)-1] == "process":
				switch block {
				case "block:old":
					return []byte(`{"last_exit":{"exit_code":143}}`), nil
				case "block:new":
					return []byte(`{"foreground":{"pid":42,"name":"claude"}}`), nil
				}
				return []byte(`{"foreground":{"pid":7,"name":"zsh"}}`), nil
			case args[0] == "block" && args[len(args)-1] == "program_status":
				return []byte(`{"records":[{"state":"working","updated_at":"` + time.Now().UTC().Format(time.RFC3339) + `"}]}`), nil
			case args[0] == "block" && args[len(args)-1] == "title":
				return []byte(`{"title":""}`), nil
			}
			return nil, nil
		},
	}
}

// An automated account switch resumes a builder's session in a new pane and closes the old one. The runner follows the
// builder by its session ID instead of marking it stale.
func TestBuilderWatchFollowsASessionMovedToANewPane(t *testing.T) {
	const session = "5b7e3a10-0000-4000-8000-000000000001"
	for name, oldExited := range map[string]bool{"old pane closed": false, "old pane exited": true} {
		t.Run(name, func(t *testing.T) {
			cfg, _, _ := testWorkerServer(t)
			chatID := "fb_moved_" + strings.ReplaceAll(name, " ", "_")
			m := state.RunManifest{
				ChatID: chatID, App: "demo-app", Repo: "owner/repo",
				Dir: filepath.Join(cfg.RunsDir, chatID), Agent: "claude", SessionID: session,
				RexSessionID: "session:1", RexBlockID: "block:old", Status: state.StatusActive,
			}
			if err := state.Save(m); err != nil {
				t.Fatal(err)
			}
			rc := movedBuilderRex(oldExited, "claude-switch resume "+session+" --account a2 -- --dangerously-skip-permissions")
			reason, err := checkBuilder(context.Background(), cfg, rc, m, time.Now().UTC())
			if err != nil || reason != "" {
				t.Fatalf("a moved builder is healthy: reason=%q err=%v", reason, err)
			}
			saved, err := state.Load(m.Dir)
			if err != nil || saved.RexBlockID != "block:new" || saved.StuckReason != "" {
				t.Fatalf("run = block %q stuck %q err %v, want block:new and not stuck", saved.RexBlockID, saved.StuckReason, err)
			}
			if pending, _, _ := inbox.New(cfg.StateDir).Pending(); len(pending) != 0 {
				t.Fatalf("no builder_blocked event for a moved builder, got %+v", pending)
			}
		})
	}
}

func TestBuilderWatchStillFlagsAClosedTabWhoseSessionIsGone(t *testing.T) {
	cfg, _, _ := testWorkerServer(t)
	m := state.RunManifest{
		ChatID: "fb_gone", App: "demo-app", Repo: "owner/repo",
		Dir: filepath.Join(cfg.RunsDir, "fb_gone"), Agent: "claude", SessionID: "5b7e3a10-0000-4000-8000-000000000002",
		RexSessionID: "session:1", RexBlockID: "block:old", Status: state.StatusActive,
	}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	// block:new runs another session.
	rc := movedBuilderRex(false, "claude --resume 5b7e3a10-0000-4000-8000-000000000009")
	reason, err := checkBuilder(context.Background(), cfg, rc, m, time.Now().UTC())
	if err != nil || !strings.Contains(reason, "closed without reporting") {
		t.Fatalf("reason=%q err=%v", reason, err)
	}
	if saved, _ := state.Load(m.Dir); saved.RexBlockID != "block:old" {
		t.Fatalf("block = %q, want unchanged", saved.RexBlockID)
	}
}
