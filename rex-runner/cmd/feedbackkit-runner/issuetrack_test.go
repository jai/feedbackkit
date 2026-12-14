package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// All repos, names and texts here are made up.

// withIssueTracking turns issue tracking on in cfg's config.json and stands in for GitHub, the judge and the clock.
func withIssueTracking(t *testing.T, cfg config.Config, gh *issuestest.GitHub, j *issuestest.Judge, now time.Time) {
	t.Helper()
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "config.json"), []byte(`{"issues":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oldGH, oldJudge, oldNow := issueGitHub, issueJudge, issueNow
	issueGitHub = gh
	issueJudge = func(config.Config, config.IssueSettings) issues.Judge { return j }
	issueNow = func() time.Time { return now }
	t.Cleanup(func() { issueGitHub, issueJudge, issueNow = oldGH, oldJudge, oldNow })
}

func triageOf(t *testing.T, cfg config.Config, chat string) issues.Triage {
	t.Helper()
	rec, err := state.LoadChat(cfg.StateDir, chat)
	if err != nil || rec.Triage == nil {
		t.Fatalf("triage of %s: %+v %v", chat, rec.Triage, err)
	}
	return *rec.Triage
}

func TestANewBugChatGetsAnIssueAndTheChatAndCoordinatorAreTold(t *testing.T) {
	s := &claimServer{text: "The Save button on Settings does nothing"}
	cfg, wc := s.start(t)
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "Tapping Save leaves the form open.", "Settings"), issuestest.MatchAnswer(0, 0)}}, time.Now().UTC())

	ev := deliver(t, cfg, wc, "m1", true)
	tg := triageOf(t, cfg, "fb_1")
	if tg.Status != issues.StatusDone || tg.Issue != 1 || tg.Action != issues.ActionOpened {
		t.Fatalf("%+v", tg)
	}
	if !strings.Contains(ev.Summary, "Bug opened as owner/repo#1") || !strings.Contains(ev.Summary, "`Refs owner/repo#1`") {
		t.Errorf("event: %s", ev.Summary)
	}
	if len(s.posted) == 0 || !strings.Contains(s.posted[len(s.posted)-1], "I'm tracking this bug as owner/repo#1: https://github.com/owner/repo/issues/1") {
		t.Errorf("chat was told: %v", s.posted)
	}
	if strings.Contains(issueBriefLine(cfg, "fb_1"), "owner/repo#1") == false {
		t.Error("a builder of the chat is not told its issue")
	}
}

func TestTheSendersNotNUndoesAFalseMatch(t *testing.T) {
	s := &claimServer{text: "Save is broken again"}
	cfg, wc := s.start(t)
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "closed", "completed", "bug")
	withIssueTracking(t, cfg, gh, &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.9)}}, time.Now().UTC())

	deliver(t, cfg, wc, "m1", true)
	if tg := triageOf(t, cfg, "fb_1"); tg.Action != issues.ActionReopened || gh.Issue("owner/repo", 3).State != "open" {
		t.Fatalf("%+v", tg)
	}
	if !strings.Contains(s.posted[len(s.posted)-1], `Reply "not #3"`) {
		t.Errorf("the chat was not told how to undo: %v", s.posted)
	}

	s.text = "not #3"
	ev := deliver(t, cfg, wc, "m2", false)
	tg := triageOf(t, cfg, "fb_1")
	if gh.Issue("owner/repo", 3).State != "closed" || tg.Issue != 4 || len(tg.Overrides) != 1 {
		t.Fatalf("after not #3: %+v, #3 %+v", tg, gh.Issue("owner/repo", 3))
	}
	if !strings.Contains(ev.Summary, "not #3: unlinked, now tracked as owner/repo#4") || !strings.Contains(s.posted[len(s.posted)-1], "Unlinked from #3") {
		t.Errorf("event %q posted %v", ev.Summary, s.posted)
	}
}

func TestDelegateAndSpawnWaitForAChatsTriage(t *testing.T) {
	s := &claimServer{text: "Save is broken"}
	cfg, wc := s.start(t)
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Err: errors.New("model unavailable")}}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())

	ev := deliver(t, cfg, wc, "m1", true)
	if !strings.Contains(ev.Summary, "Issue triage pending (model unavailable)") {
		t.Errorf("event: %s", ev.Summary)
	}
	err := cmdSpawn(context.Background(), cfg, []string{"--chat", "fb_1", "--app", "demo", "--repo", "owner/repo", "--dry-run"})
	if err == nil || !strings.Contains(err.Error(), "not triaged yet") {
		t.Fatalf("spawn: %v", err)
	}
	cfg.OrchestratorEnabled = true
	if err := cmdDelegate(context.Background(), cfg, []string{"--chat", "fb_1", "--brief", "fix it"}); err == nil || !strings.Contains(err.Error(), "not triaged yet") {
		t.Fatalf("delegate: %v", err)
	}
	if err := cmdIssue(context.Background(), cfg, []string{"skip", "--chat", "fb_1", "--reason", "a question, not a bug"}); err != nil {
		t.Fatal(err)
	}
	if err := requireTriaged(cfg, "fb_1"); err != nil {
		t.Fatalf("after skip: %v", err)
	}
	if tg := triageOf(t, cfg, "fb_1"); tg.Kind != issues.KindRequest || tg.SkipReason == "" {
		t.Errorf("%+v", tg)
	}
}

func TestAChatFromBeforeIssueTrackingIsNotHeld(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	withIssueTracking(t, cfg, issuestest.NewGitHub(nil), &issuestest.Judge{}, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_old", Repo: "owner/repo"}); err != nil {
		t.Fatal(err)
	}
	if got := chatIDOf("fb_0123456789abcdef_model"); got != "fb_0123456789abcdef" {
		t.Errorf("a builder's chat ID: %s", got)
	}
	if err := requireTriaged(cfg, "fb_old"); err != nil {
		t.Error(err)
	}
	if err := requireFix(cfg, "fb_old", ""); err != nil {
		t.Error(err)
	}
}

// trackedBug saves chat fb_1 as a bug tracked as owner/repo#1.
func trackedBug(t *testing.T, cfg config.Config, gh *issuestest.GitHub, decided time.Time) {
	t.Helper()
	gh.Add("owner/repo", 1, "Save does nothing", "open", "", "feedback", "bug")
	tg := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 1, URL: issues.IssueURL("owner/repo", 1), Action: issues.ActionOpened, Since: decided, DecidedAt: decided}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", App: "demo", Login: "octocat", Repo: "owner/repo", Triage: &tg}); err != nil {
		t.Fatal(err)
	}
}

func TestReportDoneOnABugNeedsARefsCommitThatChangesATest(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())

	err := cmdReport(context.Background(), cfg, []string{"--chat", "fb_1", "--status", "done", "--summary", "fixed"})
	if err == nil || !strings.Contains(err.Error(), "no commit that says `Refs owner/repo#1` changes a test file") {
		t.Fatalf("no commit: %v", err)
	}
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("a", 40), Date: time.Now().UTC().Add(time.Hour).Format(time.RFC3339), Message: "fix(save): keep the form\n\nRefs #1", Files: []issues.File{{Name: "Sources/Save.swift"}}}, "owner/repo#1")
	if err := requireFix(cfg, "fb_1", ""); err == nil || !strings.Contains(err.Error(), "owner/repo@aaaaaaaaaaaa") {
		t.Fatalf("a commit with no test: %v", err)
	}
	gh.AddCommit(issues.CommitInfo{Repo: "owner/kit", SHA: strings.Repeat("b", 40), Date: time.Now().UTC().Add(time.Hour).Format(time.RFC3339), Message: "test(save): cover it\n\nRefs owner/repo#1", Files: []issues.File{{Name: "Tests/KitTests/SaveTests.swift"}}}, "owner/repo#1")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a commit with a test: %v", err)
	}
	if tg := triageOf(t, cfg, "fb_1"); len(tg.FixCommits) != 1 || tg.FixCommits[0] != "owner/kit@bbbbbbbbbbbb" {
		t.Errorf("%+v", tg.FixCommits)
	}
}

func TestReportDoneWithNoFixKeepsTheReason(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	if err := requireFix(cfg, "fb_1", "could not reproduce"); err != nil {
		t.Fatal(err)
	}
	if lines := issueAudit(cfg, 7); len(lines) != 1 || !strings.Contains(lines[0], "reported done without a fix commit: could not reproduce") {
		t.Errorf("audit: %v", lines)
	}
}

func TestAnIssueClosesOnlyWhenItsFixIsInARelease(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	sha := strings.Repeat("c", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: "2026-03-09T00:00:00Z", Message: "fix(save): keep the form\n\nRefs #1"}, "owner/repo#1")

	released := false
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case path == "repos/owner/repo/releases?per_page=100" && released:
			return []byte(`[{"tag_name":"v1.4.0","name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(`[]`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+sha+"..."):
			return []byte(`{"status":"ahead"}`), nil
		}
		return []byte(`{}`), nil
	}

	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("on main, no release yet: n=%d err=%v", n, err)
	}
	released = true
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("released: n=%d err=%v", n, err)
	}
	i := gh.Issue("owner/repo", 1)
	if i.State != "closed" || i.StateReason != "completed" || (len(i.Comments) != 1 || i.Comments[0].Body != "Fixed in v1.4.0: https://github.com/owner/repo/releases/tag/v1.4.0") {
		t.Fatalf("%+v", i)
	}
	if tg := triageOf(t, cfg, "fb_1"); tg.ClosedTag != "v1.4.0" {
		t.Errorf("%+v", tg)
	}
}

func TestTheDailyAuditRunsOnceAfterItsHourAndGoesToTheOrchestrator(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir(), OrchestratorEnabled: true}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 1, 30, 0, 0, time.UTC) // before the default 02:00 UTC
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-time.Hour))
	if err := gh.SetState("owner/repo", 1, "closed", "completed"); err != nil {
		t.Fatal(err)
	}
	pending := issues.Triage{Status: issues.StatusPending, Error: "model unavailable", Attempts: 3, Since: now.Add(-time.Hour)}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_2", Repo: "owner/repo", Triage: &pending}); err != nil {
		t.Fatal(err)
	}

	if _, due := auditDue(cfg, now); due {
		t.Fatal("due before its hour")
	}
	day, due := auditDue(cfg, now.Add(time.Hour))
	if !due || day != "2026-03-10" {
		t.Fatalf("not due after its hour: %s", day)
	}
	path, lines, err := runIssueAudit(cfg, day, 7)
	if err != nil || len(lines) != 2 {
		t.Fatalf("%v %v", lines, err)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "owner/repo#1 is closed with no release tag") || !strings.Contains(strings.Join(lines, "\n"), "fb_2: triage pending after 3 tries") {
		t.Errorf("%v", lines)
	}
	events, err := inbox.ForTarget(cfg.StateDir, inbox.TargetOrchestrator).Recent(1)
	if err != nil || len(events) != 1 || events[0].Kind != "issue_audit" || !strings.Contains(events[0].Summary, path) {
		t.Fatalf("%+v %v", events, err)
	}
	if _, due := auditDue(cfg, now.Add(2*time.Hour)); due {
		t.Error("ran twice in a day")
	}
}

func TestIssueTrackingOffChangesNothing(t *testing.T) {
	s := &claimServer{text: "Save is broken"}
	cfg, wc := s.start(t)
	ev := deliver(t, cfg, wc, "m1", true)
	rec, err := state.LoadChat(cfg.StateDir, "fb_1")
	if err != nil || rec.Triage != nil || strings.Contains(ev.Summary, "Issue") || strings.Contains(ev.Summary, "Triage") {
		t.Fatalf("%+v %v %s", rec.Triage, err, ev.Summary)
	}
	if issueBriefLine(cfg, "fb_1") != "" || requireTriaged(cfg, "fb_1") != nil {
		t.Error("a gate holds with tracking off")
	}
}

func TestAnOldFixDoesNotCloseOrPassTheRegressionThatReopenedIt(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-time.Hour)) // reopened an hour ago
	old := strings.Repeat("d", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: old, Date: "2026-02-01T00:00:00Z", Message: "fix: save\n\nRefs #1", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "owner/repo#1")
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		if path == "repos/owner/repo/releases?per_page=100" {
			return []byte(`[{"tag_name":"v1.0.0","html_url":"https://github.com/owner/repo/releases/tag/v1.0.0","published_at":"2026-02-02T00:00:00Z"}]`), nil
		}
		return []byte(`{"status":"ahead"}`), nil
	}
	if n, _ := closeReleasedIssues(context.Background(), cfg); n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("the old fix closed the regression (n=%d)", n)
	}
	if err := requireFix(cfg, "fb_1", ""); err == nil {
		t.Fatal("the old fix passed the done gate")
	}
}

func TestACommitThatCannotBeReadHoldsTheCloseBack(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	sha := strings.Repeat("e", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: "2026-03-09T00:00:00Z", Message: "fix: save\n\nRefs #1"}, "owner/repo#1")
	gh.Refs["owner/repo#1"] = append(gh.Refs["owner/repo#1"], issues.CommitRef{Repo: "owner/repo", SHA: strings.Repeat("f", 40)}) // unreadable
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		if path == "repos/owner/repo/releases?per_page=100" {
			return []byte(`[{"tag_name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		}
		return []byte(`{"status":"ahead"}`), nil
	}
	if n, _ := closeReleasedIssues(context.Background(), cfg); n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed on part of the evidence (n=%d)", n)
	}
}

func TestACommitWhoseBranchCannotBeReadHoldsTheCloseBack(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	released, pending := strings.Repeat("1", 40), strings.Repeat("2", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: released, Date: "2026-03-09T00:00:00Z", Message: "fix: a\n\nRefs #1"}, "owner/repo#1")
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: pending, Date: "2026-03-09T13:00:00Z", Message: "fix: b\n\nRefs #1"}, "owner/repo#1")
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(`[{"tag_name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+released+"...v1.4.0"):
			return []byte(`{"status":"ahead"}`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+pending+"...main"):
			return nil, errors.New("server error")
		}
		return []byte(`{"status":"diverged"}`), nil
	}
	if n, _ := closeReleasedIssues(context.Background(), cfg); n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed without knowing where a fix is (n=%d)", n)
	}
}

func TestAReleaseNeverClosesAnIssueTheChatWasUnlinkedFrom(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	seen := triageOf(t, cfg, "fb_1")
	moved := seen
	moved.Issue = 2
	if err := saveTriage(cfg, "fb_1", moved); err != nil {
		t.Fatal(err)
	}
	done, err := closeAtRelease(cfg, "fb_1", seen, seen.CycleStart, &ghRelease{TagName: "v1.0.0"})
	if err != nil || done || gh.Issue("owner/repo", 1).State != "open" || triageOf(t, cfg, "fb_1").Issue != 2 {
		t.Fatalf("done=%v err=%v", done, err)
	}
}

func TestAChatWithNoWordsIsReadByItsTitleOrHeldPending(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Request()}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", Title: "Screen goes blank", UserMessages: []state.UserMessage{{ID: "m1", Attachments: "shot.png"}}}); err != nil {
		t.Fatal(err)
	}
	if out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{}); err != nil || out.Triage.Status != issues.StatusDone || !strings.Contains(j.Prompts[0], "Screen goes blank") {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_2", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Attachments: "shot.png"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := triageChat(context.Background(), cfg, "fb_2", "", "", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := requireTriaged(cfg, "fb_2"); err == nil || !strings.Contains(err.Error(), "no words") {
		t.Fatalf("a chat with nothing to read passes: %v", err)
	}
}

func TestASecondChatOnAnOpenIssueCanUseItsExistingFix(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	gh.Add("owner/repo", 5, "Save does nothing", "open", "", "bug").CreatedAt = now.Add(-72 * time.Hour)
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(5, 0.9)}}
	withIssueTracking(t, cfg, gh, j, now)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("9", 40), Date: now.Add(-24 * time.Hour).Format(time.RFC3339), Message: "fix: save\n\nRefs #5", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "owner/repo#5")
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{}); err != nil || out.Triage.Action != issues.ActionLinked {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("the open issue's fix does not count: %v", err)
	}
}

func TestAChatJoiningAReopenedIssueCountsOnlyFixesSinceTheReopen(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	i := gh.Add("owner/repo", 5, "Save does nothing", "open", "", "bug")
	i.CreatedAt, i.OpenedAt = now.Add(-30*24*time.Hour), now.Add(-time.Hour)
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(5, 0.9)}}
	withIssueTracking(t, cfg, gh, j, now)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("8", 40), Date: now.Add(-20 * 24 * time.Hour).Format(time.RFC3339), Message: "fix: save\n\nRefs #5", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "owner/repo#5")
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := requireFix(cfg, "fb_1", ""); err == nil {
		t.Fatal("a fix from before the reopen passed")
	}
}

func TestARetryKeepsAHandMadeBugDecision(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Err: errors.New("model unavailable")}}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if out, _ := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{ForceBug: true, Closed: true}); out.Triage.Status != issues.StatusPending {
		t.Fatalf("%+v", out.Triage)
	}
	j.Answers = []issuestest.Answer{issuestest.Request(), issuestest.MatchAnswer(0, 0)}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{})
	if err != nil || out.Triage.Kind != issues.KindBug || out.Triage.Issue == 0 || !out.Triage.Finished || gh.Issue("owner/repo", out.Triage.Issue).State != "closed" {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestAFixAfterANoFixReasonClearsTheReason(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	if err := requireFix(cfg, "fb_1", "could not reproduce"); err != nil {
		t.Fatal(err)
	}
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("7", 40), Date: time.Now().UTC().Add(time.Hour).Format(time.RFC3339), Message: "fix: save\n\nRefs #1", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "owner/repo#1")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
	if tg := triageOf(t, cfg, "fb_1"); tg.NoFixReason != "" || len(tg.FixCommits) != 1 {
		t.Fatalf("%+v", tg)
	}
}

func TestAnIssueReopenedSinceTheChatJoinedIsNotClosedByTheOldFix(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-10*24*time.Hour))
	gh.Issue("owner/repo", 1).OpenedAt = now.Add(-time.Hour) // closed elsewhere, then reopened by another chat
	sha := strings.Repeat("6", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: now.Add(-5 * 24 * time.Hour).Format(time.RFC3339), Message: "fix: save\n\nRefs #1"}, "owner/repo#1")
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		if path == "repos/owner/repo/releases?per_page=100" {
			return []byte(`[{"tag_name":"v1.0.0","html_url":"https://github.com/owner/repo/releases/tag/v1.0.0","published_at":"` + now.Add(-4*24*time.Hour).Format(time.RFC3339) + `"}]`), nil
		}
		return []byte(`{"status":"ahead"}`), nil
	}
	if n, _ := closeReleasedIssues(context.Background(), cfg); n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("the old fix closed the new regression (n=%d)", n)
	}
}

func TestARetryThatDecidesTellsTheCoordinator(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Request()}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	pending := issues.Triage{Status: issues.StatusPending, Error: "model unavailable", Attempts: 1, Since: time.Now().UTC()}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", App: "demo", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "add sorting"}}, Triage: &pending}); err != nil {
		t.Fatal(err)
	}
	retryPendingTriage(context.Background(), cfg, nil)
	events, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Recent(1)
	if err != nil || len(events) != 1 || events[0].Kind != "triage_done" || events[0].ChatID != "fb_1" {
		t.Fatalf("%+v %v", events, err)
	}
}

func TestAnUnlinkWhoseNewIssueFailsIsKeptPendingAndNeverRejoins(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "closed", "completed", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{}); err != nil || out.Triage.Issue != 3 {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	gh.FailCreate = errors.New("server error")
	if _, err := unlinkChat(context.Background(), cfg, "fb_1", 3, "not #3", issues.Options{}); err == nil {
		t.Fatal("the failed create was not reported")
	}
	tg := triageOf(t, cfg, "fb_1")
	if tg.Status != issues.StatusPending || tg.Issue != 0 || !tg.Forced || gh.Issue("owner/repo", 3).State != "closed" {
		t.Fatalf("%+v", tg)
	}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{})
	if err != nil || out.Triage.Issue == 3 || out.Triage.Issue == 0 || gh.Issue("owner/repo", 3).State != "closed" {
		t.Fatalf("the retry: %+v %v", out.Triage, err)
	}
}

func TestUndoingOneChatsMatchLeavesAnIssueAnotherChatTracksOpen(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "closed", "completed", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	for _, id := range []string{"fb_a", "fb_b"} {
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: id, Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
			t.Fatal(err)
		}
		if out, err := triageChat(context.Background(), cfg, id, "", "", issues.Options{}); err != nil || out.Triage.Issue != 3 {
			t.Fatalf("%s: %+v %v", id, out.Triage, err)
		}
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_a", 3, "not #3", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if i := gh.Issue("owner/repo", 3); i.State != "open" || !strings.Contains(strings.Join(i.Labels, ","), "regression") {
		t.Fatalf("the other chat's issue was closed: %+v", i)
	}
}

func TestTheDoneGateCountsFixesFromTheIssuesLastReopen(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-10*24*time.Hour))
	gh.Issue("owner/repo", 1).OpenedAt = now.Add(-time.Hour)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("5", 40), Date: now.Add(-2 * 24 * time.Hour).Format(time.RFC3339), Message: "fix: save\n\nRefs #1", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "owner/repo#1")
	if err := requireFix(cfg, "fb_1", ""); err == nil {
		t.Fatal("a fix from before the reopen passed")
	}
}

func TestTextGivenByHandSurvivesARetry(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Err: errors.New("model unavailable")}}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Attachments: "shot.png"}}}); err != nil {
		t.Fatal(err)
	}
	if out, _ := triageChat(context.Background(), cfg, "fb_1", "", "The list is blank", issues.Options{ForceBug: true}); out.Triage.Status != issues.StatusPending || out.Triage.ReportText == "" {
		t.Fatalf("%+v", out.Triage)
	}
	j.Answers = []issuestest.Answer{issuestest.Bug("List is blank", "s", "List"), issuestest.MatchAnswer(0, 0)}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{})
	if err != nil || out.Triage.Status != issues.StatusDone || out.Triage.Issue == 0 || !strings.Contains(j.Prompts[len(j.Prompts)-2], "The list is blank") {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestTheLastChatToUndoAMatchPutsTheIssueBack(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "closed", "completed", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	for _, id := range []string{"fb_a", "fb_b"} {
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: id, Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := triageChat(context.Background(), cfg, id, "", "", issues.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_a", 3, "not #3", issues.Options{}); err != nil || gh.Issue("owner/repo", 3).State != "open" {
		t.Fatalf("after the first unlink: %v %+v", err, gh.Issue("owner/repo", 3))
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_b", 3, "not #3", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if i := gh.Issue("owner/repo", 3); i.State != "closed" || i.StateReason != "completed" {
		t.Fatalf("the last unlink left the false regression open: %+v", i)
	}
}

func TestAChatWhoseIssueAlreadyShippedDoesNotHoldAFalseReopenOpen(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "closed", "completed", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	old := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 3, Action: issues.ActionOpened, ClosedTag: "v1.0.0"}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_old", Repo: "owner/repo", Triage: &old}); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_new", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := triageChat(context.Background(), cfg, "fb_new", "", "", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_new", 3, "not #3", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if gh.Issue("owner/repo", 3).State != "closed" {
		t.Fatal("a shipped chat's record held the false reopen open")
	}
}

func TestATellingThatFailedIsTriedAgainAndAFinishedChatIsNeverWrittenTo(t *testing.T) {
	s := &claimServer{text: "x"}
	cfg, wc := s.start(t)
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	noWorker := cfg
	noWorker.WorkerURL = ""
	notifyTriage(context.Background(), noWorker, nil, "fb_1", triageOf(t, cfg, "fb_1"), "I'm tracking this bug")
	if triageOf(t, cfg, "fb_1").Notified {
		t.Fatal("marked told when the post failed")
	}
	retryPendingTriage(context.Background(), cfg, wc)
	if !triageOf(t, cfg, "fb_1").Notified || len(s.posted) == 0 {
		t.Fatalf("not told on retry: %v", s.posted)
	}
	if triageReply(issues.Triage{Action: issues.ActionOpened, Issue: 1, Finished: true}) != "" {
		t.Error("a finished chat would be written to")
	}
}

func TestAReopenDuringTheReleaseScanStopsTheClose(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Now().UTC()
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	gh.Issue("owner/repo", 1).OpenedAt = now // reopened after the scan read its evidence
	done, err := closeAtRelease(cfg, "fb_1", triageOf(t, cfg, "fb_1"), now.Add(-48*time.Hour), &ghRelease{TagName: "v1.0.0"})
	if err != nil || done || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("done=%v err=%v", done, err)
	}
}

func TestUndoingAFinishedChatsMatchOpensItsNewIssueClosed(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "open", "", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{ForceBug: true, Closed: true}); err != nil || out.Triage.Issue != 3 {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	out, err := unlinkChat(context.Background(), cfg, "fb_1", 3, "not #3", issues.Options{})
	if err != nil || !out.Triage.Finished || gh.Issue("owner/repo", out.Triage.Issue).State != "closed" || triageReply(out.Triage) != "" {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestAFinishedChatsNewIssueThatFailsToCloseIsClosedOnRetryNotOpenedAgain(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "open", "", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{ForceBug: true, Closed: true}); err != nil {
		t.Fatal(err)
	}
	gh.FailClose = errors.New("server error")
	if _, err := unlinkChat(context.Background(), cfg, "fb_1", 3, "not #3", issues.Options{}); err == nil {
		t.Fatal("the failed close was not reported")
	}
	made := triageOf(t, cfg, "fb_1").Issue
	if made == 0 || made == 3 {
		t.Fatalf("the created issue was forgotten: %+v", triageOf(t, cfg, "fb_1"))
	}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{})
	if err != nil || out.Triage.Issue != made || gh.Issue("owner/repo", made).State != "closed" || gh.Issue("owner/repo", made+1) != nil {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestFirstSeenGivenByHandDatesTheIssueAndSurvivesARetry(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Err: errors.New("model unavailable")}}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", Title: "Save does nothing"}); err != nil {
		t.Fatal(err)
	}
	seen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if out, _ := triageChat(context.Background(), cfg, "fb_1", "", "save broke", issues.Options{ForceBug: true, FirstSeen: seen}); out.Triage.Status != issues.StatusPending || !out.Triage.ReportAt.Equal(seen) {
		t.Fatalf("%+v", out.Triage)
	}
	j.Answers = []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(0, 0)}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{})
	if err != nil || out.Triage.Issue == 0 || !strings.Contains(gh.Issue("owner/repo", out.Triage.Issue).Body, "First seen:** 2026-01-02") {
		t.Fatalf("%+v %v %s", out.Triage, err, gh.Issue("owner/repo", out.Triage.Issue).Body)
	}
}

func TestAnUndoKeepsTheFirstSeenGivenByHand(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 3, "Save does nothing", "open", "", "feedback", "bug")
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(3, 0.95)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", Title: "Save does nothing"}); err != nil {
		t.Fatal(err)
	}
	seen := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if _, err := triageChat(context.Background(), cfg, "fb_1", "", "save broke", issues.Options{ForceBug: true, FirstSeen: seen}); err != nil {
		t.Fatal(err)
	}
	out, err := unlinkChat(context.Background(), cfg, "fb_1", 3, "not #3", issues.Options{})
	if err != nil || !strings.Contains(gh.Issue("owner/repo", out.Triage.Issue).Body, "First seen:** 2026-01-02") {
		t.Fatalf("%v %s", err, gh.Issue("owner/repo", out.Triage.Issue).Body)
	}
}

func TestACorrectedFirstSeenWinsAndAMoveKeepsIt(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Err: errors.New("model unavailable")}}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "save broke"}}}); err != nil {
		t.Fatal(err)
	}
	if out, _ := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{ForceBug: true, FirstSeen: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}); out.Triage.Status != issues.StatusPending {
		t.Fatalf("expected the first try to stay pending: %+v", out.Triage)
	}
	j.Answers = []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(0, 0)}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{FirstSeen: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)})
	if err != nil || !strings.Contains(gh.Issue("owner/repo", out.Triage.Issue).Body, "First seen:** 2026-01-03") {
		t.Fatalf("%v %s", err, gh.Issue("owner/repo", out.Triage.Issue).Body)
	}
	gh.Add("owner/repo", 9, "Older save bug", "open", "", "feedback", "bug")
	moved, err := linkChatTo(context.Background(), cfg, "fb_1", "", 9, true, issues.Options{})
	if err != nil || !moved.Triage.ReportAt.Equal(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", moved.Triage, err)
	}
}

func TestAResumedIssueKeepsThePublishedFirstSeen(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(0, 0)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", Title: "Save does nothing"}); err != nil {
		t.Fatal(err)
	}
	gh.FailClose = errors.New("server error")
	first := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if out, _ := triageChat(context.Background(), cfg, "fb_1", "", "save broke", issues.Options{ForceBug: true, Closed: true, FirstSeen: first}); out.Triage.Issue == 0 {
		t.Fatalf("%+v", out.Triage)
	}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{FirstSeen: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)})
	if err != nil || !out.Triage.ReportAt.Equal(first) || !strings.Contains(gh.Issue("owner/repo", out.Triage.Issue).Body, "2026-01-02") {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestTheDoneGateFindsAFixOnMainThatGitHubDidNotLinkToTheIssue(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Replies are lost", "s", "Sync"), issuestest.MatchAnswer(0, 0)}}
	withIssueTracking(t, cfg, gh, j, now)
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "replies vanish"}}}); err != nil {
		t.Fatal(err)
	}
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "", issues.Options{ForceBug: true, Closed: true})
	if err != nil || out.Triage.Issue == 0 {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	n := out.Triage.Issue
	gh.Issue("owner/repo", n).CreatedAt = now
	// A later fix on main names the issue in its message, but GitHub's timeline never recorded the reference.
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("a", 40), Date: now.Add(time.Hour).Format(time.RFC3339), Message: fmt.Sprintf("perf: read replies by key\n\nRefs owner/repo#%d", n), Files: []issues.File{{Name: "worker/test/replies.test.ts"}}})
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("b", 40), Date: now.Add(time.Hour).Format(time.RFC3339), Message: fmt.Sprintf("docs: note\n\nRefs #%d0", n), Files: []issues.File{{Name: "test/x.test.ts"}}})
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("the fix on main does not count: %v", err)
	}
	rec, _ := state.LoadChat(cfg.StateDir, "fb_1")
	if got := rec.Triage.FixCommits; len(got) != 1 || got[0] != "owner/repo@aaaaaaaaaaaa" {
		t.Fatalf("fix commits %v", got)
	}
}

func TestAReleaseClosesAnIssueWhoseFixGitHubDidNotLink(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	sha := strings.Repeat("c", 40)
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: "2026-03-09T00:00:00Z", Message: "fix(save): keep the form\n\nRefs owner/repo#1"})
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(`[{"tag_name":"v1.4.0","name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+sha+"..."):
			return []byte(`{"status":"ahead"}`), nil
		}
		return []byte(`{}`), nil
	}
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 || gh.Issue("owner/repo", 1).State != "closed" {
		t.Fatalf("n=%d err=%v %+v", n, err, gh.Issue("owner/repo", 1))
	}
}

func TestABackfilledChatsOwnShippedFixCountsFromWhenTheChatBegan(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Replies are lost", "s", "Sync"), issuestest.MatchAnswer(0, 0)}}
	withIssueTracking(t, cfg, gh, j, now)
	began := now.Add(-10 * 24 * time.Hour)
	before, fix := strings.Repeat("d", 40), strings.Repeat("e", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: before, Date: began.Add(-time.Hour).Format(time.RFC3339), Message: "fix: older work", Files: []issues.File{{Name: "test/old.test.ts"}}}, "")
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: fix, Date: began.Add(24 * time.Hour).Format(time.RFC3339), Message: "fix: keep replies", Files: []issues.File{{Name: "test/replies.test.ts"}}}, "")
	shippedRec := fmt.Sprintf(`{"commits":[{"sha":"%s","url":"https://github.com/owner/repo/commit/%s"},{"sha":"%s","url":"https://github.com/owner/repo/commit/%s"}]}`, before, before, fix, fix)
	save := func(id string) {
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: id, Repo: "owner/repo", Title: "Replies are lost", Shipped: json.RawMessage(shippedRec)}); err != nil {
			t.Fatal(err)
		}
	}
	save("fb_1")
	// The backfill opened the issue already closed, ten days after the chat began and after its fix shipped.
	out, err := triageChat(context.Background(), cfg, "fb_1", "", "replies vanish", issues.Options{ForceBug: true, Closed: true, FirstSeen: began})
	if err != nil || out.Triage.Issue == 0 {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	gh.Issue("owner/repo", out.Triage.Issue).CreatedAt = now
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("the chat's own fix, shipped before its issue existed, does not count: %v", err)
	}
	if got := triageOf(t, cfg, "fb_1").FixCommits; len(got) != 1 || got[0] != "owner/repo@eeeeeeeeeeee" {
		t.Fatalf("fix commits %v: only the one shipped since the chat began", got)
	}
	// Once the issue reopens as a regression, the old fix no longer counts.
	if err := gh.SetState("owner/repo", out.Triage.Issue, "open", "reopened"); err != nil {
		t.Fatal(err)
	}
	gh.Issue("owner/repo", out.Triage.Issue).OpenedAt = now.Add(time.Hour)
	if err := requireFix(cfg, "fb_1", ""); err == nil {
		t.Fatal("the old shipped fix passed the gate after the issue reopened")
	}
	// A live chat still needs a commit that names its issue: its shipped commits alone do not count.
	j.Answers = []issuestest.Answer{issuestest.Bug("Replies are lost again", "s", "Sync"), issuestest.MatchAnswer(0, 0)}
	save("fb_2")
	if out, err := triageChat(context.Background(), cfg, "fb_2", "", "replies vanish again", issues.Options{ForceBug: true}); err != nil || out.Triage.Issue == 0 {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	if err := requireFix(cfg, "fb_2", ""); err == nil {
		t.Fatal("a live chat passed on shipped commits that never name its issue")
	}
}

func TestAnUnreadableBranchDoesNotHideAFixTheTimelineProves(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	gh.BranchErr = errors.New("server error")
	if err := requireFix(cfg, "fb_1", ""); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("no fix anywhere and an unreadable branch: %v", err)
	}
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("c", 40), Date: now.Add(-24 * time.Hour).Format(time.RFC3339), Message: "fix(save): keep the form\n\nRefs #1", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "owner/repo#1")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("the timeline's fix was lost to the branch error: %v", err)
	}
}

func TestTheReleaseSweepReadsEachBranchOnce(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	for _, id := range []string{"fb_1", "fb_2", "fb_3"} {
		tr := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 1, Action: issues.ActionLinked, DecidedAt: now.Add(-time.Hour), CycleStart: now.Add(-time.Hour)}
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: id, Repo: "owner/repo", Triage: &tr}); err != nil {
			t.Fatal(err)
		}
	}
	gh.Add("owner/repo", 1, "Save does nothing", "open", "", "bug").CreatedAt = now.Add(-2 * time.Hour)
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) { return []byte(`[]`), nil }
	if _, err := closeReleasedIssues(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if gh.BranchCalls != 1 {
		t.Fatalf("read the branch %d times for three chats on one repo", gh.BranchCalls)
	}
}

func TestATruncatedBranchHoldsTheCloseBackButStillPassesTheGate(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	sha := strings.Repeat("c", 40)
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: "2026-03-09T00:00:00Z", Message: "fix(save): keep the form\n\nRefs #1", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}})
	gh.BranchErr = fmt.Errorf("list: %w", issues.ErrBranchTruncated)
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a fix in the truncated list does not count: %v", err)
	}
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(`[{"tag_name":"v1.4.0","name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+sha+"..."):
			return []byte(`{"status":"ahead"}`), nil
		}
		return []byte(`{}`), nil
	}
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 0 || gh.Issue("owner/repo", 1).State != "open" {
		t.Fatalf("closed on a truncated history: n=%d err=%v", n, err)
	}
}

func TestAnExpiredChatDoesNotHoldBackTheReleaseCloseOfItsRepo(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-48*time.Hour))
	gh.Add("owner/repo", 7, "Old bug", "open", "", "bug")
	gh.Add("owner/repo", 8, "Older bug", "open", "", "bug")
	watched := func(id string, issue int, age time.Duration) {
		tr := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: issue, Action: issues.ActionLinked, DecidedAt: now.Add(-age), CycleStart: now.Add(-age)}
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: id, Repo: "owner/repo", Triage: &tr}); err != nil {
			t.Fatal(err)
		}
	}
	watched("fb_expired", 8, 200*24*time.Hour) // past the watch window: the sweep skips it
	watched("fb_old", 7, 80*24*time.Hour)      // in the window, but older than the cut-off list reaches
	sha := strings.Repeat("c", 40)
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: strings.Repeat("0", 40), Date: now.Add(-60 * time.Hour).Format(time.RFC3339), Message: "chore: older"})
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: "2026-03-09T00:00:00Z", Message: "fix(save): keep the form\n\nRefs #1"})
	gh.BranchErr = fmt.Errorf("list: %w", issues.ErrBranchTruncated)
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(`[{"tag_name":"v1.4.0","name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+sha+"..."):
			return []byte(`{"status":"ahead"}`), nil
		}
		return []byte(`{}`), nil
	}
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 || gh.Issue("owner/repo", 1).State != "closed" {
		t.Fatalf("the cut-off list reaches the live issue's cycle: n=%d err=%v %+v", n, err, gh.Issue("owner/repo", 1))
	}
	if want := now.Add(-80 * 24 * time.Hour); !gh.BranchSince.Equal(want) || gh.BranchCalls != 1 {
		t.Fatalf("read the branch %d times from %s, want once from %s: the expired chat widened it", gh.BranchCalls, gh.BranchSince, want)
	}
	if gh.Issue("owner/repo", 7).State != "open" {
		t.Fatal("an issue the cut-off list does not reach was closed")
	}
}

func TestAFinishedChatsShippedFixThatNamesItsIssueStillCounts(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	gh.Add("owner/repo", 5, "Save does nothing", "open", "", "bug").CreatedAt = now.Add(-30 * 24 * time.Hour)
	fix := strings.Repeat("9", 40)
	// The fix names the issue and is in its cycle, but predates the first-seen given by hand.
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: fix, Date: now.Add(-20 * 24 * time.Hour).Format(time.RFC3339), Message: "fix: save\n\nRefs #5", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "")
	tr := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 5, Action: issues.ActionLinked, Finished: true, ReportAt: now.Add(-10 * 24 * time.Hour), DecidedAt: now, CycleStart: now.Add(-30 * 24 * time.Hour)}
	shippedRec := fmt.Sprintf(`{"commits":[{"sha":"%s","url":"https://github.com/owner/repo/commit/%s"}]}`, fix, fix)
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", Triage: &tr, Shipped: json.RawMessage(shippedRec)}); err != nil {
		t.Fatal(err)
	}
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a fix that names its issue in its cycle was refused: %v", err)
	}
}

func TestACutOffListEndingOnTheCycleStartIsNotWhole(t *testing.T) {
	since := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	at := func(d time.Time) []issues.CommitInfo { return []issues.CommitInfo{{Date: d.Format(time.RFC3339)}} }
	if coversSince(at(since), since) {
		t.Error("a list cut off at the cycle's own second may have left a commit of that second out")
	}
	if !coversSince(at(since.Add(-time.Second)), since) {
		t.Error("a list reaching before the cycle covers it")
	}
}

func TestAChatLinkedToAReopenedIssueNeedsAFixForTheRegression(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	i := gh.Add("owner/repo", 5, "Save does nothing", "open", "", "bug")
	i.CreatedAt, i.OpenedAt = now.Add(-30*24*time.Hour), now.Add(-5*24*time.Hour) // reopened before the chat joined
	old := strings.Repeat("9", 40)
	gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: old, Date: now.Add(-8 * 24 * time.Hour).Format(time.RFC3339), Message: "fix: save", Files: []issues.File{{Name: "Tests/SaveTests.swift"}}}, "")
	tr := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 5, Action: issues.ActionLinked, Finished: true, ReportAt: now.Add(-10 * 24 * time.Hour), DecidedAt: now, CycleStart: now.Add(-5 * 24 * time.Hour)}
	shippedRec := fmt.Sprintf(`{"commits":[{"sha":"%s","url":"https://github.com/owner/repo/commit/%s"}]}`, old, old)
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", Triage: &tr, Shipped: json.RawMessage(shippedRec)}); err != nil {
		t.Fatal(err)
	}
	if err := requireFix(cfg, "fb_1", ""); err == nil {
		t.Fatal("a fix shipped before the issue reopened passed for the regression")
	}
}

func TestTheReleaseSweepReadsTheBranchFromEachIssuesSettledCycle(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-time.Hour)) // no cycle start saved: the cycle is the issue's own opening
	gh.Issue("owner/repo", 1).CreatedAt = now.Add(-72 * time.Hour)
	sha := strings.Repeat("c", 40)
	gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: now.Add(-48 * time.Hour).Format(time.RFC3339), Message: "fix(save): keep the form\n\nRefs #1"})
	oldAPI := ghAPI
	t.Cleanup(func() { ghAPI = oldAPI })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(`[{"tag_name":"v1.4.0","name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"2026-03-09T12:00:00Z"}]`), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"+sha+"..."):
			return []byte(`{"status":"ahead"}`), nil
		}
		return []byte(`{}`), nil
	}
	if n, err := closeReleasedIssues(context.Background(), cfg); err != nil || n != 1 {
		t.Fatalf("a fix between the issue's opening and the triage was missed: n=%d err=%v", n, err)
	}
}

func TestACancelledReleaseSweepMakesNoCalls(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now.Add(-time.Hour))
	gh.FailOpenedAt = errors.New("must not be called")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := closeReleasedIssues(ctx, cfg); !errors.Is(err, context.Canceled) || gh.OpenedAtCalls != 0 {
		t.Fatalf("err=%v, %d calls after cancel", err, gh.OpenedAtCalls)
	}
}

func TestIssueAuditAcceptsReleaseClosingCommentsAndSkipsNotPlanned(t *testing.T) {
	for _, tc := range []struct {
		name    string
		comment string
		reason  string
		reopen  bool
		old     bool
		human   bool
		wantGap bool
	}{
		{"release automation", "Included in ios-v1.40.2", "completed", false, false, false, false},
		{"linked release tag", "Fixed on main in `12345678`. Included in [ios-v1.40.2](https://github.com/owner/repo/releases/tag/ios-v1.40.2).", "completed", false, false, false, false},
		{"runner release comment", "Fixed in v1.2.3: https://github.com/owner/repo/releases/tag/v1.2.3", "completed", false, false, false, false},
		{"release tags link", "Fixed on main in `abc1234`. Release tags: [ios-v1.40.2](https://github.com/owner/repo/releases/tag/ios-v1.40.2)", "completed", false, false, false, false},
		{"first release tags containing it", "Fixed on main in [abc1234](https://github.com/owner/repo/commit/abc1234) (#12). First release tags containing it: [ios-v1.40.2](https://github.com/owner/repo/releases/tag/ios-v1.40.2), [v1.40.2](https://github.com/owner/repo/releases/tag/v1.40.2).", "completed", false, false, false, false},
		{"it shipped in", "The hang was fixed in abc1234 by switching to screenshots. It shipped in [ios-v1.40.2](https://github.com/owner/repo/releases/tag/ios-v1.40.2).", "completed", false, false, false, false},
		{"plain it shipped in", "It shipped in worker-v1.40.2.", "completed", false, false, false, false},
		{"released in", "Released in v1.40.2. The release run and deploy are green.", "completed", false, false, false, false},
		{"release page link alone", "The release train published [ios-v1.40.2](https://github.com/owner/repo/releases/tag/ios-v1.40.2) from main.", "completed", false, false, false, false},
		{"release tags with no tag yet", "Release tags: none yet. It ships in the next release.", "completed", false, false, false, true},
		{"releases page without a tag", "See https://github.com/owner/repo/releases for the next one.", "completed", false, false, false, true},
		{"not planned", "", "not_planned", false, false, false, false},
		{"unrelated version mention", "I reproduced this in ios-v1.40.2", "completed", false, false, false, true},
		{"unversioned closing note", "Included in the next release", "completed", false, false, false, true},
		{"old release before reopen", "Included in ios-v1.40.2", "completed", true, false, false, true},
		{"release before this chat joined a never-reopened issue", "Included in ios-v1.40.1", "completed", false, true, false, true},
		{"matching comment from a human", "Included in ios-v1.40.2", "completed", false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{StateDir: t.TempDir()}
			gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
			now := time.Now().UTC()
			withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
			trackedBug(t, cfg, gh, now.Add(-time.Hour))
			if tc.reason == "not_planned" {
				if err := updateTriage(cfg, "fb_1", 1, func(cur *issues.Triage) { cur.NoFixReason = "Out of scope." }); err != nil {
					t.Fatal(err)
				}
			}
			if tc.comment != "" {
				comment := issues.IssueComment{Body: tc.comment, Author: "jai-agents[bot]", CreatedAt: now}
				if tc.old {
					comment.CreatedAt = now.Add(-2 * time.Hour)
				}
				if tc.human {
					comment.Author = "octocat"
				}
				if err := gh.AddComment("owner/repo", 1, comment); err != nil {
					t.Fatal(err)
				}
			}
			if err := gh.SetState("owner/repo", 1, "closed", tc.reason); err != nil {
				t.Fatal(err)
			}
			if tc.reopen {
				if err := gh.SetState("owner/repo", 1, "open", "reopened"); err != nil {
					t.Fatal(err)
				}
				if err := gh.SetState("owner/repo", 1, "closed", tc.reason); err != nil {
					t.Fatal(err)
				}
			}
			got := issueAudit(cfg, 7)
			want := []string(nil)
			if tc.wantGap {
				want = []string{"fb_1: owner/repo#1 is closed with no release tag"}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestAReleaseClockFYICopyIsSkippedAtClaimWithNoModelAndHoldsNothing(t *testing.T) {
	s := &claimServer{text: "FYI copy: the Example CI workspace already has this item (note n_0123456789abcdef01234567).\n" +
		"[Release Clock] Red main: owner/repo\nKind: Red main\nRepo: owner/repo\n\n" +
		"Nothing to start here: the workspace works on it."}
	cfg, wc := s.start(t)
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Main is red", "CI fails on main.", "CI"), issuestest.MatchAnswer(0, 0)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())

	ev := deliver(t, cfg, wc, "m1", true)
	tg := triageOf(t, cfg, "fb_1")
	if tg.Status != issues.StatusDone || tg.Action != issues.ActionSkipped || tg.Issue != 0 || len(gh.Writes) != 0 {
		t.Fatalf("%+v writes=%v", tg, gh.Writes)
	}
	if len(j.Prompts) != 0 {
		t.Errorf("the judge was asked: %v", j.Prompts)
	}
	if !strings.Contains(ev.Summary, "FYI copy; workspace note n_0123456789abcdef01234567 owns it") {
		t.Errorf("event does not name the note: %s", ev.Summary)
	}
	if err := requireTriaged(cfg, "fb_1"); err != nil {
		t.Errorf("an FYI copy holds delegate and spawn: %v", err)
	}
}
