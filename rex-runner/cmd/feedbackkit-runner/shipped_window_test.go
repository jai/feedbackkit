package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func shippedBuilder(t *testing.T) state.RunManifest {
	t.Helper()
	m := issue14Run(t, t.TempDir(), "_fix", time.Minute)
	m.RexSessionID, m.RexWindowID, m.RexBlockID, m.RexWindowLabel = "session", "window", "block", m.ChatID
	m.Agent, m.Repo, m.PR = "codex", "owner/repo", "https://github.com/owner/repo/commit/123456789abcdef0123456789abcdef012345678"
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDoneReportChecksShippedWindow(t *testing.T) {
	m := shippedBuilder(t)
	m.Status = state.StatusActive
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	var checked atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/cleanup" {
			var req map[string]string
			if json.NewDecoder(r.Body).Decode(&req) == nil && req["run"] == m.ChatID {
				saved, err := state.Load(m.Dir)
				if err != nil || saved.Status != state.StatusDone || saved.ReportPending {
					t.Error("report not yet durable", saved, err)
				}
				checked.Store(true)
			}
			_ = json.NewEncoder(w).Encode(worker.CleanupState{State: "active", Shipped: time.Now().UnixMilli()})
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: filepath.Dir(m.Dir), WorkerURL: server.URL, RunnerToken: "test", RexBinary: filepath.Join(t.TempDir(), "no-rex")}
	if err := cmdReport(context.Background(), cfg, []string{"--chat", m.ChatID, "--status", "done", "--summary", "shipped"}); err != nil {
		t.Fatal(err)
	}
	if !checked.Load() {
		t.Fatal("done report left shipped window open without checking eligibility")
	}
}

func TestShippedBuilderWindow(t *testing.T) {
	for _, name := range []string{"idle", "working", "blocked", "other process", "moved", "shared", "duplicate", "replaced", "coordinator", "orchestrator"} {
		t.Run(name, func(t *testing.T) {
			m := shippedBuilder(t)
			session, label, blocks := "session", m.ChatID, `{"block_id":"block"}`
			switch name {
			case "moved":
				session = "other"
			case "coordinator", "orchestrator":
				label = name
			case "shared":
				blocks += `,{"block_id":"other"}`
			case "replaced":
				blocks = `{"block_id":"other"}`
			}
			windows := fmt.Sprintf(`{"window_id":"window","label":%q,"layers":[{"blocks":[%s]}]}`, label, blocks)
			if name == "duplicate" {
				windows += "," + windows
			}
			var exited, closed bool
			rc := rex.NewClient("fake")
			rc.Exec = func(_ context.Context, stdin []byte, _ string, args ...string) ([]byte, error) {
				switch args[0] {
				case "ls":
					return []byte(fmt.Sprintf(`{"sessions":[{"session_id":%q}]}`, session)), nil
				case "window":
					if args[1] == "ls" {
						return []byte(`{"windows":[` + windows + `]}`), nil
					}
					if !exited || closed || args[len(args)-1] != "window" {
						t.Fatal("unsafe close", args)
					}
					closed = true
					return nil, nil
				case "block":
					if args[len(args)-1] == "program_status" {
						status := "idle"
						if name == "working" || name == "blocked" {
							status = name
						}
						return []byte(fmt.Sprintf(`{"records":[{"state":%q}]}`, status)), nil
					}
					if exited {
						return []byte(`{"last_exit":{"exit_code":0}}`), nil
					}
					if name == "other process" {
						return []byte(`{"foreground":{"pid":123,"name":"sh"}}`), nil
					}
					return []byte(`{"foreground":{"pid":123,"name":"codex"}}`), nil
				case "capture":
					return []byte("› "), nil
				case "api":
					if !strings.Contains(string(stdin), "/exit") || name != "idle" {
						t.Fatal("unsafe input")
					}
					return nil, nil
				case "send-key":
					exited = true
					return nil, nil
				}
				return nil, fmt.Errorf("unexpected command %v", args)
			}
			opts := issue14Options(filepath.Dir(m.Dir))
			opts.Check = func(context.Context, state.RunManifest) (int64, error) {
				return time.Now().Add(time.Minute).UnixMilli(), nil
			}
			opts.CheckGit = func(context.Context, string) (bool, string) { return true, "clean" }
			opts.CheckBuilder = func(ctx context.Context, m state.RunManifest) error { return checkRexBuilder(ctx, rc, m) }
			opts.CloseWindow = rc.CloseWindow
			ds, err := reaper.Sweep(context.Background(), opts)
			if err != nil || closed != (name == "idle") || exited != (name == "idle") {
				t.Fatalf("exit=%v close=%v: %+v %v", exited, closed, ds, err)
			}
		})
	}
}
