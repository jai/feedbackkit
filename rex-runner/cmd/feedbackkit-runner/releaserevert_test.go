package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
)

// All repos, names and texts here are made up.

// fakeHistory stands in for GitHub's compare and release lists: each tag (and the default branch, main) holds its
// own list of commits, oldest first.
type fakeHistory struct {
	repo    string
	commits []issues.CommitInfo            // oldest first
	tags    map[string][]issues.CommitInfo // tag or branch → the commits it holds
	order   []string                       // releases, oldest first
}

func (h *fakeHistory) commit(gh *issuestest.GitHub, sha, at, message string, refs bool) {
	c := issues.CommitInfo{Repo: h.repo, SHA: sha, Date: at, Message: message}
	h.commits = append(h.commits, c)
	if refs {
		gh.AddCommit(c, h.repo+"#1")
	}
	gh.AddBranchCommit(c)
}

// release tags every commit so far as tag.
func (h *fakeHistory) release(tag string) {
	h.tags[tag] = slices.Clone(h.commits)
	h.order = append(h.order, tag)
}

func (h *fakeHistory) api(t *testing.T) {
	t.Helper()
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		if path == "repos/"+h.repo+"/releases?per_page=100" {
			var rels []map[string]string
			for i, tag := range h.order {
				rels = append(rels, map[string]string{"tag_name": tag, "html_url": "https://github.com/" + h.repo + "/releases/tag/" + tag, "published_at": fmt.Sprintf("2026-03-09T%02d:00:00Z", 12+2*i)})
			}
			return json.Marshal(rels)
		}
		rest, ok := strings.CutPrefix(path, "repos/"+h.repo+"/compare/")
		if !ok {
			return []byte(`{}`), nil
		}
		basehead, query, _ := strings.Cut(rest, "?")
		base, head, _ := strings.Cut(basehead, "...")
		list, ok := h.tags[head]
		if !ok {
			return []byte(`{}`), nil
		}
		at := slices.IndexFunc(list, func(c issues.CommitInfo) bool { return c.SHA == base })
		if at < 0 {
			return []byte(`{"status":"diverged","total_commits":0,"commits":[]}`), nil
		}
		type entry struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		}
		var after []entry
		for _, c := range list[at+1:] {
			e := entry{SHA: c.SHA}
			e.Commit.Message = c.Message
			after = append(after, e)
		}
		status := "ahead"
		if len(after) == 0 {
			status = "identical"
		}
		out := map[string]any{"status": status, "total_commits": len(after)}
		if query != "" {
			out["commits"] = after // only the paged read is asked for the list
		}
		return json.Marshal(out)
	}
}

func revertSetup(t *testing.T) (config.Config, *issuestest.GitHub, *fakeHistory) {
	t.Helper()
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	h := &fakeHistory{repo: "owner/repo", tags: map[string][]issues.CommitInfo{}}
	return cfg, gh, h
}

var (
	fixA    = strings.Repeat("a1", 20)
	revB    = strings.Repeat("b2", 20)
	relandC = strings.Repeat("c3", 20)
	revD    = strings.Repeat("d4", 20)
)

func TestAFixRevertedInTheSameReleaseDoesNotCloseAtIt(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form (#73)\n\nRefs owner/repo#1", true)
	h.commit(gh, revB, "2026-03-09T02:00:00Z", "Revert \"fix(save): keep the form (#73)\"\n\nThis reverts commit "+fixA+".", false)
	h.release("v1.4.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if i := gh.Issue("owner/repo", 1); i.State != "open" || len(i.Comments) != 0 {
		t.Fatalf("closed at a release that reverts the fix: %+v", i)
	}
}

func TestAFixRevertedOnlyInTheReleasesHistoryDoesNotCloseAtIt(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs #1", true)
	h.tags["main"] = slices.Clone(h.commits) // the revert went out from a release branch, never main
	h.commits = append(h.commits, issues.CommitInfo{Repo: "owner/repo", SHA: revB, Date: "2026-03-09T02:00:00Z", Message: "Revert \"fix(save): keep the form\"\n\nThis reverts commit " + fixA[:12] + "."})
	h.release("v1.4.0")
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed at a release whose history reverts the fix (abbreviated SHA): n=%d err=%v", n, err)
	}

	// The fix stays on main. The reland goes out on the release branch, which still holds the revert: it closes there,
	// and the fix main still holds is not waited on.
	h.commit(gh, relandC, "2026-03-09T13:00:00Z", "fix(save): keep the form, again\n\nRefs #1", true)
	h.tags["main"] = []issues.CommitInfo{h.commits[0], h.commits[2]}
	h.release("v1.5.0")
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("the reland's release does not close: n=%d err=%v %+v", n, err, gh.Issue("owner/repo", 1))
	}
	if i := gh.Issue("owner/repo", 1); len(i.Comments) != 1 || !strings.HasPrefix(i.Comments[0].Body, "Fixed in v1.5.0:") {
		t.Fatalf("%+v", i)
	}
}

func TestAFixRevertedOnTheBranchButNotYetReleasedDoesNotClose(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs #1", true)
	h.release("v1.4.0")
	h.commit(gh, revB, "2026-03-09T13:00:00Z", "Revert \"fix(save): keep the form\"\n\nThis reverts commit "+fixA+".", false)
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed on a fix main has already reverted: n=%d err=%v", n, err)
	}
}

func TestARelandClosesAtTheFirstReleaseThatHoldsIt(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form (#73)\n\nRefs owner/repo#1", true)
	h.commit(gh, revB, "2026-03-09T02:00:00Z", "Revert \"fix(save): keep the form (#73)\"\n\nThis reverts commit "+fixA+".", false)
	h.release("v1.4.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed at the release that reverts the fix, before the reland: n=%d err=%v", n, err)
	}

	h.commit(gh, relandC, "2026-03-09T13:00:00Z", "fix(save): keep the form, again (#75)\n\nRefs owner/repo#1", true)
	h.release("v1.5.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	i := gh.Issue("owner/repo", 1)
	if i.State != "closed" || len(i.Comments) != 1 || i.Comments[0].Body != "Fixed in v1.5.0: https://github.com/owner/repo/releases/tag/v1.5.0" {
		t.Fatalf("want closed at the reland's release: %+v", i)
	}
	if tg := triageOf(t, cfg, "fb_1"); tg.ClosedTag != "v1.5.0" {
		t.Errorf("%+v", tg)
	}
}

func TestARevertedRevertCountsTheFixAsDelivered(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs #1", true)
	h.commit(gh, revB, "2026-03-09T02:00:00Z", "Revert \"fix(save): keep the form\"\n\nThis reverts commit "+fixA+".", false)
	h.commit(gh, revD, "2026-03-09T03:00:00Z", "Reapply \"fix(save): keep the form\"\n\nThis reverts commit "+revB[:10]+".", false)
	h.release("v1.4.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if i := gh.Issue("owner/repo", 1); i.State != "closed" || len(i.Comments) != 1 || !strings.HasPrefix(i.Comments[0].Body, "Fixed in v1.4.0:") {
		t.Fatalf("%+v", i)
	}
}

func TestAFixRevertedThenReappliedInALaterReleaseClosesAtThatRelease(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs #1", true)
	h.commit(gh, revB, "2026-03-09T02:00:00Z", "Revert \"fix(save): keep the form\"\n\nThis reverts commit "+fixA+".", false)
	h.release("v1.4.0")
	h.commit(gh, revD, "2026-03-09T13:00:00Z", "Reapply \"fix(save): keep the form\"\n\nThis reverts commit "+revB+".", false)
	h.release("v1.5.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if i := gh.Issue("owner/repo", 1); len(i.Comments) != 1 || !strings.HasPrefix(i.Comments[0].Body, "Fixed in v1.5.0:") {
		t.Fatalf("want closed at the release that puts the fix back: %+v", i)
	}
}

func TestARevertThatNamesTheIssueDoesNotDeliverIt(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs #1", true)
	h.commit(gh, revB, "2026-03-09T02:00:00Z", "Revert \"fix(save): keep the form\"\n\nThis reverts commit "+fixA+".\n\nRefs #1", true)
	h.release("v1.4.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("the revert itself counted as the fix: n=%d err=%v", n, err)
	}
}

func TestAReleaseHistoryThatCannotBeReadWholeHoldsTheCloseBack(t *testing.T) {
	cfg, gh, h := revertSetup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs #1", true)
	h.release("v1.4.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)
	inner := ghAPI
	ghAPI = func(repo, path string) ([]byte, error) {
		if strings.Contains(path, "/compare/") && strings.Contains(path, "page=") {
			return []byte(`{"status":"ahead","total_commits":3,"commits":[]}`), nil
		}
		return inner(repo, path)
	}
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed without reading the release's whole history: n=%d err=%v", n, err)
	}
}

func TestInEffectFollowsRevertChains(t *testing.T) {
	a, b, d, e := fixA, revB, revD, strings.Repeat("e5", 20)
	h := []loggedCommit{
		newLoggedCommit(b, "Revert\n\nThis reverts commit "+a[:7]+"."),
		newLoggedCommit(d, "Reapply\n\nThis reverts commit "+strings.ToUpper(b)+"."),
	}
	if !inEffect(a, h) || inEffect(b, h) || !inEffect(d, h) {
		t.Errorf("A reverted, then the revert reverted: a=%v b=%v d=%v", inEffect(a, h), inEffect(b, h), inEffect(d, h))
	}
	h = append(h, newLoggedCommit(e, "Revert \"Reapply\"\n\nThis reverts commit "+d+"."))
	if inEffect(a, h) {
		t.Error("a third revert takes the fix out again")
	}
	if !inEffect(a, []loggedCommit{newLoggedCommit(b, "This reverts commit "+a[:6]+".")}) {
		t.Error("six hex digits are too few to name a commit")
	}
	if !inEffect(a, []loggedCommit{newLoggedCommit(b, "Notes: this reverts commit "+a+" in spirit")}) {
		t.Error("only git's own revert line counts")
	}
}
