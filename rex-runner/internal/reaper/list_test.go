package reaper

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPausedListingWalksSiblingsDeepAndLinkedCheckouts(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read-only Git inspection requires the macOS sandbox")
	}
	root := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	writePausedRun(t, root)
	main := newRunWithCheckout(t, root, "checkout")
	deep := filepath.Join(root, "build", "one", "two", "three", "four")
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	sibling := newRunWithCheckout(t, deep, "sibling")
	if err := os.WriteFile(filepath.Join(sibling, "local.txt"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "worktree")
	git(t, main, "worktree", "add", "-qb", "side", linked)
	if err := os.WriteFile(filepath.Join(linked, "a.txt"), []byte("stash me"), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, linked, "stash", "push", "-q")

	useEmptyHome(t)
	list := ListPaused(t.Context(), []string{filepath.Dir(root)}, false)
	row := listedFixtureRun(t, list, root)
	if len(row.Checkouts) != 3 || row.Decision != "protected" || row.GitState != "protected" {
		t.Fatalf("expected all three checkouts and protected work: %+v", row)
	}
	for _, c := range row.Checkouts {
		switch c.Path {
		case linked:
			if c.GitDir != "file" || c.Stashed == nil || !*c.Stashed {
				t.Fatalf("missed linked worktree stash: %+v", c)
			}
		case sibling:
			if c.Dirty == nil || !*c.Dirty {
				t.Fatalf("missed deep checkout changes: %+v", c)
			}
		}
	}
}

func TestPausedListingGitErrorsAreUnknown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read-only Git inspection requires the macOS sandbox")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	writePausedRun(t, root)
	newRunWithCheckout(t, root, "checkout")
	wrapper := t.TempDir()
	fake := "#!/bin/sh\nfor arg do\n case \"$arg\" in status|stash) exit 17;; esac\ndone\nexec \"$FIXTURE_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIXTURE_GIT", realGit)
	t.Setenv("PATH", wrapper+string(os.PathListSeparator)+os.Getenv("PATH"))

	useEmptyHome(t)
	row := listedFixtureRun(t, ListPaused(t.Context(), []string{filepath.Dir(root)}, false), root)
	if row.GitState != "unknown" || len(row.Checkouts) != 1 {
		t.Fatalf("Git failures must protect the run: %+v", row)
	}
	c := row.Checkouts[0]
	errs := strings.Join(c.Errors, "\n")
	if c.Dirty != nil || c.Stashed != nil || !strings.Contains(errs, "git status:") || !strings.Contains(errs, "git stash:") {
		t.Fatalf("expected unknown status and stash fields: %+v", c)
	}
}

// useEmptyHome keeps this Mac's own Git settings, such as the Git LFS filters, out of the listing.
// Call it after the fixture's commits, so that those still use the real home folder.
func useEmptyHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

func writePausedRun(t *testing.T, root string) {
	t.Helper()
	data := `{"app":"fixture","chat_id":"run","dir":` + strconv.Quote(root) + `}`
	if err := os.WriteFile(filepath.Join(root, "run.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func listedFixtureRun(t *testing.T, list PausedListing, dir string) ListedRun {
	t.Helper()
	for _, r := range list.Runs {
		if r.Dir == dir {
			return r
		}
	}
	t.Fatalf("run fixture missing: %+v", list)
	return ListedRun{}
}

func TestPausedListingInspectsControllerCopyFolderToo(t *testing.T) {
	indexRoot, checkoutRoot := t.TempDir(), t.TempDir()
	local, index := filepath.Join(checkoutRoot, "run"), filepath.Join(indexRoot, "copy")
	for _, dir := range []string{local, index} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writePausedRun(t, local)
	fixture, err := os.ReadFile(filepath.Join(local, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(index, "run.json"), fixture, 0600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(index, "retained")
	if err := os.MkdirAll(filepath.Join(sibling, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	list := ListPaused(t.Context(), []string{indexRoot, checkoutRoot}, false)
	row := listedFixtureRun(t, list, local)
	if len(list.Runs) != 1 || len(row.Sources) != 2 || len(row.Checkouts) != 1 ||
		row.Checkouts[0].Path != sibling || row.GitState != "unknown" {
		t.Fatalf("expected evidence for a broken checkout at the index path: %+v", list)
	}
}

func TestPausedListingLeavesSharedIndexUntouched(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read-only Git inspection requires the macOS sandbox")
	}
	root := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	writePausedRun(t, root)
	repo := newRunWithCheckout(t, root, "checkout")
	git(t, repo, "update-index", "--split-index")
	indices, err := filepath.Glob(filepath.Join(repo, ".git", "sharedindex.*"))
	if err != nil || len(indices) != 1 {
		t.Fatalf("expected a split index fixture: %v %v", indices, err)
	}
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(indices[0], at, at); err != nil {
		t.Fatal(err)
	}

	row := listedFixtureRun(t, ListPaused(t.Context(), []string{filepath.Dir(root)}, false), root)
	info, err := os.Stat(indices[0])
	if err != nil {
		t.Fatal(err)
	}
	if row.Decision != "protected" || !info.ModTime().Equal(at) {
		t.Fatalf("listing changed the shared index timestamp: %s, row %+v", info.ModTime(), row)
	}
}
