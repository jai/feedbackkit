package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestWorkspaceFilingWaitsForCorrectThreadAndRetries(t *testing.T) {
	cfg := config.Config{RunsDir: t.TempDir(), StateDir: t.TempDir()}
	m := state.RunManifest{App: "demo", ChatID: "fb_test", Agent: "codex", Dir: filepath.Join(cfg.RunsDir, "run"), Status: state.StatusActive, RexBlockID: "block", CreatedAt: time.Now().UTC()}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	if queueFiling(cfg, m, "", m.Dir, t.Logf) != "" {
		t.Fatal("unconfigured app")
	}
	script := filepath.Join(cfg.StateDir, "adapter")
	t.Setenv("FIXTURE", cfg.StateDir)
	if err := os.WriteFile(script, []byte(`#!/bin/sh
set -eu
case "$1" in
 list) cat "$FIXTURE/threads";;
 add) cat >"$FIXTURE/member";;
 *) exit 2;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	w := workspaceConfig{Host: "worker", Apps: map[string]string{"demo": "Example Project"}, Command: []string{script}}
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), map[string]any{"workspace_filing": w}); err != nil {
		t.Fatal(err)
	}
	path := queueFiling(cfg, m, "", m.Dir, t.Logf)
	thread := workspaceThread{Host: w.Host, ID: "rex-codex:12345678-1234-1234-1234-123456789abc", Cwd: m.Dir, Started: m.CreatedAt}
	old := thread
	old.Started = old.Started.Add(-time.Hour)
	other := thread
	other.Cwd += "2"
	foreign := thread
	foreign.Host = "other"
	threads := []workspaceThread{old, other, foreign}
	save := func() {
		t.Helper()
		if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "threads"), threads); err != nil {
			t.Fatal(err)
		}
	}
	save()
	ctx := context.Background()
	if fileBuilder(ctx, cfg, path) == nil {
		t.Fatal("matched stale or unrelated thread")
	}
	threads = append(threads, thread)
	save()
	retryFilings(ctx, cfg)
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, "member"))
	var request map[string]string
	if err != nil || json.Unmarshal(raw, &request) != nil || request["method"] != "add" || request["workspace"] != "Example Project" || request["item"] != "thread:worker/"+thread.ID {
		t.Fatal(string(raw), err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("did not clear pending filing")
	}
	path = queueFiling(cfg, m, "", m.Dir, t.Logf)
	if err := cmdRelinquish([]string{"--run", m.Dir}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cfg.StateDir, "member")); err != nil {
		t.Fatal(err)
	}
	if err := fileBuilder(ctx, cfg, path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "member")); !os.IsNotExist(err) {
		t.Fatal("filed relinquished builder")
	}
}

// A filing whose run began before the thread list's window can never match, so it ends without asking for the list.
func TestWorkspaceFilingGivesUp(t *testing.T) {
	cfg := config.Config{RunsDir: t.TempDir(), StateDir: t.TempDir()}
	w := workspaceConfig{Host: "worker", Apps: map[string]string{"demo": "Example Project"}, Command: []string{filepath.Join(cfg.StateDir, "no-such-adapter")}}
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), map[string]any{"workspace_filing": w}); err != nil {
		t.Fatal(err)
	}
	for age, waits := range map[time.Duration]bool{time.Hour: true, filingGivesUpAfter + time.Minute: false} {
		m := state.RunManifest{App: "demo", ChatID: "fb_test", Agent: "codex", Dir: filepath.Join(cfg.RunsDir, age.String()), Status: state.StatusActive, RexBlockID: "block", CreatedAt: time.Now().Add(-age).UTC()}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}
		path := queueFiling(cfg, m, "", m.Dir, t.Logf)
		err := fileBuilder(context.Background(), cfg, path)
		_, statErr := os.Stat(path)
		if asked, kept := err != nil, statErr == nil; asked != waits || kept != waits {
			t.Fatalf("a filing %s old: asked for the list %t, still waits %t", age, asked, kept)
		}
	}
}
