package reaper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestManagedShippedWindow(t *testing.T) {
	for _, name := range []string{"shipped", "preview", "active", "blocked", "failed", "unreported", "pending", "dirty", "unpushed", "held", "changed", "unverified", "purged", "stale shipment", "previously shipped", "close error", "late dirt", "shipment revoked", "budget", "late hold"} {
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
			opts.Windows = &WindowChecks{
				Inspect: func(ctx context.Context, m state.RunManifest) (BuilderWindow, error) {
					return BuilderWindow{Present: true}, opts.CheckBuilder(ctx, m)
				},
				VerifyCommit: func(context.Context, state.RunManifest, string) error { return nil },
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
			case "previously shipped":
				shipped = now.Add(-2 * time.Minute).UnixMilli()
				m.CreatedAt = now.Add(-time.Hour)
			case "close error":
				opts.CloseWindow = func(context.Context, string, string) error { return errors.New("close refused") }
			case "late hold":
				opts.CheckProcesses = func(context.Context, string) ([]int, error) {
					if closed > 0 {
						return []int{124}, nil
					}
					return nil, nil
				}
			case "late dirt":
				opts.Windows.Inspect = func(context.Context, state.RunManifest) (BuilderWindow, error) {
					return BuilderWindow{Present: true, IdlePID: 123}, nil
				}
				opts.Windows.SubmitExit = func(context.Context, state.RunManifest, int) error { return nil }
				opts.Windows.WaitForExit = func(context.Context, state.RunManifest, int) error {
					opts.CheckGit = func(context.Context, string) (bool, string) { return false, "dirty" }
					return nil
				}
			case "shipment revoked":
				opts.CheckGit = func(context.Context, string) (bool, string) { shipped = 0; return true, "clean" }
			case "budget":
				opts.MaxRuns = 1
				writeRun(t, state.RunManifest{Dir: filepath.Join(root, "fb_other"), ChatID: "fb_other", Status: state.StatusDone, Summary: "other"}, now, "repo/file")
			case "stale shipment":
				shipped = now.Add(-time.Hour).UnixMilli()
			}
			writeRun(t, m, now.Add(-time.Minute), "repo/file")
			if name == "previously shipped" {
				m.UpdatedAt = now.Add(-time.Minute)
				if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
					t.Fatal(err)
				}
			}
			ds, err := Sweep(context.Background(), opts)
			if err != nil || len(ds) != 1 && name != "budget" {
				t.Fatal(ds, err)
			}
			want := 0
			if name == "shipped" || name == "previously shipped" || name == "budget" || name == "late hold" {
				want = 1
			}
			if name == "late hold" && !strings.Contains(ds[0].Reason, "closed window w; folder held") {
				t.Fatal(ds)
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

func TestWindowBindsRealCheckoutToReport(t *testing.T) {
	isolateStrictGitConfig(t)
	ctx := context.Background()
	root := t.TempDir()
	m := state.RunManifest{ChatID: "fb_test", Dir: filepath.Join(root, "fb_test"), Status: state.StatusDone, Summary: "done", RexSessionID: "s", RexBlockID: "b", RexWindowID: "w"}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	repo := newRunWithCheckout(t, m.Dir, "repo")
	head, err := runGit(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	var closed bool
	opts := Options{RunsDir: root, WindowOnly: true, CheckProcesses: noActiveProcesses,

		Windows: &WindowChecks{
			Inspect: func(context.Context, state.RunManifest) (BuilderWindow, error) {
				return BuilderWindow{Present: true}, nil
			},
			VerifyCommit: func(_ context.Context, _ state.RunManifest, got string) error {
				if got != strings.TrimSpace(head) {
					return errors.New("checkout changed")
				}
				return nil
			},
		},
		CloseWindow: func(context.Context, string, string) error { closed = true; return nil },
	}
	ship := time.Now().UnixMilli()
	opts.Check = func(context.Context, state.RunManifest) (int64, error) { return ship, nil }
	for _, name := range []string{"clean", "dirty", "unpushed", "side branch"} {
		closed = false
		switch name {
		case "dirty":
			if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
		case "unpushed":
			git(t, repo, "commit", "-am", "new")
		case "side branch":
			git(t, repo, "push", "origin", "HEAD:refs/heads/side")
		}
		ds, err := Sweep(ctx, opts)
		if err != nil || closed != (name == "clean") {
			t.Fatalf("%s: closed %v, %+v %v", name, closed, ds, err)
		}
	}
}
