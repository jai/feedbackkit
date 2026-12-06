package reaper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func TestSweepReapsStuckActiveAndBlockedRunsAndEmptiesTheirFolders(t *testing.T) {
	runsDir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)

	stuck := filepath.Join(runsDir, "fb-stuck")
	blocked := filepath.Join(runsDir, "fb-blocked")
	working := filepath.Join(runsDir, "fb-working")
	dirty := filepath.Join(runsDir, "fb-dirty")
	writeRun(t, state.RunManifest{ChatID: "fb-stuck", Dir: stuck, Status: state.StatusActive,
		StuckReason: "the builder went done without reporting", RexSessionID: "s", RexWindowID: "w-stuck"}, old,
		"repo/README.md", "repo/node_modules/x/index.js")
	writeRun(t, state.RunManifest{ChatID: "fb-blocked", Dir: blocked, Status: state.StatusBlocked,
		RexSessionID: "s", RexWindowID: "w-blocked"}, old, "app/main.go")
	writeRun(t, state.RunManifest{ChatID: "fb-working", Dir: working, Status: state.StatusActive}, old, "repo/a.go")
	writeRun(t, state.RunManifest{ChatID: "fb-dirty", Dir: dirty, Status: state.StatusBlocked,
		RexSessionID: "s", RexWindowID: "w-dirty"}, old, "repo/a.go")

	var closed []string
	decisions, err := Sweep(context.Background(), Options{
		RunsDir: runsDir,
		TTL:     24 * time.Hour,
		Now:     now,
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
	want := map[string]string{"fb-stuck": "reaped", "fb-blocked": "reaped", "fb-working": "skipped", "fb-dirty": "kept"}
	for id, action := range want {
		if got[id] != action {
			t.Fatalf("%s: got %q, want %q (all %+v)", id, got[id], action, got)
		}
	}
	if len(closed) != 2 {
		t.Fatalf("closed windows %v, want w-stuck and w-blocked", closed)
	}
	for _, dir := range []string{stuck, blocked} {
		if names := entryNames(t, dir); len(names) != 1 || names[0] != state.ManifestName {
			t.Fatalf("%s should hold only run.json, has %v", dir, names)
		}
		m, err := state.Load(dir)
		if err != nil || m.Status != state.StatusReaped || m.StuckReason != "" {
			t.Fatalf("%s manifest %+v, %v", dir, m, err)
		}
	}
	if names := entryNames(t, working); len(names) != 2 {
		t.Fatalf("working run folder changed: %v", names)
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
		RunsDir: runsDir, Now: now,
		CheckGit:      func(context.Context, string) (bool, string) { return true, "clean" },
		StopProcesses: func(context.Context, string) error { return errors.New("processes [42] still running in it") },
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
