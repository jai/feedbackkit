package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestBuilderStall(t *testing.T) {
	for _, name := range []string{"static", "working alias", "idle prompt", "missing status", "spinner", "transcript", "rearmed", "done", "blocked", "failed", "pending", "custom", "finished chat", "resumed transcript", "transient", "moved", "sample failure", "paused"} {
		t.Run(name, func(t *testing.T) {
			cfg := tickConfig(t, "")
			cfg.OrchestratorEnabled = true
			if name == "custom" {
				cfg.BuilderStallAfter = 5 * time.Minute
			}
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			m := state.RunManifest{ChatID: "fb_stall", Dir: filepath.Join(cfg.RunsDir, "fb_stall"), Status: state.StatusActive,
				Agent: "claude", SessionID: "12345678-1234-1234-1234-123456789abc", RexSessionID: "session:1", RexBlockID: "block:1", CreatedAt: start}
			switch name {
			case "working alias":
				m.Status = "working"
			case "done":
				m.Status = state.StatusDone
			case "blocked":
				m.Status = state.StatusBlocked
			case "failed":
				m.Status = state.StatusFailed
			case "pending":
				m.ReportPending = true
			case "sample failure":
				m.Agent = "codex"
				m.CodexAccount = "unavailable"
			}
			if err := state.Save(m); err != nil {
				t.Fatal(err)
			}
			if name == "finished chat" {
				if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: m.ChatID, Working: false}); err != nil {
					t.Fatal(err)
				}
			}
			root := t.TempDir()
			oldDirs, oldExists := claudeConfigDirs, transcriptExists
			t.Cleanup(func() { claudeConfigDirs, transcriptExists = oldDirs, oldExists })
			claudeConfigDirs = func() []string { return []string{root} }
			transcriptExists = func(string) bool { return true }
			path := writeTranscript(t, root, m.Dir, m.SessionID, userLine("first"))
			pane := &tickPane{screen: "checking CI\n❯ ", status: `[{"state":"working"}]`}
			if name == "missing status" {
				pane.status = "[]"
			}
			if name == "idle prompt" {
				pane.status = `[{"state":"idle","updated_at":"2026-01-01T00:00:00Z"}]`
			}
			fake := newTickRex(false)
			fake.panes[m.RexBlockID] = pane
			queue := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator)
			tick := func(minutes int, want int) {
				t.Helper()
				current, err := state.Load(m.Dir)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = checkBuilder(context.Background(), cfg, fake.client(), current, start.Add(time.Duration(minutes)*time.Minute)); err != nil {
					t.Fatal(err)
				}
				got, _, err := queue.Pending()
				if err != nil || len(got) != want {
					t.Fatalf("at %d min: wanted %d events, got %+v (%v)", minutes, want, got, err)
				}
				status := "stalled"
				if name == "idle prompt" {
					status = "stale"
				}
				for _, ev := range got {
					if ev.Kind != "builder_blocked" || ev.Status != status || !strings.Contains(ev.Summary, "checking CI") || ev.ChatID != m.ChatID {
						t.Fatal(ev)
					}
				}
				if main, _, err := inbox.New(cfg.StateDir).Pending(); err != nil || len(main) > 0 {
					t.Fatal(main, err)
				}
			}
			tick(0, 0)
			if name == "idle prompt" {
				tick(14, 0)
				tick(15, 1)
				tick(60, 1)
				return
			}
			if name == "custom" {
				tick(4, 0)
				tick(5, 1)
				tick(10, 1)
				return
			}
			tick(59, 0)
			switch name {
			case "transient":
				pane.transient = "timeout"
				tick(60, 0)
				pane.transient = ""
				tick(61, 1)
			case "sample failure":
				tick(60, 1)
				tick(120, 1)
			case "moved":
				tick(60, 1)
				m.RexBlockID = "block:2"
				fake.panes[m.RexBlockID] = pane
				if err := state.Save(m); err != nil {
					t.Fatal(err)
				}
				tick(61, 1)
				tick(121, 1)
			case "paused":
				if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: m.ChatID}); err != nil {
					t.Fatal(err)
				}
				tick(120, 0)
				if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: m.ChatID, Working: true}); err != nil {
					t.Fatal(err)
				}
				tick(121, 0)
				tick(180, 1)
			case "resumed transcript":
				tick(60, 1)
				if err := os.WriteFile(path, []byte(strings.Repeat("progress\n", 10)), 0600); err != nil {
					t.Fatal(err)
				}
				tick(61, 1)
				tick(120, 1)
				tick(121, 2)
				tick(122, 2)
			case "spinner", "transcript":
				for _, minute := range []int{60, 90, 120, 150} {
					if name == "spinner" {
						pane.screen = fmt.Sprintf("checking CI %dm\n❯ ", minute)
					} else {
						if err := os.WriteFile(path, []byte(strings.Repeat("progress\n", minute)), 0600); err != nil {
							t.Fatal(err)
						}
					}
					tick(minute, 0)
				}
				tick(210, 1)
			case "static", "working alias", "missing status", "rearmed":
				tick(60, 1)
				tick(61, 1)
				tick(120, 1)
				if name == "rearmed" {
					pane.screen = "checking CI again\n❯ "
					tick(121, 1)
					tick(180, 1)
					tick(181, 2)
					tick(182, 2)
				}
			default:
				tick(61, 0)
				if fake.total() != 0 && name != "finished chat" {
					t.Fatal("polled a non-working builder")
				}
			}
		})
	}
}

func TestCodexTranscriptBelongsToBuilder(t *testing.T) {
	home := t.TempDir()
	physical := t.TempDir()
	alias := filepath.Join(t.TempDir(), "run")
	if err := os.Symlink(physical, alias); err != nil {
		t.Fatal(err)
	}
	m := state.RunManifest{Agent: "codex", Dir: alias, CreatedAt: time.Now()}
	dir := filepath.Join(home, "sessions", m.CreatedAt.Local().Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, cwd := range map[string]string{"rollout-1.jsonl": physical, "rollout-2.jsonl": t.TempDir()} {
		line := fmt.Sprintf(`{"type":"session_meta","payload":{"cwd":%q,"timestamp":%q}}`, cwd, m.CreatedAt.UTC().Format(time.RFC3339Nano))
		if err := os.WriteFile(filepath.Join(dir, name), []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := codexBuilderTranscript(home, m); got != filepath.Join(dir, "rollout-1.jsonl") {
		t.Fatal(got)
	}
}

func TestWorkingStallUpdatesManifestAndLiveActivity(t *testing.T) {
	cfg, posts, mu := testWorkerServer(t)
	cfg.OrchestratorEnabled = true
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := state.RunManifest{ChatID: "fb_activity", Dir: filepath.Join(cfg.RunsDir, "fb_activity"),
		Status: state.StatusActive, Agent: "agy", RexSessionID: "session:1", RexBlockID: "block:1", CreatedAt: start}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: m.ChatID, Login: "test", App: "demo", Working: true, Activity: ActivityBuilderWorking}); err != nil {
		t.Fatal(err)
	}
	fake := newTickRex(false)
	pane := &tickPane{screen: "CI waiting", status: `[{"state":"working"}]`}
	fake.panes[m.RexBlockID] = pane
	tick := func(minutes int) state.RunManifest {
		t.Helper()
		current, err := state.Load(m.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := checkBuilder(context.Background(), cfg, fake.client(), current, start.Add(time.Duration(minutes)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		current, err = state.Load(m.Dir)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	tick(0)
	for _, minute := range []int{60, 61, 120} {
		current := tick(minute)
		if current.StuckReason == "" || current.Stage != ActivityBuilderStalled || current.Status != state.StatusActive {
			t.Fatal(current)
		}
		assertLastActivity(t, posts, mu, 1, true, ActivityBuilderStalled)
	}
	pane.screen = "CI finished"
	if current := tick(121); current.StuckReason != "" || current.Stage == ActivityBuilderStalled {
		t.Fatal(current)
	}
	assertLastActivity(t, posts, mu, 2, true, ActivityBuilderWorking)
}
