package reaper

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func isolateStrictGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_COUNT", "0")
}

func TestStrictGitCheckProtectsConfiguredFilters(t *testing.T) {
	isolateStrictGitConfig(t)
	for _, driver := range []string{"clean", "smudge", "process", "global", "conditional include"} {
		t.Run(driver, func(t *testing.T) {
			root := t.TempDir()
			repo := newRunWithCheckout(t, root, "repo")
			tips := make(verifiedOrigins)
			if clean, reason := tips.inspect(t.Context(), root, false); !clean {
				t.Fatalf("unfiltered checkout rejected: %s", reason)
			}

			switch driver {
			case "global":
				global := filepath.Join(t.TempDir(), "global.gitconfig")
				git(t, repo, "config", "--file", global, "filter.fixture.process", "cat")
				t.Setenv("GIT_CONFIG_GLOBAL", global)
			case "conditional include":
				physicalRepo, err := filepath.EvalSymlinks(repo)
				if err != nil {
					t.Fatal(err)
				}
				include := filepath.Join(t.TempDir(), "filters.gitconfig")
				git(t, repo, "config", "--file", include, "filter.fixture.clean", "cat")
				git(t, repo, "config", "includeIf.gitdir:"+physicalRepo+"/.path", include)
			default:
				git(t, repo, "config", "filter.fixture."+driver, "cat")
			}

			for _, localOnly := range []bool{false, true} {
				clean, reason := tips.inspect(t.Context(), root, localOnly)
				if clean || reason != "configured git filter: status not trustworthy" {
					t.Errorf("localOnly=%t: clean=%t, reason=%q", localOnly, clean, reason)
				}
			}
		})
	}
}

func TestIssue14ProtectAllLocalBranches(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	m := state.RunManifest{Summary: "reported", SessionID: "fixture-session-14", ChatID: "fb_0000000000000001", Status: state.StatusDone}
	m.Dir = filepath.Join(root, m.ChatID)
	writeRun(t, m, time.Now().Add(-48*time.Hour))
	repo := newRunWithCheckout(t, m.Dir, "repo")
	git(t, repo, "switch", "-c", "scratch")
	git(t, repo, "commit", "--allow-empty", "-m", "unpublished")
	git(t, repo, "switch", "main")
	if clean, reason := StrictGitCheck(context.Background(), m.Dir); clean || !strings.Contains(reason, "unpushed") {
		t.Fatalf("unsafe checkout: %t %s", clean, reason)
	}
	if err := os.WriteFile(filepath.Join(repo, "run.json"), []byte("work"), 0600); err != nil {
		t.Fatal(err)
	}
	if clean, reason := StrictGitCheck(context.Background(), m.Dir); clean || !strings.Contains(reason, "uncommitted") {
		t.Fatalf("nested run.json skipped: %t %s", clean, reason)
	}
}

func TestIssue14ProtectTagAndSharedWorktree(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	repo := newRunWithCheckout(t, root, "repo")
	git(t, repo, "switch", "--detach")
	git(t, repo, "commit", "--allow-empty", "-m", "tagged")
	git(t, repo, "tag", "draft")
	git(t, repo, "switch", "main")
	if clean, _ := StrictGitCheck(context.Background(), root); clean {
		t.Fatal("lost tagged work")
	}
	git(t, repo, "tag", "-d", "draft")
	if clean, reason := StrictGitCheck(context.Background(), root); !clean {
		t.Fatal(reason)
	}
	git(t, repo, "worktree", "add", "--detach", filepath.Join(t.TempDir(), "shared"))
	if clean, _ := StrictGitCheck(context.Background(), root); clean {
		t.Fatal("shared repository accepted")
	}
	bare := t.TempDir()
	git(t, bare, "init", "--bare", filepath.Join(bare, "local.git"))
	if clean, _ := StrictGitCheck(context.Background(), bare); clean {
		t.Fatal("bare repository accepted")
	}
}

func TestIssue14LateWorkPreventsRemoval(t *testing.T) {
	isolateStrictGitConfig(t)
	for _, status := range []state.RunStatus{state.StatusDone, state.StatusReaped} {
		for _, commit := range []bool{false, true} {
			root := t.TempDir()
			m := state.RunManifest{Summary: "reported", SessionID: "fixture-session-14", ChatID: "fb_0000000000000014", Status: status}
			m.Dir = filepath.Join(root, m.ChatID)
			writeRun(t, m, time.Now().Add(-48*time.Hour))
			repo := newRunWithCheckout(t, m.Dir, "repo")
			reads := 0
			opts := Options{RunsDir: root, CheckProcesses: func(context.Context, string) ([]int, error) { return nil, nil }, Check: func(context.Context, state.RunManifest) (int64, error) {
				reads++
				if reads == 2 {
					if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("new"), 0600); err != nil {
						t.Fatal(err)
					}
					if commit {
						git(t, repo, "commit", "-am", "new")
					}
				}
				return 0, nil
			}}
			ds, err := Sweep(context.Background(), opts)
			data, readErr := os.ReadFile(filepath.Join(repo, "a.txt"))
			if err != nil || len(ds) != 1 || ds[0].Complete || readErr != nil || string(data) != "new" {
				t.Fatalf("lost late work status=%s commit=%v decisions=%v err=%v", status, commit, ds, err)
			}
		}
	}
}
