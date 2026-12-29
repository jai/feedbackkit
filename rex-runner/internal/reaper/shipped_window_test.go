package reaper

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestManagedShippedWindow(t *testing.T) {
	for _, name := range []string{"shipped", "preview", "active", "blocked", "failed", "unreported", "pending", "dirty", "unpushed", "held", "changed", "unverified", "purged", "stale shipment"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			now := time.Now().UTC()
			m := state.RunManifest{Dir: filepath.Join(root, "fb_0000000000000102"), ChatID: "fb_0000000000000102", Status: state.StatusDone, Summary: "done", RexSessionID: "s", RexWindowID: "w", RexBlockID: "b", RexWindowLabel: "fb_0000000000000102"}
			shipped := now.UnixMilli()
			closed := 0
			opts := Options{
				RunsDir: root, Now: now, DryRun: name == "preview",
				Check:          func(context.Context, state.RunManifest) (int64, error) { return shipped, nil },
				CheckBuilder:   func(context.Context, state.RunManifest) error { return nil },
				CheckGit:       func(context.Context, string) (bool, string) { return true, "clean" },
				CheckProcesses: noActiveProcesses,
				StopProcesses:  func(context.Context, string) error { t.Fatal("stopped processes"); return nil },
				CloseWindow: func(_ context.Context, s, w string) error {
					if s != "s" || w != "w" {
						t.Fatal("wrong window", s, w)
					}
					closed++
					return nil
				},
			}
			switch name {
			case "active":
				m.Status = state.StatusActive
			case "blocked":
				m.Status = state.StatusBlocked
			case "failed":
				m.Status = state.StatusFailed
			case "unreported":
				m.Summary = ""
			case "pending":
				m.ReportPending = true
			case "dirty", "unpushed":
				opts.CheckGit = func(context.Context, string) (bool, string) { return false, name }
			case "held":
				opts.CheckProcesses = func(context.Context, string) ([]int, error) { return []int{10}, nil }
			case "changed":
				opts.CheckBuilder = func(context.Context, state.RunManifest) error { return errors.New("block changed") }
			case "unverified":
				shipped = 0
			case "purged":
				shipped = 0
				opts.PurgeAt = now.UnixMilli()
			case "stale shipment":
				shipped = now.Add(-time.Hour).UnixMilli()
			}
			writeRun(t, m, now.Add(-time.Minute), "repo/file")
			ds, err := Sweep(context.Background(), opts)
			if err != nil || len(ds) != 1 {
				t.Fatal(ds, err)
			}
			want := 0
			if name == "shipped" {
				want = 1
			}
			if closed != want {
				t.Fatalf("closed %d windows, want %d: %+v", closed, want, ds)
			}
			if name == "preview" && (!strings.Contains(ds[0].Reason, "would close window w") || !strings.Contains(ds[0].Reason, "shipped")) {
				t.Fatal(ds)
			}
			if name != "shipped" && len(entryNames(t, m.Dir)) != 2 {
				t.Fatal("checkout removed")
			}
		})
	}
}
