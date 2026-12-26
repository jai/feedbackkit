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

const hostChat = "fb_0123456789abcdef"

func hostOptions(root string) Options {
	return Options{
		RunsDir: root, CheckoutHost: true,
		CheckProcesses: noActiveProcesses,
		Check:          func(context.Context, state.RunManifest) (int64, error) { return 0, nil },
	}
}

func hostRun(t *testing.T, root, folder string, status state.RunStatus, kept string) (state.RunManifest, string) {
	t.Helper()
	m := state.RunManifest{
		Summary: "reported", SessionID: "s", ChatID: hostChat, App: "app", Status: status, KeptReason: kept,
		Dir: filepath.Join(root, folder),
	}
	writeRun(t, m, time.Now().Add(-48*time.Hour))
	return m, newRunWithCheckout(t, m.Dir, "repo")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func sweepOne(t *testing.T, opts Options) Decision {
	t.Helper()
	ds, err := Sweep(t.Context(), opts)
	if err != nil || len(ds) != 1 {
		t.Fatalf("decisions=%+v err=%v", ds, err)
	}
	return ds[0]
}

func TestCheckoutHostReapsKeptAndFollowUpRunsOnceTheirWorkIsPushed(t *testing.T) {
	isolateStrictGitConfig(t)
	for _, tc := range []struct {
		name, folder string
		status       state.RunStatus
		kept         string
		reaped       bool
	}{
		{"kept by the cleaner", hostChat, state.StatusKept, "repo: 1 unpushed commit(s)", true},
		{"follow-up with the bare chat ID", hostChat + "_metrics", state.StatusDone, "", true},
		{"kept without a cleaner reason", hostChat, state.StatusKept, "", false},
		{"active", hostChat, state.StatusActive, "", false},
		{"blocked", hostChat, state.StatusBlocked, "", false},
		{"unrelated folder", "fb_fedcba9876543210_x", state.StatusDone, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			_, repo := hostRun(t, root, tc.folder, tc.status, tc.kept)

			controller := hostOptions(root)
			controller.CheckoutHost = false
			if d := sweepOne(t, controller); d.Action != "skipped" || !exists(repo) {
				t.Fatalf("controller sweep changed: %+v", d)
			}
			d := sweepOne(t, hostOptions(root))
			if got := d.Action == "reaped"; got != tc.reaped || exists(repo) == tc.reaped || d.RunID != tc.folder {
				t.Fatalf("reaped=%t want %t: %+v", got, tc.reaped, d)
			}
		})
	}
}

func TestCheckoutHostKeepsUnpushedWorkOfKeptRuns(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	m, repo := hostRun(t, root, hostChat, state.StatusKept, "repo: 1 unpushed commit(s)")
	git(t, repo, "commit", "--allow-empty", "-m", "only here")
	d := sweepOne(t, hostOptions(root))
	after, err := state.Load(m.Dir)
	if d.Action != "kept" || !exists(repo) || err != nil || after != mustLoadStatus(t, m, state.StatusKept) {
		t.Fatalf("decision=%+v manifest=%+v err=%v", d, after, err)
	}
}

func mustLoadStatus(t *testing.T, m state.RunManifest, want state.RunStatus) state.RunManifest {
	t.Helper()
	got, err := state.Load(m.Dir)
	if err != nil || got.Status != want {
		t.Fatalf("status=%s want %s err=%v", got.Status, want, err)
	}
	return got
}

func TestCheckoutHostLeavesFilesThatGitDoesNotHold(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	m, repo := hostRun(t, root, hostChat, state.StatusDone, "")
	secretRepo := newRunWithCheckout(t, m.Dir, "with-env")
	for _, r := range []string{repo, secretRepo} {
		write(t, filepath.Join(r, ".git", "info", "exclude"), "node_modules/\n.env\n")
		write(t, filepath.Join(r, "node_modules", "x", "index.js"), "x")
	}
	write(t, filepath.Join(secretRepo, ".env"), "KEY=1")
	write(t, filepath.Join(m.Dir, "notes", "findings.md"), "found it")
	write(t, filepath.Join(m.Dir, "logs", ".DS_Store"), "x")

	recorded := map[string][]UnsavedFile{}
	opts := hostOptions(root)
	opts.RecordUnsaved = func(run string, files []UnsavedFile) error { recorded[run] = files; return nil }

	d := sweepOne(t, opts)
	if d.Action != "reaped" || exists(repo) || exists(filepath.Join(m.Dir, "logs")) {
		t.Fatalf("saved entries stay: %+v", d)
	}
	if !exists(filepath.Join(secretRepo, ".env")) || !exists(filepath.Join(secretRepo, "a.txt")) ||
		!exists(filepath.Join(m.Dir, "notes", "findings.md")) {
		t.Fatalf("lost an unsaved file: %+v", d)
	}
	want := []UnsavedFile{{"notes/findings.md", 8}, {"with-env/.env", 5}}
	if got := recorded[hostChat]; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("recorded %+v want %+v", got, want)
	}
	// The next sweep finds only the leftovers it must not touch.
	if d := sweepOne(t, opts); d.Action != "skipped" || !strings.Contains(d.Reason, "not in Git") {
		t.Fatalf("second sweep: %+v", d)
	}
}

func TestCheckoutHostStopsWhenAnUnsavedFileAppearsLate(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	m, repo := hostRun(t, root, hostChat, state.StatusDone, "")
	write(t, filepath.Join(repo, ".git", "info", "exclude"), ".env\n")
	reads := 0
	opts := hostOptions(root)
	opts.Check = func(context.Context, state.RunManifest) (int64, error) {
		if reads++; reads == 2 {
			write(t, filepath.Join(repo, ".env"), "late")
		}
		return 0, nil
	}
	if d := sweepOne(t, opts); d.Complete || !exists(filepath.Join(m.Dir, "repo", ".env")) {
		t.Fatalf("lost a late file: %+v", d)
	}
}

func TestCheckoutHostHonorsTheDeleteLock(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	_, repo := hostRun(t, root, hostChat, state.StatusDone, "")
	opts := hostOptions(root)
	opts.LockDir = filepath.Join(t.TempDir(), "delete.lock")
	if err := os.Mkdir(opts.LockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if d := sweepOne(t, opts); !strings.Contains(d.Reason, "delete lock") || !exists(repo) || !exists(opts.LockDir) {
		t.Fatalf("ignored another cleaner's lock: %+v", d)
	}
	if err := os.Remove(opts.LockDir); err != nil {
		t.Fatal(err)
	}
	if d := sweepOne(t, opts); d.Action != "wiped" || exists(repo) || exists(opts.LockDir) {
		t.Fatalf("did not clean after the lock was free: %+v", d)
	}
}

func TestCheckoutHostDryRunChangesNothing(t *testing.T) {
	isolateStrictGitConfig(t)
	root := t.TempDir()
	m, repo := hostRun(t, root, hostChat+"_x", state.StatusKept, "repo: uncommitted changes")
	opts := hostOptions(root)
	opts.DryRun = true
	if d := sweepOne(t, opts); d.Action != "reaped" || !strings.Contains(d.Reason, "would remove repo") {
		t.Fatalf("dry run: %+v", d)
	}
	mustLoadStatus(t, m, state.StatusKept)
	if !exists(repo) {
		t.Fatal("dry run removed the checkout")
	}
}

func TestCheckoutHostAcceptsAFilterThatNoFileUses(t *testing.T) {
	isolateStrictGitConfig(t)
	for _, used := range []bool{false, true} {
		root := t.TempDir()
		_, repo := hostRun(t, root, hostChat, state.StatusDone, "")
		if used {
			write(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=fixture\n")
			git(t, repo, "add", ".gitattributes")
			git(t, repo, "commit", "-q", "-m", "attributes")
			git(t, repo, "push", "-q", "origin", "HEAD:main")
		}
		git(t, repo, "config", "filter.fixture.process", "cat")
		controller := hostOptions(root)
		controller.CheckoutHost = false
		if d := sweepOne(t, controller); d.Action != "kept" || !exists(repo) {
			t.Fatalf("used=%t: controller sweep changed: %+v", used, d)
		}
		if d := sweepOne(t, hostOptions(root)); (d.Action == "reaped") == used || exists(repo) != used {
			t.Fatalf("used=%t: %+v", used, d)
		}
	}
}
