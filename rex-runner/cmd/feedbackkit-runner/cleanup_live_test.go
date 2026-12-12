package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestIssue14ProtectOrcaAndMovedRexPID(t *testing.T) {
	m := issue14Run(t, t.TempDir(), "_session", 48*time.Hour)
	m.RexBlockID = "builder-block-id"
	for _, command := range []string{
		"orca-sdk --resume " + m.SessionID,
		"rex --block " + m.RexBlockID,
		"agent --cwd " + filepath.Join(m.Dir, "repo"),
		"codex resume " + m.SessionID,
	} {
		if err := checkBuilderPIDs(m, "100 sleep\n456 "+command+"\n"); err == nil || !strings.Contains(err.Error(), "456") {
			t.Fatalf("missed live builder %v", err)
		}
	}
	if err := checkBuilderPIDs(m, "123 unrelated\n"); err != nil {
		t.Fatal(err)
	}
	if err := checkBuilderPIDs(m, "unreadable"); err == nil {
		t.Fatal("ambiguous process listing allowed")
	}
}

func TestIssue14ProtectRexForegroundUntilConfirmedExit(t *testing.T) {
	m := issue14Run(t, t.TempDir(), "_foreground", 48*time.Hour)
	m.RexSessionID, m.RexWindowID, m.RexBlockID = "session", "window", "block"
	for _, tc := range []struct {
		response string
		safe     bool
	}{
		{`{"foreground":{"name":"codex","pid":321}}`, false},
		{`{"foreground":{"name":"sh","pid":123},"last_exit":{"exit_code":0}}`, false},
		{`{}`, false},
		{"", false},
		{`{"last_exit":{"exit_code":0}}`, true},
	} {
		rc := rex.NewClient("rex")
		rc.Exec = func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "ls --json":
				return []byte(`{"sessions":[{"session_id":"session"}]}`), nil
			case "window ls -s session --json":
				return []byte(`{"windows":[{"window_id":"window","layers":[{"blocks":[{"block_id":"block"}]}]}]}`), nil
			case "block call -s session -b block process":
				if tc.response == "" {
					return nil, errors.New("offline")
				}
				return []byte(tc.response), nil
			default:
				return nil, fmt.Errorf("unexpected operation %v", args)
			}
		}
		if err := checkRexBuilder(context.Background(), rc, m); (err == nil) != tc.safe {
			t.Fatalf("unsafe Rex decision %s: %v", tc.response, err)
		}
	}
}

func TestIssue14ProtectLateSessionAndPendingReport(t *testing.T) {
	for _, scenario := range []string{"live", "pending", "resumed", "empty", "progress", "cwd"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			m := issue14Run(t, root, "_live", 45*24*time.Hour)
			if scenario == "progress" {
				m.Status = state.StatusActive
			}
			if scenario == "pending" {
				m.ReportPending = true
			}
			if scenario == "empty" {
				m.Status = state.StatusReaped
				if err := os.Remove(filepath.Join(m.Dir, "repo")); err != nil {
					t.Fatal(err)
				}
			}
			if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
				t.Fatal(err)
			}
			checks := 0
			opts := issue14Options(root)
			opts.CheckBuilder = func(context.Context, state.RunManifest) error {
				checks++
				if scenario == "live" || scenario == "empty" || (scenario == "resumed" && checks >= 2) {
					return errors.New("active session")
				}
				return nil
			}
			opts.Check = func(context.Context, state.RunManifest) (int64, error) { return 0, nil }
			opts.PurgeAt = time.Now().Add(-31 * 24 * time.Hour).UnixMilli()
			opts.StopHeld = true
			opts.IncludeActive = true
			if scenario == "cwd" {
				opts.CheckProcesses = func(context.Context, string) ([]int, error) { return []int{21}, nil }
			}
			opts.StopProcesses = func(context.Context, string) error { t.Fatal("stopped a live builder"); return nil }
			ds, err := reaper.Sweep(context.Background(), opts)
			if err != nil || len(ds) != 1 || ds[0].Complete || ds[0].Action != "skipped" {
				t.Fatalf("unexpected result %v %v", ds, err)
			}
			if scenario != "empty" {
				if _, err := os.Stat(filepath.Join(m.Dir, "repo")); err != nil {
					t.Fatal("removed protected checkout")
				}
			}
		})
	}
}

func TestIssue14MovedOrMissingRexBlock(t *testing.T) {
	m := issue14Run(t, t.TempDir(), "-moved", 48*time.Hour)
	if baseFeedbackChatID(m.ChatID) != issue14Chat {
		t.Fatal("eval and cleanup must share the base chat")
	}
	m.RexSessionID, m.RexWindowID, m.RexBlockID, m.SessionID = "old", "window", "block", ""
	for _, windows := range []string{`{"windows":[]}`, `{"windows":[{"window_id":"window","layers":[{"blocks":[{"block_id":"block"}]}]}]}`} {
		rc := rex.NewClient("rex")
		rc.Exec = func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "ls --json":
				return []byte(`{"sessions":[{"session_id":"other"}]}`), nil
			case "window ls -s other --json":
				return []byte(windows), nil
			default:
				t.Fatal("unexpected lookup")
				return nil, nil
			}
		}
		if err := checkRexBuilder(context.Background(), rc, m); err == nil {
			t.Fatal("lost track of Rex builder")
		}
	}
}
