package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

const testInventoryName = "cleanup-remote-inventory.json"

func writeRemoteInventoryFixture(t *testing.T, root, app, id string) {
	t.Helper()
	source := filepath.Join(root, id, "run.json")
	payload, err := json.Marshal(map[string]any{
		"version": 1, "checkout_host": "fixture-host", "source_root": root,
		"entries": []map[string]any{{"observed_at": time.Now().UTC(), "source": map[string]any{
			"path": source, "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			"app": app, "chat_id": id, "dir": filepath.Dir(source), "status": "done",
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, testInventoryName), payload, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestImportedCleanupRunStaysSeparateFromSamePathOnController(t *testing.T) {
	root := t.TempDir()
	local := issue14Run(t, root, "", 48*time.Hour)
	writeRemoteInventoryFixture(t, root, local.App, local.ChatID)
	var listing struct {
		Runs []struct {
			Dir, Decision string
			Host          string `json:"checkout_host"`
			GitState      string `json:"git_state"`
		}
	}
	if err := json.Unmarshal(cleanupListing(t, "--root", root), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Runs) != 2 {
		t.Fatalf("want separate host-local rows, got %+v", listing.Runs)
	}
	imported := listing.Runs[1]
	if imported.Dir != local.Dir || imported.Host != "fixture-host" || imported.Decision != "protected" || imported.GitState != "unknown" {
		t.Fatalf("invalid imported row: %+v", imported)
	}
}

func TestImportedCleanupRunIsReportedAndCannotDispatch(t *testing.T) {
	root := t.TempDir()
	m := issue14Run(t, root, "", 48*time.Hour)
	writeRemoteInventoryFixture(t, root, m.App, m.ChatID)
	opts := issue14Options(root)
	opts.Remote = func(_ context.Context, _ state.RunManifest, _ reaper.Options) (reaper.Decision, error) {
		t.Fatal("must not dispatch an imported run")
		return reaper.Decision{}, nil
	}
	opts.CheckGit = func(_ context.Context, _ string) (bool, string) {
		t.Fatal("must not inspect an overlapping local run")
		return false, ""
	}
	cfg := activeCleanupWorker(t)
	cfg.RunsDir = root
	ds, err := sweepRuns(t.Context(), cfg, opts, new(string))
	if err != nil || len(ds) != 2 || ds[0].Action != "skipped" || ds[1].Action != "skipped" {
		t.Fatalf("want remote and overlapping local holds; got %+v, %v", ds, err)
	}
	if _, err := os.Stat(filepath.Join(m.Dir, "repo")); err != nil {
		t.Fatal(err)
	}
}

func TestUnreadableCleanupInventoryAbortsBeforeInspection(t *testing.T) {
	root := t.TempDir()
	issue14Run(t, root, "", 48*time.Hour)
	if err := os.Symlink("missing", filepath.Join(root, testInventoryName)); err != nil {
		t.Fatal(err)
	}
	opts := issue14Options(root)
	opts.CheckGit = func(_ context.Context, _ string) (bool, string) {
		t.Fatal("must abort before inspection")
		return false, ""
	}
	cfg := activeCleanupWorker(t)
	if _, err := sweepRuns(t.Context(), cfg, opts, new(string)); err == nil {
		t.Fatal("run sweep proceeded without reading its remote inventory")
	}
}

func TestImportedCleanupRunPreventsAppChatPurgeAcknowledgment(t *testing.T) {
	root := t.TempDir()
	m := issue14Run(t, root, "_local", 60*24*time.Hour)
	writeRemoteInventoryFixture(t, root, m.App, issue14Chat+"_remote")
	inventory, err := reaper.ReadRemoteInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > 1 {
			http.Error(w, "unexpected Worker call", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, `{"requests":[{"app":%q,"chat":%q,"deleted":%d}]}`,
			m.App, issue14Chat, time.Now().Add(-40*24*time.Hour).UnixMilli())
	}))
	defer srv.Close()
	opts := issue14Options(root)
	opts.CheckGit = func(_ context.Context, _ string) (bool, string) {
		t.Error("an overlapping remote run must protect the purge group")
		return false, ""
	}
	ds, err := sweepPending(t.Context(), worker.NewClient(srv.URL, "token"), opts, new(string), inventory, t.Logf)
	if err != nil || len(ds) != 0 || calls.Load() != 1 {
		t.Fatalf("want one pending lookup and no ack; decisions=%+v calls=%d err=%v", ds, calls.Load(), err)
	}
	decisions := inventory.Decisions()
	if len(decisions) != 1 || decisions[0].RunID != issue14Chat+"_remote" || decisions[0].CheckoutHost != "fixture-host" {
		t.Fatalf("decision lost its checkout identity: %+v", decisions)
	}
	if remoteInventoryOverlaps(inventory, "another-app", issue14Chat, true) {
		t.Fatal("same chat in another app must stay independent")
	}
}
