package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func writeRows(t *testing.T, lines ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "overhaul")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "ledger.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLinkTiesAChatToANamedIssueAndLabelsIt(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	gh.Add("owner/repo", 7, "Lock Screen tap opens the wrong page", "open", "", "standard")
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "tap broke"}}}); err != nil {
		t.Fatal(err)
	}
	if out, err := linkChatTo(context.Background(), cfg, "fb_1", "", 7, false, issues.Options{DryRun: true}); err != nil || len(gh.Writes) != 0 || !strings.Contains(strings.Join(out.Plan, ";"), "label owner/repo#7 feedback,bug") {
		t.Fatalf("dry run: %+v %v %v", out.Plan, err, gh.Writes)
	}
	out, err := linkChatTo(context.Background(), cfg, "fb_1", "", 7, false, issues.Options{})
	if err != nil || out.Triage.Issue != 7 || out.Triage.Action != issues.ActionLinked || out.Triage.Status != issues.StatusDone {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	if l := strings.Join(gh.Issue("owner/repo", 7).Labels, ","); l != "standard,feedback,bug" {
		t.Fatalf("labels %s", l)
	}
	if err := requireTriaged(cfg, "fb_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 7, false, issues.Options{}); err != nil {
		t.Fatalf("a second link to the same issue: %v", err)
	}
	gh.Add("owner/repo", 8, "Other", "open", "", "feedback", "bug")
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 8, false, issues.Options{}); err == nil {
		t.Fatal("linked a tracked chat to another issue")
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_1", 7, "not #7", issues.Options{}); err != nil {
		t.Fatalf("a hand-made link cannot be undone: %v", err)
	}
}

func TestLinkingAFinishedChatToAClosedIssueLeavesItClosed(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	gh.Add("owner/repo", 7, "Save does nothing", "closed", "completed", "feedback", "bug")
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo"}); err != nil {
		t.Fatal(err)
	}
	out, err := linkChatTo(context.Background(), cfg, "fb_1", "", 7, false, issues.Options{Closed: true})
	if err != nil || gh.Issue("owner/repo", 7).State != "closed" || !out.Triage.Finished {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestRowsOpenOnceThroughTheGateAndAreReadBack(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false, "owner/private": true})
	gh.Add("owner/private", 4, "Old one", "open", "", "standard")
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	tracked := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "owner/repo", Issue: 9, Action: issues.ActionOpened}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_00000000000000aa", Repo: "owner/repo", Triage: &tracked}); err != nil {
		t.Fatal(err)
	}
	path := writeRows(t,
		`{"row":1,"chat":"fb_00000000000000aa","primary":true,"repo":"owner/repo","title":"Chat's own bug"}`,
		`{"row":2,"chat":"fb_00000000000000aa","repo":"owner/repo","title":"List is blank","symptom":"The list shows nothing","expected":"The list shows its items","area":"List","labels":["overhaul"]}`,
		`{"row":3,"repo":"owner/repo","title":"Settings crash","symptom":"Mail sam@example.com crashes it","area":"Settings"}`,
		`{"row":4,"repo":"owner/private","existing_issue":4,"labels":["overhaul"]}`,
		`{"row":5,"repo":"owner/repo","title":"Fixed already","closed":true}`,
	)
	dry, err := openRows(context.Background(), cfg, path, "", 0, true)
	if err != nil || len(gh.Writes) != 0 || len(dry) != 5 {
		t.Fatalf("dry run: %v %v %+v", err, gh.Writes, dry)
	}
	if dry[0].Skipped == "" || dry[1].Rendered == nil || !strings.Contains(dry[1].Rendered.Body, "Possibly related: #9") || !strings.Contains(dry[1].Rendered.Body, issues.RowMarker(rowSource(path)+"#row-2")) || strings.Contains(dry[1].Rendered.Body, "ledger.jsonl") {
		t.Fatalf("rows 1-2: %+v", dry[:2])
	}
	if !dry[2].Rendered.Gated || strings.Contains(dry[2].Rendered.Body, "example.com") || dry[2].Rendered.Title != "Bug in Settings" {
		t.Fatalf("row 3 passed the gate: %+v", dry[2].Rendered)
	}
	if dry[3].Action != issues.RowLabelled {
		t.Fatalf("row 4: %+v", dry[3])
	}
	got, err := openRows(context.Background(), cfg, path, "", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if got[1].Action != issues.RowCreated || got[2].Action != issues.RowCreated || got[3].Skipped != "past --limit" {
		t.Fatalf("batch 1: %+v", got)
	}
	if l := gh.Issue("owner/repo", got[1].Issue).Labels; strings.Join(l, ",") != "feedback,bug,overhaul" {
		t.Fatalf("labels %v", l)
	}
	got, err = openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || got[1].Action != "recorded" || got[3].Action != issues.RowLabelled || got[4].Action != issues.RowCreated {
		t.Fatalf("batch 2: %+v %v", got, err)
	}
	if gh.Issue("owner/repo", got[4].Issue).State != "closed" || strings.Join(gh.Issue("owner/private", 4).Labels, ",") != "standard,feedback,bug,overhaul" {
		t.Fatal("row 5 not closed, or row 4 not labelled")
	}
	creates := 0
	for _, w := range gh.Writes {
		if strings.HasPrefix(w, "create") {
			creates++
		}
	}
	if creates != 3 {
		t.Fatalf("%d issues created, want 3: %v", creates, gh.Writes)
	}
}

func TestARowWhoseIssueWasOpenedButNotRecordedIsFoundNotOpenedAgain(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t, `{"id":"b-1","repo":"owner/repo","title":"Settings crash"}`)
	i := gh.Add("owner/repo", 3, "Settings crash", "open", "", "feedback", "bug")
	i.Body = "text\n\n" + issues.RowMarker(rowSource(path)+"#b-1")
	i.CreatedAt = time.Now().UTC()
	// The earlier run said it would open the row, then stopped before recording the issue.
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, rowLedgerFile), map[string]rowRecord{rowSource(path) + "#b-1": {Repo: "owner/repo", At: time.Now().UTC().Add(-time.Minute), Pending: true}}); err != nil {
		t.Fatal(err)
	}
	got, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || got[0].Action != issues.RowFound || got[0].Issue != 3 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestABadRowStopsTheListBeforeAnythingIsWritten(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	for _, bad := range []string{
		`{"row":1,"repo":"owner/repo","title":"x","labels":["Private Name"]}`,
		`{"row":1,"repo":"not a repo","title":"x"}`,
		`{"row":1,"repo":"owner/repo"}`,
		`{"repo":"owner/repo","title":"no id"}`,
	} {
		path := writeRows(t, `{"row":9,"repo":"owner/repo","title":"fine"}`, bad)
		if _, err := openRows(context.Background(), cfg, path, "", 0, false); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if len(gh.Writes) != 0 {
		t.Fatalf("wrote %v", gh.Writes)
	}
}

func TestGroupedRowsShareOneIssueAndReleasedRowsGetNone(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t,
		`{"row":1,"repo":"owner/repo","group":"ci-alarms","title":"CI alarms repeat","labels":["overhaul"]}`,
		`{"row":2,"repo":"owner/repo","group":"ci-alarms","title":"another alarm"}`,
		`{"row":3,"repo":"owner/repo","state":"released"}`,
		`{"row":4,"repo":"owner/repo","group":"ci-alarms","title":"a third","state":"on-main"}`,
	)
	dry, err := openRows(context.Background(), cfg, path, "", 0, true)
	if err != nil || dry[0].Action != issues.RowCreated || dry[1].Action != "grouped" || dry[2].Skipped == "" || dry[3].Action != "grouped" {
		t.Fatalf("dry run: %+v %v", dry, err)
	}
	if !strings.Contains(dry[0].Rendered.Body, issues.RowMarker(rowSource(path)+"#group:ci-alarms")) {
		t.Fatalf("marker: %s", dry[0].Rendered.Body)
	}
	got, err := openRows(context.Background(), cfg, path, "", 1, false)
	if err != nil || got[0].Issue == 0 || got[1].Issue != got[0].Issue || got[3].Issue != got[0].Issue || len(gh.Writes) != 1 {
		t.Fatalf("%+v %v %v", got, err, gh.Writes)
	}
	again, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || again[1].Action != "recorded" || again[1].Issue != got[0].Issue || len(gh.Writes) != 1 {
		t.Fatalf("rerun: %+v %v", again, err)
	}
}

func TestARowAndAGroupWithLikeNamesNeverShareAnIssue(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t,
		`{"id":"group-x","repo":"owner/repo","title":"one bug"}`,
		`{"id":"a","repo":"owner/repo","group":"x","title":"another bug"}`,
	)
	got, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || got[0].Issue == got[1].Issue {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAGroupJoinsTheIssueItsFirstRowNames(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 5, "Alarms repeat", "open", "", "feedback", "bug")
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t,
		`{"row":1,"repo":"owner/repo","group":"g","existing_issue":5}`,
		`{"row":2,"repo":"owner/repo","group":"g","title":"another alarm"}`,
	)
	got, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || got[1].Issue != 5 || got[1].Action != "grouped" {
		t.Fatalf("%+v %v", got, err)
	}
	conflict := writeRows(t,
		`{"row":1,"repo":"owner/repo","group":"h","existing_issue":5}`,
		`{"row":2,"repo":"owner/repo","group":"h","existing_issue":6}`,
	)
	if _, err := openRows(context.Background(), cfg, conflict, "other/list.jsonl", 0, true); err == nil {
		t.Fatal("a group with two named issues was accepted")
	}
}

func TestARowOpenedButNotClosedIsClosedOnTheRerun(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t, `{"row":1,"repo":"owner/repo","title":"Fixed already","closed":true}`)
	gh.FailClose = errors.New("server error")
	if _, err := openRows(context.Background(), cfg, path, "", 0, false); err == nil {
		t.Fatal("the failed close was not reported")
	}
	got, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || got[0].Action != issues.RowFound || gh.Issue("owner/repo", got[0].Issue).State != "closed" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestALinkKeepsTheChatsOwnWordsForAnUndo(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	gh.Add("owner/repo", 7, "Lock Screen tap opens the wrong page", "open", "", "feedback", "bug")
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo", UserMessages: []state.UserMessage{{ID: "m1", Text: "The list stays blank after a refresh"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 7, false, issues.Options{}); err != nil {
		t.Fatal(err)
	}
	out, err := unlinkChat(context.Background(), cfg, "fb_1", 7, "not #7", issues.Options{})
	if err != nil || strings.Contains(gh.Issue("owner/repo", out.Triage.Issue).Title, "Lock Screen") || !strings.Contains(gh.Issue("owner/repo", out.Triage.Issue).Body, "blank after a refresh") {
		t.Fatalf("%+v %v %+v", out.Triage, err, gh.Issue("owner/repo", out.Triage.Issue))
	}
}

func TestALabelThatFailsTheGateStopsTheRow(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t, `{"row":1,"repo":"owner/repo","title":"x","labels":["office.internal"]}`)
	if _, err := openRows(context.Background(), cfg, path, "", 0, false); err == nil || len(gh.Writes) != 0 {
		t.Fatalf("%v %v", err, gh.Writes)
	}
	ok := writeRows(t, `{"row":1,"repo":"owner/repo","title":"x","labels":["overhaul","cause-1-proof","cause-2-one-owner","cause-3-performance","cause-4-silent","cause-5-scaffolding","cause-6-work-system"]}`)
	if _, err := openRows(context.Background(), cfg, ok, "plain/list.jsonl", 0, true); err != nil {
		t.Fatalf("plain labels were refused: %v", err)
	}
}

func TestAPullRequestIsNeverTakenForAnIssue(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Add("owner/repo", 7, "Some change", "open", "").PullRequest = true
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", Repo: "owner/repo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 7, false, issues.Options{}); err == nil {
		t.Fatal("linked a chat to a pull request")
	}
	path := writeRows(t, `{"row":1,"repo":"owner/repo","existing_issue":7}`)
	if _, err := openRows(context.Background(), cfg, path, "", 0, false); err == nil || len(gh.Writes) != 0 {
		t.Fatalf("%v %v", err, gh.Writes)
	}
}

func TestARecoveryCloseCountsTowardTheLimitAndABarePrimaryRowIsSkipped(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t,
		`{"row":1,"chat":"fb_00000000000000aa","primary":true,"repo":"owner/repo"}`,
		`{"row":2,"repo":"owner/repo","title":"Fixed already","closed":true}`,
		`{"row":3,"repo":"owner/repo","title":"Another"}`,
	)
	gh.FailClose = errors.New("server error")
	if _, err := openRows(context.Background(), cfg, path, "", 0, false); err == nil {
		t.Fatal("the failed close was not reported")
	}
	got, err := openRows(context.Background(), cfg, path, "", 1, false)
	if err != nil || got[0].Skipped == "" || got[1].Action != issues.RowFound || got[2].Skipped != "past --limit" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAnUnrecordedIssueWithoutAPendingIntentIsNotSearchedFor(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t, `{"id":"b-1","repo":"owner/repo","title":"Settings crash"}`)
	got, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil || got[0].Action != issues.RowCreated {
		t.Fatalf("%+v %v", got, err)
	}
	led, _ := loadRowLedger(cfg)
	if r := led[rowSource(path)+"#b-1"]; r.Pending || r.Issue != got[0].Issue {
		t.Fatalf("ledger %+v", r)
	}
}

func TestAMovedChatGivesUpTheIssueItOpened(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	gh.Add("owner/repo", 5, "Save does nothing (older)", "open", "", "Feedback", "Bug")
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, false, issues.Options{}); err == nil {
		t.Fatal("moved without --replace")
	}
	out, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, true, issues.Options{})
	if err != nil || out.Triage.Issue != 5 || triageOf(t, cfg, "fb_1").Issue != 5 {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	if i := gh.Issue("owner/repo", 1); i.State != "closed" || i.StateReason != "not_planned" {
		t.Fatalf("the opened issue was not given up: %+v", i)
	}
	if l := gh.Issue("owner/repo", 5).Labels; strings.Join(l, ",") != "Feedback,Bug" {
		t.Fatalf("labels were added again in another case: %v", l)
	}
}

func TestAMoveThatCannotGiveUpTheOldIssueKeepsTheChatAndCanBeRepeated(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	gh.Add("owner/repo", 5, "Save does nothing (older)", "open", "", "feedback", "bug")
	gh.FailClose = errors.New("server error")
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, true, issues.Options{}); err == nil || triageOf(t, cfg, "fb_1").Issue != 1 {
		t.Fatalf("%v %+v", err, triageOf(t, cfg, "fb_1"))
	}
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, true, issues.Options{}); err != nil || triageOf(t, cfg, "fb_1").Issue != 5 || gh.Issue("owner/repo", 1).State != "closed" {
		t.Fatalf("the repeat: %v %+v", err, triageOf(t, cfg, "fb_1"))
	}
}

func TestMovingAFinishedChatKeepsItFinished(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	if err := updateTriage(cfg, "fb_1", 1, func(cur *issues.Triage) { cur.Finished = true }); err != nil {
		t.Fatal(err)
	}
	gh.Add("owner/repo", 5, "Save does nothing (older)", "closed", "completed", "feedback", "bug")
	out, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, true, issues.Options{})
	if err != nil || !out.Triage.Finished || gh.Issue("owner/repo", 5).State != "closed" || triageReply(out.Triage) != "" {
		t.Fatalf("%+v %v", out.Triage, err)
	}
}

func TestMovingAChatOffASharedReopenHandsTheReopenOn(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	gh.Add("owner/repo", 3, "Save does nothing", "closed", "completed", "feedback", "bug")
	gh.Add("owner/repo", 5, "Another bug", "open", "", "feedback", "bug")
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
	if _, err := linkChatTo(context.Background(), cfg, "fb_a", "", 5, true, issues.Options{}); err != nil || gh.Issue("owner/repo", 3).State != "open" {
		t.Fatalf("%v %+v", err, gh.Issue("owner/repo", 3))
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_b", 3, "not #3", issues.Options{}); err != nil {
		t.Fatal(err)
	}
	if i := gh.Issue("owner/repo", 3); i.State != "closed" {
		t.Fatalf("the last chat could not put #3 back: %+v", i)
	}
}

func TestAFailedMoveToAClosedIssueKeepsItsHistoryForTheRetry(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": true})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	trackedBug(t, cfg, gh, time.Now().UTC())
	gh.Add("owner/repo", 5, "Save does nothing (older)", "closed", "completed", "feedback", "bug")
	gh.FailClose = errors.New("server error")
	if _, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, true, issues.Options{}); err == nil || gh.Issue("owner/repo", 5).State != "closed" {
		t.Fatalf("%v %+v", err, gh.Issue("owner/repo", 5))
	}
	out, err := linkChatTo(context.Background(), cfg, "fb_1", "", 5, true, issues.Options{})
	if err != nil || out.Triage.Action != issues.ActionReopened || out.Triage.PriorState != "closed" {
		t.Fatalf("%+v %v", out.Triage, err)
	}
	if _, err := unlinkChat(context.Background(), cfg, "fb_1", 5, "not #5", issues.Options{}); err != nil || gh.Issue("owner/repo", 5).State != "closed" {
		t.Fatalf("undo left #5 open: %v %+v", err, gh.Issue("owner/repo", 5))
	}
}

func TestTwoListsWithTheSameNameNeverShareARow(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/a": false, "owner/b": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	a := writeRows(t, `{"row":1,"repo":"owner/a","title":"Bug in a"}`)
	b := writeRows(t, `{"row":1,"repo":"owner/b","title":"Bug in b"}`)
	if _, err := openRows(context.Background(), cfg, a, "", 0, false); err != nil {
		t.Fatal(err)
	}
	got, err := openRows(context.Background(), cfg, b, "", 0, false)
	if err != nil || got[0].Action != issues.RowCreated || got[0].Repo != "owner/b" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := openRows(context.Background(), cfg, b, rowSource(a), 0, false); err == nil {
		t.Fatal("a row recorded for another repo was reused")
	}
}

func TestAListChangedBetweenRunsStopsInsteadOfGuessing(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/a": false, "owner/b": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t,
		`{"row":1,"repo":"owner/a","group":"x","title":"one"}`,
		`{"row":2,"repo":"owner/a","group":"y","title":"two"}`,
	)
	if _, err := openRows(context.Background(), cfg, path, "", 0, false); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(filepath.Dir(path), "moved.jsonl")
	if err := os.WriteFile(moved, []byte(`{"row":1,"repo":"owner/a","group":"y","title":"one"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openRows(context.Background(), cfg, moved, rowSource(path), 0, true); err == nil {
		t.Fatal("a row moved into another group's issue was accepted")
	}
	// A grouped issue left pending on one repo is never opened again on another.
	gh.FailClose = errors.New("server error")
	p2 := writeRows(t, `{"row":1,"repo":"owner/a","group":"z","title":"three","closed":true}`)
	if _, err := openRows(context.Background(), cfg, p2, "", 0, false); err == nil {
		t.Fatal("the failed close was not reported")
	}
	if err := os.WriteFile(p2, []byte(`{"row":1,"repo":"owner/b","group":"z","title":"three","closed":true}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openRows(context.Background(), cfg, p2, "", 0, false); err == nil {
		t.Fatal("a pending issue on owner/a was opened again on owner/b")
	}
}

func TestAGroupThatAdoptsARecordedRowKeepsItsIssueForLaterBatches(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/a": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t, `{"row":1,"repo":"owner/a","title":"one"}`)
	first, err := openRows(context.Background(), cfg, path, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	src := rowSource(path)
	if err := os.WriteFile(path, []byte(`{"row":1,"repo":"owner/a","group":"g","title":"one"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openRows(context.Background(), cfg, path, src, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"row":2,"repo":"owner/a","group":"g","title":"two"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := openRows(context.Background(), cfg, path, src, 0, false)
	if err != nil || got[0].Issue != first[0].Issue || got[0].Action != "grouped" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAGroupWithAHalfOpenedIssueDoesNotAdoptAnother(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/a": false})
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Now().UTC())
	path := writeRows(t, `{"row":1,"repo":"owner/a","title":"one"}`)
	if _, err := openRows(context.Background(), cfg, path, "", 0, false); err != nil {
		t.Fatal(err)
	}
	src := rowSource(path)
	gh.FailClose = errors.New("server error")
	if err := os.WriteFile(path, []byte(`{"row":2,"repo":"owner/a","group":"g","title":"two","closed":true}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openRows(context.Background(), cfg, path, src, 0, false); err == nil {
		t.Fatal("the failed close was not reported")
	}
	if err := os.WriteFile(path, []byte(`{"row":1,"repo":"owner/a","group":"g","title":"one"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openRows(context.Background(), cfg, path, src, 0, false); err == nil {
		t.Fatal("the half-opened group issue was replaced")
	}
	if led, _ := loadRowLedger(cfg); !led[src+"#group:g"].Pending {
		t.Fatal("the pending record was lost")
	}
}
