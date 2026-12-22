package main

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// jai/feedbackkit#95: a fix that ships in steps (an app change, then a library release and a dependency bump) must
// not close its issue at the release of the first step while the chat's run still has the work.
// All repos, names and texts here are made up.

const issue95Chat = "fb_0000000000000095"

func issue95Setup(t *testing.T) (config.Config, *issuestest.GitHub, *fakeHistory) {
	t.Helper()
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	decided := now.Add(-48 * time.Hour)
	gh.Add("owner/repo", 1, "Save does nothing", "open", "", "feedback", "bug")
	tg := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 1, URL: issues.IssueURL("owner/repo", 1), Action: issues.ActionOpened, Since: decided, DecidedAt: decided}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: issue95Chat, App: "demo", Login: "octocat", Repo: "owner/repo", Triage: &tg}); err != nil {
		t.Fatal(err)
	}
	return cfg, gh, &fakeHistory{repo: "owner/repo", tags: map[string][]issues.CommitInfo{}}
}

// issue95Run writes the run.json of one of the chat's runs: suffix "" is the chat's own run, "_x" a follow-up.
func issue95Run(t *testing.T, cfg config.Config, suffix string, status state.RunStatus) {
	t.Helper()
	id := issue95Chat + suffix
	at := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	m := state.RunManifest{Version: 1, App: "demo", Repo: "owner/repo", ChatID: id, Dir: filepath.Join(cfg.RunsDir, id), Status: status, CreatedAt: at, UpdatedAt: at}
	if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
		t.Fatal(err)
	}
}

// issue95Released puts one Refs commit on main and in release v1.4.0.
func issue95Released(t *testing.T, gh *issuestest.GitHub, h *fakeHistory) {
	t.Helper()
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs owner/repo#1", true)
	h.release("v1.4.0")
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)
}

func TestIssue95ActiveRunWithEveryRefsCommitReleasedStaysOpen(t *testing.T) {
	for _, live := range []state.RunStatus{state.StatusActive, state.StatusBlocked} {
		t.Run(string(live), func(t *testing.T) {
			cfg, gh, h := issue95Setup(t)
			issue95Released(t, gh, h)
			issue95Run(t, cfg, "", state.StatusDone) // the first step's run is done
			issue95Run(t, cfg, "_x", live)           // the next step's run is not

			if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 {
				t.Fatalf("n=%d err=%v", n, err)
			}
			if i := gh.Issue("owner/repo", 1); i.State != "open" || len(i.Comments) != 0 {
				t.Fatalf("closed at a release while run %s_x is %s: %+v", issue95Chat, live, i)
			}
			if tg := triageOf(t, cfg, issue95Chat); tg.ClosedTag != "" {
				t.Fatalf("triage marked closed: %+v", tg)
			}

			// The run reports done: the next sweep closes at the release that holds every fix.
			issue95Run(t, cfg, "_x", state.StatusDone)
			if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
				t.Fatalf("after the run is done: n=%d err=%v", n, err)
			}
			if i := gh.Issue("owner/repo", 1); i.State != "closed" || len(i.Comments) != 1 || i.Comments[0].Body != "Fixed in v1.4.0: https://github.com/owner/repo/releases/tag/v1.4.0" {
				t.Fatalf("%+v", i)
			}
		})
	}
}

func TestIssue95DoneRunWithEveryRefsCommitReleasedCloses(t *testing.T) {
	cfg, gh, h := issue95Setup(t)
	issue95Released(t, gh, h)
	issue95Run(t, cfg, "", state.StatusDone)
	issue95Run(t, cfg, "_x", state.StatusDone)
	issue95Run(t, cfg, "_y", state.StatusReaped) // a run cleaned up after its report is not active either

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if i := gh.Issue("owner/repo", 1); i.State != "closed" || len(i.Comments) != 1 {
		t.Fatalf("%+v", i)
	}
	if tg := triageOf(t, cfg, issue95Chat); tg.ClosedTag != "v1.4.0" {
		t.Errorf("%+v", tg)
	}
}

func TestIssue95DoneRunWithAnUnreleasedRefsCommitStaysOpen(t *testing.T) {
	cfg, gh, h := issue95Setup(t)
	h.commit(gh, fixA, "2026-03-09T01:00:00Z", "fix(save): keep the form\n\nRefs owner/repo#1", true)
	h.release("v1.4.0")
	h.commit(gh, relandC, "2026-03-09T13:00:00Z", "fix(deps): take the kit's fix\n\nRefs owner/repo#1", true)
	h.tags["main"] = slices.Clone(h.commits)
	h.api(t)
	issue95Run(t, cfg, "", state.StatusDone)

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if i := gh.Issue("owner/repo", 1); i.State != "open" || len(i.Comments) != 0 {
		t.Fatalf("closed with a Refs commit on main that no release holds: %+v", i)
	}
}

// A run of another chat that shares the prefix is not this chat's run.
func TestIssue95AnotherChatsActiveRunDoesNotHoldTheClose(t *testing.T) {
	cfg, gh, h := issue95Setup(t)
	issue95Released(t, gh, h)
	issue95Run(t, cfg, "", state.StatusDone)
	other := "fb_00000000000000951"
	m := state.RunManifest{Version: 1, App: "demo", ChatID: other, Dir: filepath.Join(cfg.RunsDir, other), Status: state.StatusActive}
	if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
		t.Fatal(err)
	}

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}
