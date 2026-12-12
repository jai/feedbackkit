package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestRelinquishIsRunScopedAndPermanent(t *testing.T) {
	cfg := config.Config{RunsDir: t.TempDir(), StateDir: t.TempDir()}
	m := state.RunManifest{ChatID: "fb_example", Dir: filepath.Join(cfg.RunsDir, "fb_example"), Status: state.StatusActive}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	m.Dir += "_second"
	m.RexBlockID = "block"
	m.StuckReason = "closed"
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := cmdRelinquish([]string{"--run", m.Dir}); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.Save(m); !errors.Is(err, state.ErrRelinquished) {
		t.Fatal(err)
	}
	got, err := state.Load(m.Dir)
	if err != nil || got.Status != state.StatusRelinquished || !got.IsTerminal() || got.StuckReason != "" || finishedForWindowCap(got.Status) {
		t.Fatal(got, err)
	}
	ctx := context.Background()
	if reason, err := checkBuilder(ctx, cfg, nil, got, time.Now()); err != nil || reason != "" {
		t.Fatal(reason, err)
	}
	if _, err := reaper.Sweep(ctx, reaper.Options{RunsDir: cfg.RunsDir, Now: time.Now().Add(48 * time.Hour), CheckGit: func(context.Context, string) (bool, string) { t.Fatal("reaper inspected run"); return false, "" }}); err != nil {
		t.Fatal(err)
	}
	report := func() error { return cmdReport(ctx, cfg, []string{"--chat", m.ChatID, "--summary", "test"}) }
	t.Setenv("REX_BLOCK", m.RexBlockID)
	if err := report(); !errors.Is(err, state.ErrRelinquished) {
		t.Fatal(err)
	}
	t.Setenv("REX_BLOCK", "")
	nested := filepath.Join(m.Dir, "repo")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	if err := report(); !errors.Is(err, state.ErrRelinquished) {
		t.Fatal(err)
	}
	if events, _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending(); err != nil || len(events) > 0 {
		t.Fatal(events, err)
	}
	if other, err := state.FindByChat(cfg.RunsDir, m.ChatID); err != nil || other.Status != state.StatusActive {
		t.Fatal(other, err)
	}
	if err := cmdRelinquish([]string{"--run", nested}); err == nil {
		t.Fatal("invented a run")
	}
}
