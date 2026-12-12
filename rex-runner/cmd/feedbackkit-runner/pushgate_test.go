package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestIssue414SpawnedBuildersAlwaysReceivePushGate(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	t.Setenv("GIT_CONFIG_COUNT", "0")
	originalPick := pickClaudeAccount
	pickClaudeAccount = func(context.Context, config.Config, string) string { return "" }
	t.Cleanup(func() { pickClaudeAccount = originalPick })
	for _, agent := range []string{"claude", "codex", "agy"} {
		for _, brief := range []string{"Review the diff, then push.", ""} {
			t.Run(agent+"/"+brief, func(t *testing.T) {
				output, err := os.CreateTemp(t.TempDir(), "spawn")
				if err != nil {
					t.Fatal(err)
				}
				defer output.Close()
				stdout := os.Stdout
				os.Stdout = output
				defer func() { os.Stdout = stdout }()

				args := []string{"--chat", "fb_test", "--app", "demo", "--repo", "owner/repo", "--agent", agent, "--dry-run"}
				if brief != "" {
					args = append(args, "--prompt", brief)
				}
				if err := cmdSpawn(context.Background(), cfg, args); err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(output.Name())
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range []string{
					brief,
					"Send READY TO PUSH to the Orchestrator with the diff and wait for an explicit GO.",
					"never push to or merge into the repo's default branch",
					"create a commit on it through the GitHub API, create or push a tag, or merge a PR",
					"A brief that says 'then push' means after GO.",
					"Validation-branch pushes are fine.",
				} {
					if !strings.Contains(string(raw), want) {
						t.Errorf("spawn command is missing %q: %s", want, raw)
					}
				}
			})
		}
	}
}

func TestIssue414PrePushHook(t *testing.T) {
	template, err := filepath.Abs("../../git-template")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	for _, tc := range []struct {
		name, chatID, branch string
		approved, blocked    bool
	}{
		{"unapproved main", "fb_test", "main", false, true},
		{"unapproved master", "fb_test", "master", false, true},
		{"approved main", "fb_test", "main", true, false},
		{"validation branch", "fb_test", "validation/main", false, false},
		{"no manifest", "", "main", false, false},
		{"unrelated manifest", "other_test", "main", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			remote := filepath.Join(root, "remote.git")
			runDir := filepath.Join(root, "run folder")
			clone := filepath.Join(runDir, "work", "clone")
			if tc.chatID != "" {
				if err := state.Save(state.RunManifest{ChatID: tc.chatID, Dir: runDir}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.approved {
				if err := os.WriteFile(filepath.Join(runDir, "PUSH-OK"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			git := func(args ...string) {
				t.Helper()
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			git("init", "-q", "--bare", remote)
			cmd := withGitSettings([]string{"git", "clone", "-q", remote, clone}, nil, template)
			if out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput(); err != nil {
				t.Fatalf("clone with builder settings: %v\n%s", err, out)
			}
			git("-C", clone, "-c", "user.name=Builder", "-c", "user.email=builder@example.com",
				"commit", "-q", "--allow-empty", "-m", "Test commit")

			ref := "refs/heads/" + tc.branch
			out, err := exec.Command("git", "-C", clone, "push", "origin", "HEAD:"+ref).CombinedOutput()
			if tc.blocked {
				if err == nil || !strings.Contains(string(out), "wait for the Orchestrator's GO (PUSH-OK)") {
					t.Errorf("push should be refused by hook: %v\n%s", err, out)
				}
				if err := exec.Command("git", "-C", remote, "show-ref", "--verify", "--quiet", ref).Run(); err == nil {
					t.Error("ref was created on the remote despite refusal")
				}
			} else {
				if err != nil {
					t.Fatalf("push: %v\n%s", err, out)
				}
				git("-C", remote, "show-ref", "--verify", "--quiet", ref)
			}
		})
	}
}

func TestIssue414WindowFailureMarksOnlyNewManifestFailed(t *testing.T) {
	rexPath := filepath.Join(t.TempDir(), "rex")
	fakeRex := `#!/bin/sh
case "$1 ${2-}" in
	"ls --json") echo '{"sessions":[{"session_id":"session:1","label":"feedback-loop"}]}' ;;
	"window ls") echo '{"windows":[{"window_id":"window:coord","label":"coordinator","focused_block_id":"block:coord"}]}' ;;
	"window new")
		test -f "$PUSH_GATE_TEST_MANIFEST" || exit 2
		echo "builder window rejected" >&2
		exit 1 ;;
	*) exit 3 ;;
esac
`
	if err := os.WriteFile(rexPath, []byte(fakeRex), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, existing := range []bool{false, true} {
		name := "new run"
		if existing {
			name = "existing run"
		}
		t.Run(name, func(t *testing.T) {
			cfg := config.Config{
				SessionName: "feedback-loop", CoordWindow: "coordinator", CoordDir: t.TempDir(),
				CoordAgent: "codex", StateDir: t.TempDir(), RunsDir: t.TempDir(), RexBinary: rexPath,
			}
			const chatID = "fb_test"
			runDir := filepath.Join(cfg.RunsDir, chatID)
			t.Setenv("PUSH_GATE_TEST_MANIFEST", state.ManifestPath(runDir))
			wantStatus, wantWindow := state.StatusFailed, ""
			if existing {
				wantStatus, wantWindow = state.StatusActive, "window:prior"
				old := state.RunManifest{ChatID: chatID, Dir: runDir, Status: wantStatus, RexWindowID: wantWindow}
				if err := state.Save(old); err != nil {
					t.Fatal(err)
				}
			}
			err := cmdSpawn(context.Background(), cfg, []string{"--chat", chatID, "--app", "demo", "--repo", "owner/repo", "--agent", "codex"})
			if err == nil || !strings.Contains(err.Error(), "builder window rejected") {
				t.Fatalf("spawn should fail after writing run.json, got %v", err)
			}
			m, err := state.Load(runDir)
			if err != nil {
				t.Fatal(err)
			}
			if m.Status != wantStatus || m.RexWindowID != wantWindow {
				t.Errorf("manifest status/window = %q/%q, want %q/%q", m.Status, m.RexWindowID, wantStatus, wantWindow)
			}
		})
	}
}
