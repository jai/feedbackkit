package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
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
	t.Setenv("REX_BLOCK", m.RexBlockID)
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })
	m.Status = state.StatusActive
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/cleanup" {
			t.Error("attempted to close a builder during its report")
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
	saved, err := state.Load(m.Dir)
	if err != nil || saved.Status != state.StatusDone || saved.ReportPending {
		t.Fatal("report not yet durable", saved, err)
	}
	if !strings.Contains(logs.String(), "window held: agent still in its reporting turn") {
		t.Fatal(logs.String())
	}
}

func TestShippedBuilderWindow(t *testing.T) {
	for _, name := range []string{"idle", "working", "blocked", "other process", "moved", "shared", "duplicate", "replaced", "coordinator", "orchestrator", "draft", "missing exit", "another holder", "dirty", "unpushed", "wrong branch", "preview", "resumed", "late holder", "late working", "duplicate claim", "active task", "claude", "agy", "unknown status", "replaced agent", "wrong session", "busy before enter"} {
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
			var reads int
			var box string
			var pastes, backspaces int
			if name == "draft" {
				box = "unsent"
			}
			if name == "duplicate claim" {
				other := issue14Run(t, filepath.Dir(m.Dir), "_other", time.Minute)
				other.RexWindowID = m.RexWindowID
				other.Status = state.StatusActive
				if err := state.Save(other); err != nil {
					t.Fatal(err)
				}
			}
			if name == "replaced agent" {
				m.ReportedPID = 321
				if err := state.Save(m); err != nil {
					t.Fatal(err)
				}
			}
			if name == "claude" || name == "agy" {
				m.Agent = name
				if err := state.Save(m); err != nil {
					t.Fatal(err)
				}
			}
			wantClose := name == "idle" || name == "claude"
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
						reads++
						if name == "active task" {
							return []byte(`{"records":[{"state":"idle"},{"id":"task","state":"working"}]}`), nil
						}
						status := "idle"
						if name == "unknown status" {
							status = "unknown"
						}
						if name == "busy before enter" && box == "/exit" {
							status = "working"
						}
						if name == "late working" && reads > 1 {
							status = "working"
						}
						if name == "working" || name == "blocked" {
							status = name
						}
						return []byte(fmt.Sprintf(`{"records":[{"state":%q}]}`, status)), nil
					}
					if exited {
						if name == "missing exit" {
							return []byte(`{}`), nil
						}
						return []byte(`{"last_exit":{"exit_code":0}}`), nil
					}
					if name == "other process" {
						return []byte(`{"foreground":{"pid":123,"name":"sh"}}`), nil
					}
					return []byte(fmt.Sprintf(`{"foreground":{"pid":123,"name":%q}}`, m.Agent)), nil
				case "capture":
					return []byte("› " + box), nil
				case "api":
					if !strings.Contains(string(stdin), "/exit") || (!wantClose && name != "missing exit" && name != "late holder" && name != "busy before enter") {
						t.Fatal("unsafe input")
					}
					pastes++
					box += "/exit"
					if name == "busy before enter" && pastes > 1 {
						t.Fatal("repeated paste")
					}
					return nil, nil
				case "send-key":
					if args[len(args)-1] == "backspace" {
						for _, key := range args[5:] {
							if key != "backspace" || len(box) == 0 {
								t.Fatal("unsafe undo", args)
							}
							box = box[:len(box)-1]
							backspaces++
						}
						return nil, nil
					}
					if box != "/exit" || args[len(args)-1] != "enter" {
						t.Fatal("unsafe submission", args)
					}
					box = ""
					exited = true
					return nil, nil
				}
				return nil, fmt.Errorf("unexpected command %v", args)
			}
			opts := issue14Options(filepath.Dir(m.Dir))
			shipped := time.Now().Add(time.Minute).UnixMilli()
			opts.CheckGit = func(context.Context, string) (bool, string) { return true, "clean" }
			opts.CheckBuilder = func(ctx context.Context, m state.RunManifest) error { return checkRexBuilder(ctx, rc, m) }
			opts.Windows = windowChecks(config.Config{RunsDir: opts.RunsDir}, rc, func(_ context.Context, run state.RunManifest, pid int) error {
				if exited {
					return nil
				}
				if name == "wrong session" {
					return checkOtherPIDs(run, "123 codex resume other\n", pid)
				}
				return checkOtherPIDs(run, "123 codex resume "+run.SessionID+"\n", pid)
			})
			opts.Windows.VerifyCommit = func(context.Context, state.RunManifest, string) error { return nil }
			opts.CloseWindow = rc.CloseWindow
			opts.DryRun = name == "preview"
			switch name {
			case "dirty", "unpushed":
				opts.CheckGit = func(context.Context, string) (bool, string) { return false, name }
			case "late holder":
				opts.CheckProcesses = func(context.Context, string) ([]int, error) {
					if exited {
						return []int{124}, nil
					}
					return []int{123}, nil
				}
			case "another holder":
				opts.CheckProcesses = func(context.Context, string) ([]int, error) { return []int{123, 124}, nil }
			case "wrong branch":
				opts.Windows.VerifyCommit = func(context.Context, state.RunManifest, string) error { return errors.New("not on main") }
			case "resumed":
				opts.CheckGit = func(context.Context, string) (bool, string) {
					m.Status = state.StatusActive
					if err := state.Save(m); err != nil {
						t.Fatal(err)
					}
					return true, "clean"
				}
			}
			// Exercise the same managed worker lookup as the serve sweep.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(worker.CleanupState{State: "active", Shipped: shipped})
			}))
			defer server.Close()
			cfg := config.Config{RunsDir: opts.RunsDir, WorkerURL: server.URL, RunnerToken: "test"}
			ds, err := sweepRuns(context.Background(), cfg, opts, new(string))
			if name == "preview" && (len(ds) != 1 || !strings.Contains(ds[0].Reason, "would send /exit then close window window") || len(ds[0].RemovedPaths) == 0) {
				t.Fatal(ds)
			}
			if name == "agy" && (len(ds) != 1 || !strings.Contains(ds[0].Reason, "does not support verified /exit")) {
				t.Fatal(ds)
			}
			saved, loadErr := state.Load(m.Dir)
			if loadErr != nil || (saved.ExitRequestedBlock != "") != exited {
				t.Fatal("exit intent must follow Enter", saved, loadErr)
			}
			if name == "busy before enter" && (pastes != 1 || backspaces != 5 || box != "") {
				t.Fatal("interrupted paste left input armed", pastes, backspaces, box)
			}
			if name == "busy before enter" && !strings.Contains(ds[0].Reason, "builder no longer idle") {
				t.Fatal(ds)
			}
			if name == "draft" && (pastes != 0 || backspaces != 0 || box != "unsent") {
				t.Fatal("existing draft changed", pastes, backspaces, box)
			}
			if wantClose {
				if _, stat := os.Stat(filepath.Join(m.Dir, "repo")); !os.IsNotExist(stat) {
					t.Fatal("checkout not cleaned after exit", stat)
				}
			}
			if err != nil || closed != wantClose || exited != (wantClose || name == "late holder" || name == "missing exit") {
				t.Fatalf("exit=%v close=%v: %+v %v", exited, closed, ds, err)
			}
		})
	}
}

func TestVerifyWindowCommit(t *testing.T) {
	oldGH := issueGitHub
	t.Cleanup(func() { issueGitHub = oldGH })
	issueGitHub = issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	m := shippedBuilder(t)
	for _, tc := range []struct {
		ref, status string
		verified    bool
	}{
		{m.PR, "ahead", true}, {m.PR, "identical", true}, {m.PR, "behind", false}, {m.PR, "diverged", false},
		{"https://github.com/other/repo/commit/1234567", "ahead", false}, {"", "ahead", false},
		{"https://github.com/owner/repo/pull/12", "ahead", true},
		{"https://github.com/owner/repo/pull/12/files", "ahead", true},
		{"https://github.com/owner/repo/pull/13", "ahead", false},
	} {
		m.PR = tc.ref
		lookup := func(repo, path string) ([]byte, error) {
			switch path {
			case "repos/owner/repo/compare/abcdef0123456789abcdef0123456789abcdef01...123456789abcdef0123456789abcdef012345678":
				return []byte(`{"status":"behind"}`), nil
			case "repos/owner/repo/pulls/13":
				return []byte(`{"merged":false}`), nil
			case "repos/owner/repo/pulls/12":
				return []byte(`{"merged":true,"merge_commit_sha":"123456789abcdef0123456789abcdef012345678","head":{"sha":"0123456789abcdef0123456789abcdef01234567"}}`), nil
			case "repos/owner/repo/compare/123456789abcdef0123456789abcdef012345678...main":
				return []byte(fmt.Sprintf(`{"status":%q}`, tc.status)), nil
			}
			t.Fatal("unexpected API path", path)
			return nil, nil
		}
		if tc.verified && strings.Contains(tc.ref, "/pull/") && verifyReportedRevision(context.Background(), m, "0123456789abcdef0123456789abcdef01234567", lookup) != nil {
			t.Error("rejected head of squash-merged PR")
		}
		if tc.verified && verifyReportedRevision(context.Background(), m, "abcdef0123456789abcdef0123456789abcdef01", lookup) == nil {
			t.Error("accepted newer checkout on side branch")
		}
		if err := verifyReportedRevision(context.Background(), m, "123456789abcdef0123456789abcdef012345678", lookup); (err == nil) != tc.verified {
			t.Errorf("%s %s: %v", tc.ref, tc.status, err)
		}
	}
}

func TestDoneReportPinsForegroundAgent(t *testing.T) {
	m := shippedBuilder(t)
	t.Setenv("REX_BLOCK", m.RexBlockID)
	rc := rex.NewClient("fake")
	rc.Exec = func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") != "block call -s session -b block process" {
			t.Fatal(args)
		}
		return []byte(`{"foreground":{"pid":123,"name":"codex"}}`), nil
	}
	if pid := reportingPID(context.Background(), rc, m); pid != 123 {
		t.Fatal(pid)
	}
	t.Setenv("REX_BLOCK", "other")
	if pid := reportingPID(context.Background(), rc, m); pid != 0 {
		t.Fatal(pid)
	}
}
