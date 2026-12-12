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
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestBuilderSpawnFreesOnlyTheOldestIdleFinishedTabAtCapacity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		count  int
		idle   bool
		closed string
	}{
		{"below capacity", 63, true, ""},
		{"full with eligible finished tabs", 64, true, "stopped"},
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

			got, err := openBuilderWindow(context.Background(), cfg, rc, "session", "new", "dir", nil)
			wantSpawn := tc.count < rexWindowCap || tc.closed != ""
			if spawned != wantSpawn || closed != tc.closed || (err == nil) != wantSpawn || (wantSpawn && got.BlockID != "new-block") {
				t.Fatalf("spawned=%v closed=%q window=%+v err=%v", spawned, closed, got, err)
			}
		})
	}
}
