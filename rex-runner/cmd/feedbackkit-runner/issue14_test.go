package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

const issue14Chat = "fb_0000000000000014"

func issue14Run(t *testing.T, root, suffix string, age time.Duration) state.RunManifest {
	t.Helper()
	id := issue14Chat + suffix
	at := time.Now().Add(-age).UTC()
	m := state.RunManifest{Summary: "reported", SessionID: "fixture-session-14", Version: 1, App: "demo", ChatID: id, Dir: filepath.Join(root, id), CreatedAt: at, UpdatedAt: at, Status: state.StatusDone}
	if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(m.Dir, "repo"), 0700); err != nil {
		t.Fatal(err)
	}
	return m
}

func issue14Options(root string) reaper.Options {
	return reaper.Options{
		RunsDir: root,
		CheckBuilder: func(_ context.Context, m state.RunManifest) error {
			return checkBuilderPIDs(m, "1 init\n")
		},
		CheckProcesses: func(context.Context, string) ([]int, error) { return nil, nil },
	}
}

func activeCleanupWorker(t *testing.T) config.Config {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"requests":[],"state":"active"}`))
	}))
	t.Cleanup(srv.Close)
	return config.Config{WorkerURL: srv.URL, RunnerToken: "token"}
}

func TestIssue73BuilderLookupFailsDuringInspection(t *testing.T) {
	root := t.TempDir()
	m := issue14Run(t, root, "", 48*time.Hour)
	opts := issue14Options(root)
	checks := 0
	opts.CheckBuilder = func(context.Context, state.RunManifest) error {
		checks++
		if checks == 1 {
			return nil
		}
		return errors.New("builder lookup failed")
	}
	cfg := activeCleanupWorker(t)
	ds, err := sweepRuns(t.Context(), cfg, opts, new(string))
	if err != nil || checks != 2 || len(ds) != 1 || ds[0].Action != "skipped" || ds[0].Reason != "builder lookup failed" {
		t.Fatalf("checks=%d decisions=%+v err=%v", checks, ds, err)
	}
	if _, err := os.Stat(filepath.Join(m.Dir, "repo")); err != nil {
		t.Fatal(err)
	}
}

func TestIssue73DefaultGuardsRejectMissingIdentity(t *testing.T) {
	root := t.TempDir()
	m := issue14Run(t, root, "", 48*time.Hour)
	m.SessionID = ""
	if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
		t.Fatal(err)
	}
	cfg := activeCleanupWorker(t)
	opts := issue14Options(root)
	opts.CheckBuilder = nil
	opts.DryRun = true
	ds, err := sweepRuns(t.Context(), cfg, opts, new(string))
	if err != nil || len(ds) != 1 || ds[0].Action != "skipped" || ds[0].Reason != "incomplete builder session identity" {
		t.Fatalf("local guard: %+v %v", ds, err)
	}
	remote := remoteReapRequest(m, opts).ReapV3.options(cfg, &workerConfig{})
	if remote.CheckBuilder == nil || remote.CheckBuilder(t.Context(), m) == nil {
		t.Fatal("remote guard did not reject missing identity")
	}
}

func TestIssue14UndoAndShipment(t *testing.T) {
	for _, tc := range []struct {
		name           string
		age            time.Duration
		initial, final string
		ship           bool
		remove         bool
	}{
		{"undo", 48 * time.Hour, "hold", "hold", false, false},
		{"deleted during inspection", 48 * time.Hour, "active", "hold", false, false},
		{"unverified", time.Minute, "active", "active", false, false},
		{"shipped", time.Minute, "active", "active", true, true},
		{"lookup failed", 48 * time.Hour, "error", "error", false, false},
		{"unknown", 48 * time.Hour, "unknown", "unknown", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			m := issue14Run(t, root, "-fix", tc.age)
			shipped := time.Now().UnixMilli()
			var reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["pending"] == true {
					_, _ = w.Write([]byte(`{"requests":[]}`))
					return
				}
				if body["chat"] != issue14Chat || body["run"] != m.ChatID || body["app"] != m.App || body["ack"] != nil {
					t.Error("wrong lookup", body)
				}
				result := tc.initial
				if reads.Add(1) > 1 {
					result = tc.final
				}
				if result == "error" {
					http.Error(w, "offline", 503)
					return
				}
				out := worker.CleanupState{State: result}
				if tc.ship {
					out.Shipped = shipped
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			cfg := config.Config{WorkerURL: srv.URL, RunnerToken: "token"}
			d, err := sweepRuns(context.Background(), cfg, issue14Options(root), new(string))
			_, stat := os.Stat(filepath.Join(m.Dir, "repo"))
			if err != nil || os.IsNotExist(stat) != tc.remove {
				t.Fatalf("unexpected removal %v %v %v", stat, d, err)
			}
		})
	}
}

func TestIssue14AckOnlyAfterAllRunsAndRetry(t *testing.T) {
	root := t.TempDir()
	local := issue14Run(t, root, "", 40*24*time.Hour)
	remote := issue14Run(t, root, "_remote", 40*24*time.Hour)
	remote.Host = "worker"
	if err := state.WriteAtomic(state.ManifestPath(remote.Dir), remote); err != nil {
		t.Fatal(err)
	}
	req := worker.CleanupRequest{App: local.App, Chat: local.ChatID, Deleted: time.Now().Add(-31 * 24 * time.Hour).UnixMilli()}
	var acks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runner/cleanup" || r.Header.Get("Authorization") != "Bearer token" {
			t.Error("unexpected request")
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		switch {
		case b["pending"] == true:
			if b["after"] == req.Chat {
				_, _ = w.Write([]byte(`{"requests":[]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": []worker.CleanupRequest{req}})
		case b["ack"] != nil:
			if b["ack"] != float64(req.Deleted) || b["chat"] != local.ChatID || b["app"] != local.App {
				t.Error("wrong ack", b)
			}
			if acks.Add(1) == 1 {
				http.Error(w, "lost ack", 503)
				return
			}
			_, _ = w.Write([]byte(`{"state":"acknowledged"}`))
		default:
			_ = json.NewEncoder(w).Encode(worker.CleanupState{State: "purged", Deleted: req.Deleted})
		}
	}))
	defer srv.Close()
	wc := worker.NewClient(srv.URL, "token")
	opts := issue14Options(root)
	opts.DryRun = true
	complete := false
	opts.Remote = func(_ context.Context, m state.RunManifest, o reaper.Options) (reaper.Decision, error) {
		if o.PurgeAt != req.Deleted || o.StopHeld || o.IncludeActive {
			t.Error("wrong remote request")
		}
		if complete && !o.DryRun && m.Status != state.StatusReaped {
			before := m
			m.Status = state.StatusReaped
			if err := state.SaveIfUnchanged(before, m); err != nil {
				t.Fatal(err)
			}
		}
		return reaper.Decision{ChatID: m.ChatID, Action: "reaped", Complete: complete}, nil
	}
	sweep := func(want int32, fail bool) {
		t.Helper()
		ds, err := sweepPending(context.Background(), wc, opts, new(string), reaper.RemoteInventory{}, t.Logf)
		if (err != nil) != fail || acks.Load() != want {
			t.Fatalf("acks=%d decisions=%v error=%v", acks.Load(), ds, err)
		}
	}
	sweep(0, false)
	if _, err := os.Stat(filepath.Join(local.Dir, "repo")); err != nil {
		t.Fatal("dry run changed repo")
	}
	opts.DryRun = false
	sweep(0, false)
	if _, err := os.Stat(filepath.Join(local.Dir, "repo")); !os.IsNotExist(err) {
		t.Fatal("clean checkout survived")
	}
	complete = true
	sweep(1, true)
	sweep(2, false)
	if _, err := os.Stat(filepath.Join(remote.Dir, "repo")); err != nil {
		t.Fatal("touched controller index")
	}
}

func TestIssue72EarlyPurgeChecksForUnpushedWorkBeforeAcknowledging(t *testing.T) {
	root := t.TempDir()
	run := issue14Run(t, root, "", 48*time.Hour)
	req := worker.CleanupRequest{App: run.App, Chat: run.ChatID, Deleted: time.Now().Add(-time.Minute).UnixMilli()}
	var acks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case body["pending"] == true:
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": []worker.CleanupRequest{req}})
		case body["ack"] != nil:
			if body["ack"] != float64(req.Deleted) || body["chat"] != req.Chat || body["app"] != req.App {
				t.Error("wrong acknowledgement", body)
			}
			acks.Add(1)
			_, _ = w.Write([]byte(`{"state":"acknowledged"}`))
		default:
			_ = json.NewEncoder(w).Encode(worker.CleanupState{State: "purged", Deleted: req.Deleted})
		}
	}))
	defer srv.Close()

	opts := issue14Options(root)
	clean := false
	opts.CheckGit = func(_ context.Context, dir string) (bool, string) {
		if dir != run.Dir {
			t.Fatalf("unexpected checkout inspection: %s", dir)
		}
		return clean, "unpushed work"
	}
	wc := worker.NewClient(srv.URL, "token")
	decisions, err := sweepPending(context.Background(), wc, opts, new(string), reaper.RemoteInventory{}, t.Logf)
	if err != nil || acks.Load() != 0 || len(decisions) != 1 || decisions[0].Reason != "unpushed work" {
		t.Fatalf("unpushed checkout was not protected: decisions=%v acks=%d error=%v", decisions, acks.Load(), err)
	}
	checkout := filepath.Join(run.Dir, "repo")
	if _, err := os.Stat(checkout); err != nil {
		t.Fatal(err)
	}
	clean = true
	decisions, err = sweepPending(context.Background(), wc, opts, new(string), reaper.RemoteInventory{}, t.Logf)
	if err != nil || acks.Load() != 1 || len(decisions) != 1 || !decisions[0].Complete {
		t.Fatalf("clean checkout was not reclaimed: decisions=%v acks=%d error=%v", decisions, acks.Load(), err)
	}
	if _, err := os.Stat(checkout); !os.IsNotExist(err) {
		t.Fatalf("clean checkout still exists: %v", err)
	}
}

func TestIssue14RefusePendingSibling(t *testing.T) {
	root := t.TempDir()
	m := issue14Run(t, root, "", 40*24*time.Hour)
	req := worker.CleanupRequest{App: m.App, Chat: m.ChatID, Deleted: time.Now().Add(-31 * 24 * time.Hour).UnixMilli()}
	group := map[string]state.RunManifest{m.ChatID: m}
	if err := checkGroup(root, req, group, false); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"_new", "-new"} {
		dir := filepath.Join(root, m.ChatID+suffix)
		if err := state.WriteAtomic(filepath.Join(dir, pendingFile), pendingDispatch{}); err != nil {
			t.Fatal(err)
		}
		if err := checkGroup(root, req, group, false); err == nil {
			t.Fatal("pending dispatch ignored")
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIssue14RemoteMustRecheckAfterInspection(t *testing.T) {
	root := t.TempDir()
	m := issue14Run(t, root, "_remote", 48*time.Hour)
	m.Host = "worker"
	m.RexBlockID = "block"
	if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
		t.Fatal(err)
	}
	var deleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deleted.Load() {
			_, _ = w.Write([]byte(`{"state":"hold"}`))
			return
		}
		_, _ = w.Write([]byte(`{"state":"active"}`))
	}))
	defer srv.Close()
	cfg := config.Config{RunsDir: root, WorkerURL: srv.URL, RunnerToken: "token"}
	req := remoteReapRequest(m, issue14Options(root)).ReapV3
	if err := authorizeRemote(context.Background(), cfg, *req); err != nil {
		t.Fatal(err)
	}
	deleted.Store(true)
	if err := authorizeRemote(context.Background(), cfg, *req); err == nil {
		t.Fatal("allowed during undo")
	}
	deleted.Store(false)
	req.Block = "new-owner"
	if err := authorizeRemote(context.Background(), cfg, *req); err == nil {
		t.Fatal("wrong remote block")
	}
}

func TestIssue14DryRunListsAllPendingChatsWithoutAck(t *testing.T) {
	root := t.TempDir()
	deleted := time.Now().Add(-31 * 24 * time.Hour).UnixMilli()
	ids := []string{issue14Chat, "fb_0000000000000015", "fb_0000000000000016"}
	for _, id := range ids {
		dir := filepath.Join(root, id)
		at := time.Now().Add(-40 * 24 * time.Hour).UTC()
		m := state.RunManifest{Summary: "reported", SessionID: "fixture-session-14", Version: 1, App: "demo", ChatID: id, Dir: dir, CreatedAt: at, UpdatedAt: at, Status: state.StatusDone}
		if err := state.WriteAtomic(state.ManifestPath(dir), m); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "repo"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body["ack"] != nil {
			t.Error("preview sent an acknowledgement")
		}
		if body["pending"] == true {
			after, _ := body["after"].(string)
			var requests []worker.CleanupRequest
			for _, id := range ids {
				if id > after && len(requests) < 2 {
					requests = append(requests, worker.CleanupRequest{Chat: id, App: "demo", Deleted: deleted})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": requests})
			return
		}
		_ = json.NewEncoder(w).Encode(worker.CleanupState{State: "purged", Deleted: deleted})
	}))
	defer srv.Close()
	cfg := config.Config{WorkerURL: srv.URL, RunnerToken: "token"}
	opts := issue14Options(root)
	opts.DryRun = true
	ds, err := sweepRuns(context.Background(), cfg, opts, new(string))
	if err != nil || len(ds) != len(ids) {
		t.Fatalf("incomplete preview %v %v", ds, err)
	}
	for _, d := range ds {
		dir := filepath.Join(root, d.ChatID)
		m, err := state.Load(dir)
		if err != nil || m.Status != state.StatusDone || d.Complete || len(d.RemovedPaths) != 1 || d.RemovedPaths[0] != "repo" {
			t.Fatalf("incorrect preview %+v %v", d, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "repo")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIssue14UnreportedBuilderInUse(t *testing.T) {
	for _, status := range []state.RunStatus{state.StatusActive, state.StatusDone, state.StatusFailed, state.StatusStopped, state.StatusReaped} {
		root := t.TempDir()
		m := issue14Run(t, root, "", 45*24*time.Hour)
		m.Status, m.Summary = status, ""
		if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
			t.Fatal(err)
		}
		opts := issue14Options(root)
		opts.IncludeActive, opts.StopHeld, opts.DryRun = true, true, true
		opts.Check = func(context.Context, state.RunManifest) (int64, error) { return time.Now().UnixMilli(), nil }
		ds, err := reaper.Sweep(context.Background(), opts)
		if err != nil || len(ds) != 1 || ds[0].Action != "skipped" {
			t.Fatalf("unreported %s eligible: %+v %v", status, ds, err)
		}
	}
}
