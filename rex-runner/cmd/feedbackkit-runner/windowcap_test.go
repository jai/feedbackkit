package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestSpawnAtCapacityClosesNewestVerifiedBuilder(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir(), WorkerURL: "https://example.invalid", RunnerToken: "test"}
	t.Setenv("REX_BLOCK", "")
	now := time.Now().UTC()
	windows := make([]rex.Window, rexWindowCap)
	for i := range windows {
		windows[i].WindowID = fmt.Sprintf("window-%d", i)
	}
	for i, name := range []string{"older", "verified", "dirty"} {
		m := issue14Run(t, cfg.RunsDir, "_"+name, time.Minute)
		m.RexSessionID, m.RexWindowID, m.RexBlockID, m.RexWindowLabel = "session", windows[i].WindowID, name, m.ChatID
		m.UpdatedAt = now.Add(time.Duration(i) * time.Second)
		if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
			t.Fatal(err)
		}
	}
	var actions []string
	rc := &rex.Client{Bin: "fake", Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
		switch strings.Join(args[:2], " ") {
		case "window ls":
			return json.Marshal(map[string]any{"windows": windows})
		case "window close":
			actions = append(actions, "close "+args[len(args)-1])
			return nil, nil
		case "window new":
			actions = append(actions, "spawn")
			return []byte(`{"window_id":"new","block_id":"new-block"}`), nil
		}
		t.Fatal(args)
		return nil, nil
	}}
	opts := reportedWindowOptions(cfg, rc)
	opts.Check = func(ctx context.Context, m state.RunManifest) (int64, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 10*time.Second {
			t.Fatal("missing candidate deadline")
		}
		actions = append(actions, "check "+m.RexBlockID)
		return now.Add(time.Minute).UnixMilli(), nil
	}
	opts.CheckGit = func(_ context.Context, dir string) (bool, string) {
		return !strings.HasSuffix(dir, "_dirty"), "dirty"
	}
	opts.CheckProcesses = func(context.Context, string) ([]int, error) { return nil, nil }
	opts.Windows = &reaper.WindowChecks{
		Inspect: func(context.Context, state.RunManifest) (reaper.BuilderWindow, error) {
			return reaper.BuilderWindow{Present: true}, nil
		},
		VerifyCommit: func(context.Context, state.RunManifest, string) error { return nil },
	}
	got, err := openBuilderWindow(context.Background(), cfg, rc, "session", "new", "dir", nil, opts)
	if err != nil || got.BlockID != "new-block" || strings.Join(actions, ",") != "check dirty,check verified,check verified,close window-1,spawn" {
		t.Fatal(got, err, actions)
	}
}

func TestBuilderSpawnProtectsUnverifiedTabsAtCapacity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		count  int
		idle   bool
		closed string
	}{
		{"below capacity", 63, true, ""},
		{"full with unverified finished tabs", 64, true, ""},
		{"full with no eligible tabs", 64, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
			now := time.Now()
			windows := make([]map[string]any, tc.count)
			for i := range windows {
				windows[i] = map[string]any{"window_id": fmt.Sprintf("other-%d", i)}
			}
			for i, data := range []struct {
				id     string
				status state.RunStatus
				split  bool
			}{
				{"relinquished", state.StatusRelinquished, false},
				{"active", state.StatusActive, false},
				{"blocked", state.StatusBlocked, false},
				{"busy", state.StatusDone, false},
				{"split", state.StatusDone, true},
				{"unknown", state.StatusFailed, false},
				{"stopped", state.StatusStopped, false},
				{"done", state.StatusDone, false},
			} {
				blocks := []map[string]string{{"block_id": data.id}}
				if data.split {
					blocks = append(blocks, map[string]string{"block_id": "extra"})
				}
				windows[i] = map[string]any{"window_id": data.id, "layers": []any{map[string]any{"blocks": blocks}}}
				if err := state.Save(state.RunManifest{
					Dir: filepath.Join(cfg.RunsDir, data.id), ChatID: data.id, Status: data.status,
					RexWindowID: data.id, RexBlockID: data.id, RexSessionID: "session",
					CreatedAt: now.Add(time.Duration(i) * time.Hour),
				}); err != nil {
					t.Fatal(err)
				}
			}

			var closed string
			var spawned bool
			rc := &rex.Client{Bin: "rex", Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
				switch strings.Join(args[:2], " ") {
				case "window ls":
					return json.Marshal(map[string]any{"windows": windows})
				case "window close":
					if closed != "" || spawned {
						t.Fatalf("duplicate or late close: %v", args)
					}
					closed = args[len(args)-1]
					return nil, nil
				case "window new":
					spawned = true
					return []byte(`{"window_id":"new","block_id":"new-block"}`), nil
				}
				block := args[len(args)-2]
				if block == "active" || block == "blocked" || block == "split" {
					t.Fatalf("inspected an unfinished or split tab: %v", args)
				}
				switch args[len(args)-1] {
				case "process":
					return []byte(`{"foreground":{"name":"codex"}}`), nil
				case "program_status":
					switch {
					case block == "busy":
						return []byte(`{"records":[{"state":"working"}]}`), nil
					case block == "unknown" || !tc.idle:
						return []byte(`{"records":[]}`), nil
					default:
						return []byte(`{"records":[{"state":"idle"}]}`), nil
					}
				case "--trim":
					return []byte("❯\n"), nil
				default:
					t.Fatalf("unexpected Rex command: %v", args)
					return nil, nil
				}
			}}

			got, err := openBuilderWindow(context.Background(), cfg, rc, "session", "new", "dir", nil, reportedWindowOptions(cfg, rc))
			wantSpawn := tc.count < rexWindowCap || tc.closed != ""
			if !wantSpawn && (err == nil || !strings.Contains(err.Error(), "stopped: status stopped") || !strings.Contains(err.Error(), "unknown: status failed")) {
				t.Fatal("missing hold reasons", err)
			}
			if spawned != wantSpawn || closed != tc.closed || (err == nil) != wantSpawn || (wantSpawn && got.BlockID != "new-block") {
				t.Fatalf("spawned=%v closed=%q window=%+v err=%v", spawned, closed, got, err)
			}
		})
	}
}
