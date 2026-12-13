package reaper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestSweepProtectsDirtyAndActiveRunsAndReapsCleanIdle(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)

	saveWithTime := func(m state.RunManifest, updated time.Time) {
		m.CreatedAt = updated
		m.UpdatedAt = updated
		if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
	}

	dirClean := filepath.Join(runsDir, "fb-clean")
	dirDirty := filepath.Join(runsDir, "fb-dirty")
	dirActive := filepath.Join(runsDir, "fb-active")

	saveWithTime(state.RunManifest{
		Version: 1, ChatID: "fb-clean", Dir: dirClean, Status: state.StatusDone,
		RexSessionID: "session:1", RexWindowID: "window:clean",
	}, old)
	saveWithTime(state.RunManifest{
		Version: 1, ChatID: "fb-dirty", Dir: dirDirty, Status: state.StatusDone,
		RexSessionID: "session:1", RexWindowID: "window:dirty",
	}, old)
	saveWithTime(state.RunManifest{
		Version: 1, ChatID: "fb-active", Dir: dirActive, Status: state.StatusActive,
	}, old)

	var closed []string
	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir,
		TTL:     24 * time.Hour,
		Now:     now,
		CheckGit: func(_ context.Context, dir string) (bool, string) {
			if dir == dirDirty {
				return false, "uncommitted changes"
			}
			return true, "clean"
		},
		CloseWindow: func(_ context.Context, _, windowID string) error {
			closed = append(closed, windowID)
			return nil
		},
		StopProcesses: noProcesses,
	})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}

	got := map[string]string{}
	for _, d := range decisions {
		got[d.ChatID] = d.Action
	}
	if got["fb-clean"] != "reaped" || got["fb-dirty"] != "kept" || got["fb-active"] != "skipped" {
		t.Fatalf("unexpected decisions: %+v", got)
	}
	if len(closed) != 1 || closed[0] != "window:clean" {
		t.Fatalf("unexpected closed windows: %v", closed)
	}

	reapedM, _ := state.Load(dirClean)
	keptM, _ := state.Load(dirDirty)
	if reapedM.Status != state.StatusReaped {
		t.Fatalf("expected reaped status, got %s", reapedM.Status)
	}
	if keptM.Status != state.StatusKept || keptM.KeptReason != "uncommitted changes" {
		t.Fatalf("expected kept status, got %+v", keptM)
	}
}

func writeRun(t *testing.T, m state.RunManifest, updated time.Time, files ...string) {
	t.Helper()
	m.Version = 1
	m.CreatedAt = updated
	m.UpdatedAt = updated
	if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	for _, f := range files {
		p := filepath.Join(m.Dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSweepManagedRunRoot(t *testing.T) {
	const chat = "fixture-run"
	for _, tc := range []struct {
		name       string
		wantAction string
		wantReason string
	}{
		{"case variant", "reaped", "would remove payload"},
		{"symlink alias", "reaped", "would remove payload"},
		{"outside root", "skipped", "run folder is outside the configured runs root"},
		{"missing parent", "skipped", "cannot inspect run parent"},
		{"missing root", "skipped", "cannot inspect configured runs root"},
		{"wrong basename", "skipped", "run folder name does not match the chat ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "runs")
			dir := filepath.Join(root, chat)
			now := time.Now().UTC()
			writeRun(t, state.RunManifest{ChatID: chat, Dir: dir, Status: state.StatusDone, Summary: "reported"}, now.Add(-48*time.Hour), "payload")

			sweepRoot := root
			manifest := state.ManifestPath(dir)
			m, err := state.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "case variant":
				sweepRoot = filepath.Join(base, "Runs")
				if _, err := os.Stat(sweepRoot); os.IsNotExist(err) {
					t.Skip("fixture filesystem is case-sensitive")
				} else if err != nil {
					t.Fatal(err)
				}
			case "symlink alias":
				sweepRoot = filepath.Join(base, "alias")
				if err := os.Symlink(root, sweepRoot); err != nil {
					t.Fatal(err)
				}
			case "outside root":
				outside := filepath.Join(base, "outside")
				if err := os.Mkdir(outside, 0o755); err != nil {
					t.Fatal(err)
				}
				m.Dir = filepath.Join(outside, chat)
			case "missing parent":
				m.Dir = filepath.Join(base, "missing", chat)
			case "wrong basename":
				m.Dir = filepath.Join(root, "another-run")
			}
			if err := state.WriteAtomic(manifest, m); err != nil {
				t.Fatal(err)
			}

			decisions, err := Sweep(t.Context(), Options{
				RunsDir: sweepRoot,
				Now:     now,
				DryRun:  true,
				Match: func(state.RunManifest) bool {
					if tc.name == "missing root" {
						// ListAll already discovered the manifest.
						if err := os.Rename(root, filepath.Join(base, "moved")); err != nil {
							t.Fatal(err)
						}
					}
					return true
				},
				Check: func(context.Context, state.RunManifest) (int64, error) {
					if tc.wantAction == "skipped" {
						t.Error("refused run reached the cleanup authorization check")
					}
					return 0, nil
				},
				CheckProcesses: func(context.Context, string) ([]int, error) { return nil, nil },
			})
			if err != nil || len(decisions) != 1 || decisions[0].ChatID != chat ||
				decisions[0].Action != tc.wantAction || !strings.Contains(decisions[0].Reason, tc.wantReason) {
				t.Fatalf("decisions = %+v, err = %v, want %s with reason containing %q", decisions, err, tc.wantAction, tc.wantReason)
			}
		})
	}
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestSweepSkipsUnsafeRunsInBothModes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status state.RunStatus
		stuck  string
		pids   []int
		err    error
		reason string
	}{
		{"held", state.StatusDone, "", []int{42}, nil, "folder held by processes [42]"},
		{"held leftovers", state.StatusReaped, "", []int{42}, nil, "folder held by processes [42]"},
		{"check failed", state.StatusDone, "", nil, errors.New("unavailable"), "process check failed: unavailable"},
		{"active", state.StatusActive, "", nil, nil, "status is active"},
		{"stuck", state.StatusActive, "idle", nil, nil, "status is active"},
		{"blocked", state.StatusBlocked, "", nil, nil, "status is blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			now := time.Now().UTC()
			dir := filepath.Join(root, "fb-test")
			writeRun(t, state.RunManifest{ChatID: "fb-test", Dir: dir, Status: tc.status, StuckReason: tc.stuck,
				RexSessionID: "s", RexWindowID: "w"}, now.Add(-48*time.Hour), "repo/file")
			opts := Options{RunsDir: root, Now: now, DryRun: true,
				CheckProcesses: func(context.Context, string) ([]int, error) { return tc.pids, tc.err },
				CloseWindow:    func(context.Context, string, string) error { t.Error("closed window"); return nil },
				StopProcesses:  func(context.Context, string) error { t.Error("stopped processes"); return nil },
			}
			dry, err := Sweep(t.Context(), opts)
			if err != nil || len(dry) != 1 || dry[0].Action != "skipped" || !strings.HasSuffix(dry[0].Reason, tc.reason) {
				t.Errorf("dry run: %+v, %v", dry, err)
			}
			opts.DryRun = false
			real, err := Sweep(t.Context(), opts)
			if err != nil || !reflect.DeepEqual(dry, real) {
				t.Errorf("dry %+v, real %+v, err %v", dry, real, err)
			}
			m, err := state.Load(dir)
			if err != nil || m.Status != tc.status || !m.UpdatedAt.Equal(now.Add(-48*time.Hour)) || len(entryNames(t, dir)) != 2 {
				t.Error("changed skipped run")
			}
		})
	}
}

func TestSweepIncludesActiveRunsOnlyWhenRequestedAndEmptiesTheirFolders(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)

	stuck := filepath.Join(runsDir, "fb-stuck")
	failed := filepath.Join(runsDir, "fb-failed")
	working := filepath.Join(runsDir, "fb-working")
	dirty := filepath.Join(runsDir, "fb-dirty")
	writeRun(t, state.RunManifest{ChatID: "fb-stuck", Dir: stuck, Status: state.StatusActive,
		StuckReason: "the builder went done without reporting", RexSessionID: "s", RexWindowID: "w-stuck"}, old,
		"repo/README.md", "repo/node_modules/x/index.js")
	writeRun(t, state.RunManifest{ChatID: "fb-failed", Dir: failed, Status: state.StatusFailed,
		RexSessionID: "s", RexWindowID: "w-failed"}, old, "app/main.go")
	writeRun(t, state.RunManifest{ChatID: "fb-working", Dir: working, Status: state.StatusActive}, old, "repo/a.go")
	writeRun(t, state.RunManifest{ChatID: "fb-dirty", Dir: dirty, Status: state.StatusFailed,
		RexSessionID: "s", RexWindowID: "w-dirty"}, old, "repo/a.go")

	var closed []string
	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir, IncludeActive: true, CheckProcesses: noActiveProcesses,
		TTL: 24 * time.Hour,
		Now: now,
		CheckGit: func(_ context.Context, dir string) (bool, string) {
			if dir == dirty {
				return false, "repo: unpushed commits"
			}
			return true, "clean"
		},
		CloseWindow: func(_ context.Context, _, windowID string) error {
			closed = append(closed, windowID)
			return nil
		},
		StopProcesses: noProcesses,
	})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	got := map[string]string{}
	for _, d := range decisions {
		got[d.ChatID] = d.Action
	}
	want := map[string]string{"fb-stuck": "reaped", "fb-failed": "reaped", "fb-working": "reaped", "fb-dirty": "kept"}
	for id, action := range want {
		if got[id] != action {
			t.Fatalf("%s: got %q, want %q (all %+v)", id, got[id], action, got)
		}
	}
	if len(closed) != 2 {
		t.Fatalf("closed windows %v, want w-stuck and w-failed", closed)
	}
	for _, dir := range []string{stuck, failed, working} {
		if names := entryNames(t, dir); len(names) != 1 || names[0] != state.ManifestName {
			t.Fatalf("%s should hold only run.json, has %v", dir, names)
		}
		m, err := state.Load(dir)
		if err != nil || m.Status != state.StatusReaped || m.StuckReason != "" {
			t.Fatalf("%s manifest %+v, %v", dir, m, err)
		}
	}
	if names := entryNames(t, dirty); len(names) != 2 {
		t.Fatalf("dirty run folder changed: %v", names)
	}
}

func TestSweepEmptiesFoldersOfRunsReapedEarlierOnlyWhenClean(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	clean := filepath.Join(runsDir, "fb-old-clean")
	dirty := filepath.Join(runsDir, "fb-old-dirty")
	empty := filepath.Join(runsDir, "fb-old-empty")
	writeRun(t, state.RunManifest{ChatID: "fb-old-clean", Dir: clean, Status: state.StatusReaped}, now, "repo/a.go")
	writeRun(t, state.RunManifest{ChatID: "fb-old-dirty", Dir: dirty, Status: state.StatusReaped}, now, "repo/a.go")
	writeRun(t, state.RunManifest{ChatID: "fb-old-empty", Dir: empty, Status: state.StatusReaped}, now)

	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir,
		Now:     now,
		CheckGit: func(_ context.Context, dir string) (bool, string) {
			return dir != dirty, "repo: uncommitted changes"
		},
		StopProcesses: noProcesses,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range decisions {
		got[d.ChatID] = d.Action
	}
	if got["fb-old-clean"] != "wiped" || got["fb-old-dirty"] != "skipped" || got["fb-old-empty"] != "" {
		t.Fatalf("unexpected decisions: %+v", got)
	}
	if names := entryNames(t, clean); len(names) != 1 {
		t.Fatalf("clean reaped folder not emptied: %v", names)
	}
	if names := entryNames(t, dirty); len(names) != 2 {
		t.Fatalf("dirty reaped folder changed: %v", names)
	}
}

func TestSweepDryRunChangesNothing(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	dir := filepath.Join(runsDir, "fb-done")
	writeRun(t, state.RunManifest{ChatID: "fb-done", Dir: dir, Status: state.StatusDone,
		RexSessionID: "s", RexWindowID: "w"}, now.Add(-48*time.Hour), "repo/a.go")
	closed := 0
	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir, Now: now, DryRun: true,
		CheckGit:      func(context.Context, string) (bool, string) { return true, "clean" },
		CloseWindow:   func(context.Context, string, string) error { closed++; return nil },
		StopProcesses: func(context.Context, string) error { t.Fatal("dry run stopped processes"); return nil },
	})
	if err != nil || len(decisions) != 1 || decisions[0].Action != "reaped" {
		t.Fatalf("decisions %+v, %v", decisions, err)
	}
	if closed != 0 || len(entryNames(t, dir)) != 2 {
		t.Fatalf("dry run changed state: closed=%d entries=%v", closed, entryNames(t, dir))
	}
	if m, _ := state.Load(dir); m.Status != state.StatusDone {
		t.Fatalf("dry run changed status to %s", m.Status)
	}
}

func TestEmptyRunDirRefusesFoldersOutsideRunsDir(t *testing.T) {
	runsDir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := emptyRunDir(Options{RunsDir: runsDir}, outside); err == nil {
		t.Fatal("emptied a folder outside the runs folder")
	}
	if err := emptyRunDir(Options{RunsDir: runsDir}, runsDir); err == nil {
		t.Fatal("emptied the runs folder itself")
	}
	if len(entryNames(t, outside)) != 1 {
		t.Fatal("outside folder changed")
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// newRunWithCheckout makes runDir/name a clone of a bare origin with one pushed commit.
func newRunWithCheckout(t *testing.T, runDir, name string) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	git(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", origin)
	repo := filepath.Join(runDir, name)
	git(t, runDir, "clone", "-q", origin, repo)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "a")
	git(t, repo, "push", "-q", "origin", "HEAD:main")
	return repo
}

func TestDefaultGitCheckInspectsCheckoutsBelowTheRunFolder(t *testing.T) {
	ctx := context.Background()

	cleanRun := t.TempDir()
	newRunWithCheckout(t, cleanRun, "agent-pager")
	if clean, reason := DefaultGitCheck(ctx, cleanRun); !clean {
		t.Fatalf("pushed nested checkout reported dirty: %s", reason)
	}

	dirtyRun := t.TempDir()
	repo := newRunWithCheckout(t, dirtyRun, "repo")
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if clean, reason := DefaultGitCheck(ctx, dirtyRun); clean || !strings.Contains(reason, "repo: uncommitted") {
		t.Fatalf("nested uncommitted file: clean=%v reason=%q", clean, reason)
	}

	const chat = "fb_0123456789abcdef"
	commitOn := func(repo, branch, file string) {
		git(t, repo, "checkout", "-q", "-b", branch)
		if err := os.WriteFile(filepath.Join(repo, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", ".")
		git(t, repo, "commit", "-q", "-m", file)
		git(t, repo, "checkout", "-q", "main")
	}
	runWithManifest := func(created time.Time) string {
		dir := filepath.Join(t.TempDir(), chat+"_fix")
		writeRun(t, state.RunManifest{ChatID: chat + "_fix", Dir: dir, Status: state.StatusDone}, created)
		return dir
	}

	unpushedRun := runWithManifest(time.Now().Add(-time.Hour))
	repo = newRunWithCheckout(t, unpushedRun, "prhub")
	commitOn(repo, "ci/"+chat+"-app", "c.txt")
	if clean, reason := DefaultGitCheck(ctx, unpushedRun); clean || !strings.Contains(reason, "prhub: 1 unpushed") {
		t.Fatalf("unpushed commit on the run's branch: clean=%v reason=%q", clean, reason)
	}

	foreignRun := runWithManifest(time.Now().Add(-time.Hour))
	repo = newRunWithCheckout(t, foreignRun, "prhub")
	commitOn(repo, "jai/someone-elses-branch", "d.txt")
	if clean, reason := DefaultGitCheck(ctx, foreignRun); !clean {
		t.Fatalf("unpushed commit on a branch copied from the source repo counted: %s", reason)
	}

	rebasedRun := runWithManifest(time.Now().Add(-time.Hour))
	repo = newRunWithCheckout(t, rebasedRun, "agent-pager")
	commitOn(repo, chat, "e.txt")
	// The same change lands on origin's main under another hash, as a rebased push does.
	git(t, repo, "checkout", "-q", "-b", "landed", "main")
	git(t, repo, "cherry-pick", chat)
	git(t, repo, "push", "-q", "origin", "landed:main")
	git(t, repo, "checkout", "-q", "main")
	git(t, repo, "branch", "-q", "-D", "landed")
	if clean, reason := DefaultGitCheck(ctx, rebasedRun); !clean {
		t.Fatalf("commit that landed rebased counted as unpushed: %s", reason)
	}

	oldStashRun := runWithManifest(time.Now().Add(time.Hour))
	repo = newRunWithCheckout(t, oldStashRun, "feedbackkit")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "stash", "-q")
	if clean, reason := DefaultGitCheck(ctx, oldStashRun); !clean {
		t.Fatalf("stash older than the run counted: %s", reason)
	}

	noRepoRun := t.TempDir()
	if clean, _ := DefaultGitCheck(ctx, noRepoRun); !clean {
		t.Fatal("folder without checkouts reported dirty")
	}
}

func noProcesses(context.Context, string) error { return nil }

func TestSweepKeepsTheFolderWhenAProcessSurvives(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	dir := filepath.Join(runsDir, "fb-stubborn")
	writeRun(t, state.RunManifest{ChatID: "fb-stubborn", Dir: dir, Status: state.StatusDone}, now.Add(-48*time.Hour), "repo/a.go")
	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir, Now: now, StopHeld: true,
		CheckGit:       func(context.Context, string) (bool, string) { return true, "clean" },
		CheckProcesses: func(context.Context, string) ([]int, error) { return []int{42}, nil },
		StopProcesses:  func(context.Context, string) error { return errors.New("processes [42] still running in it") },
	})
	if err != nil || len(decisions) != 1 || !strings.Contains(decisions[0].Reason, "folder kept") {
		t.Fatalf("decisions %+v, %v", decisions, err)
	}
	if len(entryNames(t, dir)) != 2 {
		t.Fatal("folder emptied while a process was still in it")
	}
}

func TestDefaultStopProcessesEndsAProcessWorkingInTheFolder(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("sleep", "60")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if err := DefaultStopProcesses(context.Background(), dir); err != nil {
		t.Fatalf("stop: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("process still running")
	}
}

func noActiveProcesses(context.Context, string) ([]int, error) { return nil, nil }

func TestSweepNeverTouchesKeptOrActiveRuns(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-72 * time.Hour)

	keptDir := filepath.Join(runsDir, "fb-kept")
	activeDir := filepath.Join(runsDir, "fb-active")
	writeRun(t, state.RunManifest{
		ChatID: "fb-kept", Dir: keptDir, Status: state.StatusKept, KeptReason: "pinned by operator",
	}, old, "repo/main.go")
	writeRun(t, state.RunManifest{
		ChatID: "fb-active", Dir: activeDir, Status: state.StatusActive,
	}, old, "repo/main.go")

	gitChecked := 0
	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir,
		TTL:     24 * time.Hour,
		Now:     now,
		CheckGit: func(context.Context, string) (bool, string) {
			gitChecked++
			return true, "clean"
		},
		StopProcesses:  noProcesses,
		CheckProcesses: noActiveProcesses,
	})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if gitChecked != 0 {
		t.Fatalf("expected kept/active runs to skip git check, ran %d times", gitChecked)
	}
	got := map[string]string{}
	for _, d := range decisions {
		got[d.ChatID] = d.Action
	}
	if got["fb-kept"] != "skipped" || got["fb-active"] != "skipped" {
		t.Fatalf("unexpected decisions: %+v", got)
	}
	if len(entryNames(t, keptDir)) != 2 || len(entryNames(t, activeDir)) != 2 {
		t.Fatalf("kept or active folder was modified")
	}
	m, err := state.Load(keptDir)
	if err != nil || m.Status != state.StatusKept || !m.UpdatedAt.Equal(old) {
		t.Fatalf("kept manifest mutated: %+v, err=%v", m, err)
	}
}

func TestSweepPreservesProofMediaWhileDeletingCheckoutsAndBuildDirs(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	dir := filepath.Join(runsDir, "fb-proofs")
	writeRun(t, state.RunManifest{
		ChatID: "fb-proofs", Dir: dir, Status: state.StatusDone,
	}, now.Add(-48*time.Hour),
		"repo/main.go",
		"repo/.build/cache.bin",
		"worktree/README.md",
		"DerivedData/app.bin",
		"after-shot.png",
		"proofs/after.png",
		"proofs/demo.mp4",
		"proofs/run.xcresult/data.bin",
		"proofs/build.log",
		"shots/empty.log",
	)

	decisions, err := Sweep(context.Background(), Options{
		RunsDir:        runsDir,
		TTL:            24 * time.Hour,
		Now:            now,
		CheckGit:       func(context.Context, string) (bool, string) { return true, "clean" },
		StopProcesses:  noProcesses,
		CheckProcesses: noActiveProcesses,
	})
	if err != nil || len(decisions) != 1 || decisions[0].Action != "reaped" {
		t.Fatalf("decisions %+v, err=%v", decisions, err)
	}
	if decisions[0].BytesFreed <= 0 {
		t.Fatalf("expected BytesFreed > 0, got %d", decisions[0].BytesFreed)
	}
	// Heavy checkouts, build dirs, .xcresult bundles, and non-media folders are removed.
	for _, gone := range []string{"repo", "worktree", "DerivedData", "shots", "proofs/run.xcresult", "proofs/build.log"} {
		if _, statErr := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(statErr) {
			t.Fatalf("expected %s to be deleted, statErr=%v", gone, statErr)
		}
	}
	// run.json and proof media are preserved.
	for _, kept := range []string{"run.json", "after-shot.png", "proofs/after.png", "proofs/demo.mp4"} {
		if _, statErr := os.Stat(filepath.Join(dir, kept)); statErr != nil {
			t.Fatalf("expected %s to be preserved: %v", kept, statErr)
		}
	}
	// A follow-up sweep recognizes the run as already clean (no repeat wipe).
	again, err := Sweep(context.Background(), Options{
		RunsDir: runsDir,
		TTL:     24 * time.Hour,
		Now:     now,
		CheckGit: func(context.Context, string) (bool, string) {
			t.Fatal("already-clean reaped run checked git again")
			return true, "clean"
		},
		StopProcesses:  noProcesses,
		CheckProcesses: noActiveProcesses,
	})
	if err != nil || len(again) != 0 {
		t.Fatalf("expected no actions on follow-up sweep, got %+v, err=%v", again, err)
	}
}

func TestSweepRecordsReasonInRunJSONForDirtyReapedRun(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	dir := filepath.Join(runsDir, "fb-reaped-dirty")
	writeRun(t, state.RunManifest{
		ChatID: "fb-reaped-dirty", Dir: dir, Status: state.StatusReaped,
	}, now.Add(-48*time.Hour), "repo/a.go")

	decisions, err := Sweep(context.Background(), Options{
		RunsDir:        runsDir,
		Now:            now,
		CheckGit:       func(context.Context, string) (bool, string) { return false, "repo: 2 unpushed commit(s)" },
		StopProcesses:  noProcesses,
		CheckProcesses: noActiveProcesses,
	})
	if err != nil || len(decisions) != 1 || decisions[0].Action != "skipped" {
		t.Fatalf("decisions %+v, err=%v", decisions, err)
	}
	m, err := state.Load(dir)
	if err != nil || m.KeptReason != "repo: 2 unpushed commit(s)" {
		t.Fatalf("expected skip reason recorded in run.json, got %+v, err=%v", m, err)
	}
	if len(entryNames(t, dir)) != 2 {
		t.Fatal("dirty reaped folder should remain untouched")
	}
}

func TestSweepRefusesSymlinksEscapingRunsDir(t *testing.T) {
	runsDir := t.TempDir()
	outside := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)

	// Case 1: A symlinked run folder pointing outside RunsDir is refused.
	outsideRun := filepath.Join(outside, "real-outside")
	writeRun(t, state.RunManifest{
		ChatID: "fb-symlink-run", Dir: outsideRun, Status: state.StatusDone,
	}, old, "secret.txt")
	symlinkRun := filepath.Join(runsDir, "fb-symlink-run")
	if err := os.Symlink(outsideRun, symlinkRun); err != nil {
		t.Fatal(err)
	}
	if err := emptyRunDir(Options{RunsDir: runsDir}, symlinkRun); err == nil {
		t.Fatal("expected symlinked run folder to be refused")
	}
	if _, err := os.Stat(filepath.Join(outsideRun, "secret.txt")); err != nil {
		t.Fatalf("outside folder was damaged: %v", err)
	}

	// Case 2: A symlink inside a legitimate run folder removes only the symlink, never the target outside RunsDir.
	outsideTarget := filepath.Join(outside, "target-dir")
	if err := os.MkdirAll(outsideTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideTarget, "keep.txt"), []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	validRun := filepath.Join(runsDir, "fb-valid-with-link")
	writeRun(t, state.RunManifest{
		ChatID: "fb-valid-with-link", Dir: validRun, Status: state.StatusDone,
	}, old, "repo/a.go")
	if err := os.Symlink(outsideTarget, filepath.Join(validRun, "escape-link")); err != nil {
		t.Fatal(err)
	}
	if err := emptyRunDir(Options{RunsDir: runsDir}, validRun); err != nil {
		t.Fatalf("emptyRunDir valid run with child symlink: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(validRun, "escape-link")); !os.IsNotExist(err) {
		t.Fatal("expected child symlink to be unlinked")
	}
	if _, err := os.Stat(filepath.Join(outsideTarget, "keep.txt")); err != nil {
		t.Fatalf("outside symlink target was modified: %v", err)
	}
}

func TestSweepDryRunReportsRemovedPathsBytesAndProcessHold(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)

	cleanDir := filepath.Join(runsDir, "fb-dry-clean")
	heldDir := filepath.Join(runsDir, "fb-dry-held")
	writeRun(t, state.RunManifest{ChatID: "fb-dry-clean", Dir: cleanDir, Status: state.StatusDone}, old,
		"repo/big.bin", "proofs/after.png")
	if err := os.WriteFile(filepath.Join(cleanDir, "repo", "big.bin"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	writeRun(t, state.RunManifest{ChatID: "fb-dry-held", Dir: heldDir, Status: state.StatusDone}, old, "repo/a.go")

	decisions, err := Sweep(context.Background(), Options{
		RunsDir:  runsDir,
		TTL:      24 * time.Hour,
		Now:      now,
		DryRun:   true,
		CheckGit: func(context.Context, string) (bool, string) { return true, "clean" },
		CheckProcesses: func(_ context.Context, dir string) ([]int, error) {
			if dir == heldDir {
				return []int{4242}, nil
			}
			return nil, nil
		},
		StopProcesses: func(context.Context, string) error { t.Fatal("dry-run must not stop processes"); return nil },
	})
	if err != nil {
		t.Fatalf("dry-run sweep: %v", err)
	}
	byID := map[string]Decision{}
	for _, d := range decisions {
		byID[d.ChatID] = d
	}
	clean := byID["fb-dry-clean"]
	if clean.Action != "reaped" || clean.BytesFreed != 4096 || len(clean.RemovedPaths) != 1 || clean.RemovedPaths[0] != "repo" {
		t.Fatalf("unexpected dry-run clean decision: %+v", clean)
	}
	held := byID["fb-dry-held"]
	if held.Action != "skipped" || held.BytesFreed != 0 || !strings.Contains(held.Reason, "4242") {
		t.Fatalf("unexpected dry-run held decision: %+v", held)
	}
	// Nothing deleted during dry-run.
	if _, err := os.Stat(filepath.Join(cleanDir, "repo", "big.bin")); err != nil {
		t.Fatalf("dry-run deleted file: %v", err)
	}
}

func TestSweepBoundsProcessedRunsPerTick(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	for _, id := range []string{"fb-1", "fb-2", "fb-3", "fb-4", "fb-5"} {
		writeRun(t, state.RunManifest{
			ChatID: id, Dir: filepath.Join(runsDir, id), Status: state.StatusDone,
		}, old, "repo/a.go")
	}

	opts := Options{
		RunsDir:        runsDir,
		TTL:            24 * time.Hour,
		Now:            now,
		MaxRuns:        2,
		CheckGit:       func(context.Context, string) (bool, string) { return true, "clean" },
		StopProcesses:  noProcesses,
		CheckProcesses: noActiveProcesses,
	}
	first, err := Sweep(context.Background(), opts)
	if err != nil || len(first) != 2 {
		t.Fatalf("first bounded sweep: got %d decisions (%+v), err=%v", len(first), first, err)
	}
	second, err := Sweep(context.Background(), opts)
	if err != nil || len(second) != 2 {
		t.Fatalf("second bounded sweep: got %d decisions (%+v), err=%v", len(second), second, err)
	}
	third, err := Sweep(context.Background(), opts)
	if err != nil || len(third) != 1 {
		t.Fatalf("third bounded sweep: got %d decisions (%+v), err=%v", len(third), third, err)
	}
}

func TestServeSweepsAdvancePastHeldRuns(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	held := filepath.Join(root, "fb-held")
	writeRun(t, state.RunManifest{ChatID: "fb-held", Dir: held, Status: state.StatusDone}, now.Add(-25*time.Hour), "repo/file")
	writeRun(t, state.RunManifest{ChatID: "fb-free", Dir: filepath.Join(root, "fb-free"), Status: state.StatusStopped}, now.Add(-26*time.Hour), "repo/file")
	var cursor string
	opts := Options{RunsDir: root, Now: now, MaxRuns: 1, Cursor: &cursor,
		CheckProcesses: func(_ context.Context, dir string) ([]int, error) {
			if dir == held {
				return []int{42}, nil
			}
			return nil, nil
		},
		StopProcesses: func(context.Context, string) error { t.Fatal("automatic sweep stopped processes"); return nil },
	}
	for _, want := range []string{"skipped", "reaped"} {
		got, err := Sweep(t.Context(), opts)
		if err != nil || len(got) != 1 || got[0].Action != want {
			t.Fatalf("want %s, got %+v, %v", want, got, err)
		}
	}
}

func TestSweepProtectsNewHolderDuringGitCheck(t *testing.T) {
	for _, tc := range []struct {
		status state.RunStatus
		clean  bool
	}{
		{state.StatusDone, true}, {state.StatusDone, false}, {state.StatusReaped, false},
	} {
		root := t.TempDir()
		now := time.Now().UTC()
		dir := filepath.Join(root, "fb-test")
		writeRun(t, state.RunManifest{ChatID: "fb-test", Dir: dir, Status: tc.status, RexSessionID: "s", RexWindowID: "w"}, now.Add(-48*time.Hour), "repo/file")
		held := false
		got, err := Sweep(t.Context(), Options{RunsDir: root, Now: now,
			CheckGit: func(context.Context, string) (bool, string) { held = true; return tc.clean, "git result" },
			CheckProcesses: func(context.Context, string) ([]int, error) {
				if held {
					return []int{42}, nil
				}
				return nil, nil
			},
			CloseWindow:   func(context.Context, string, string) error { t.Fatal("closed window"); return nil },
			StopProcesses: func(context.Context, string) error { t.Fatal("stopped processes"); return nil },
		})
		if err != nil || len(got) != 1 || got[0].Action != "skipped" {
			t.Fatalf("%+v, %v", got, err)
		}
		if m, err := state.Load(dir); err != nil || m.Status != tc.status || m.KeptReason != "" {
			t.Fatalf("changed manifest: %+v, %v", m, err)
		}
	}
}

func TestSweepProtectsBuilderResumedDuringInspection(t *testing.T) {
	for _, dry := range []bool{true, false} {
		root := t.TempDir()
		now := time.Now().UTC()
		dir := filepath.Join(root, "fb-test")
		m := state.RunManifest{ChatID: "fb-test", Dir: dir, Status: state.StatusActive, RexSessionID: "s", RexWindowID: "w"}
		writeRun(t, m, now.Add(-48*time.Hour), "repo/file")
		got, err := Sweep(t.Context(), Options{RunsDir: root, Now: now, DryRun: dry, IncludeActive: true,
			CheckGit: func(context.Context, string) (bool, string) {
				if err := state.Save(m); err != nil {
					t.Fatal(err)
				}
				return true, "clean"
			},
			CheckProcesses: noActiveProcesses,
			CloseWindow:    func(context.Context, string, string) error { t.Fatal("closed resumed window"); return nil },
		})
		if err != nil || len(got) != 1 || got[0].Action != "skipped" || got[0].Reason != "run changed during inspection" {
			t.Fatalf("%+v, %v", got, err)
		}
		if after, err := state.Load(dir); err != nil || after.Status != state.StatusActive || len(entryNames(t, dir)) != 2 {
			t.Fatalf("changed run: %+v, %v", after, err)
		}
	}
}
