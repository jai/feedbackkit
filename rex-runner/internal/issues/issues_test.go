package issues_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
)

// All names, hosts and texts here are made up.

var sentAt = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

func report(text string) issues.Report {
	return issues.Report{Chat: "fb_0000000000000001", Title: "Tapping Save does nothing", Text: text, At: sentAt}
}

func tracker(t *testing.T, gh *issuestest.GitHub, answers ...issuestest.Answer) (issues.Tracker, *issuestest.Judge) {
	t.Helper()
	gate, err := issues.NewGate([]string{`build-box-\d+`}, []string{"Robin Example"})
	if err != nil {
		t.Fatal(err)
	}
	j := &issuestest.Judge{Answers: answers}
	return issues.Tracker{GH: gh, Judge: j, Gate: gate, Now: func() time.Time { return sentAt.Add(time.Minute) }}, j
}

func TestAlarmsAndTestPingsNeedNoModel(t *testing.T) {
	cases := map[string]string{
		"[Release Clock] Release stuck: Example App v1.2.3": issues.KindAlarm,
		"E2E fbe2e-123 for owner/repo#1. Reply ok.":         issues.KindTest,
		"[Cutover test 2] Please reply ack":                 issues.KindTest,
	}
	for text, want := range cases {
		tr, j := tracker(t, issuestest.NewGitHub(nil))
		out := tr.Triage(context.Background(), report(text), "owner/app", nil, issues.Options{})
		if out.Triage.Status != issues.StatusDone || out.Triage.Kind != want || out.Triage.Issue != 0 {
			t.Errorf("%q: %+v", text, out.Triage)
		}
		if len(j.Prompts) != 0 {
			t.Errorf("%q asked the judge", text)
		}
	}
}

// fyiCopy is the release clock's FYI copy of an item a workspace already has, as the release clock service writes it.
const fyiCopy = "FYI copy: the Example CI workspace already has this item (note n_0123456789abcdef01234567).\n" +
	"[Release Clock] Red main: owner/app\n" +
	"Kind: Red main\n" +
	"Repo: owner/app\n" +
	"Commit: 0123456\n" +
	"Workflow run: https://example.com/runs/1\n" +
	"\n" +
	"Nothing to start here: the workspace works on it."

func TestAnFYICopyIsSkippedForItsWorkspaceWithNoModel(t *testing.T) {
	for name, text := range map[string]string{"LF": fyiCopy, "CRLF": strings.ReplaceAll(fyiCopy, "\n", "\r\n")} {
		gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
		tr, j := tracker(t, gh, issuestest.Bug("Main is red", "CI fails on main.", "CI"), issuestest.MatchAnswer(0, 0))
		out := tr.Triage(context.Background(), report(text), "owner/app", nil, issues.Options{})
		tg := out.Triage
		if tg.Status != issues.StatusDone || tg.Action != issues.ActionSkipped || tg.Issue != 0 || len(gh.Writes) != 0 {
			t.Fatalf("%s: %+v writes=%v", name, tg, gh.Writes)
		}
		if want := "FYI copy; workspace note n_0123456789abcdef01234567 owns it"; tg.SkipReason != want || tg.Reason != want {
			t.Errorf("%s: reason %q, skip reason %q", name, tg.Reason, tg.SkipReason)
		}
		if len(j.Prompts) != 0 {
			t.Errorf("%s: the judge was asked: %v", name, j.Prompts)
		}
	}
}

func TestAnFYICopyMarkedABugByHandStillGetsAnIssue(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	tr, _ := tracker(t, gh, issuestest.Bug("Main is red", "CI fails on main.", "CI"), issuestest.MatchAnswer(0, 0))
	out := tr.Triage(context.Background(), report(fyiCopy), "owner/app", nil, issues.Options{ForceBug: true})
	if out.Triage.Action != issues.ActionOpened || out.Triage.Issue == 0 || out.Triage.SkipReason != "" {
		t.Fatalf("%+v", out.Triage)
	}
}

func TestOnlyTheExactFYITemplateIsSkipped(t *testing.T) {
	first, rest, _ := strings.Cut(fyiCopy, "\n")
	cases := map[string]string{
		"a Release Clock alarm with no FYI line": rest,
		"a person quoting it mid-text":           "Saw this in the app: " + first + " and then Save broke. Please fix.",
		"the FYI line not first":                 "Heads up\n" + fyiCopy,
		"no note id":                             strings.Replace(fyiCopy, "(note n_0123456789abcdef01234567)", "(note)", 1),
		"no Release Clock title":                 first + "\nSave does nothing\n\nNothing to start here: the workspace works on it.",
		"no closing line":                        strings.TrimSuffix(fyiCopy, "Nothing to start here: the workspace works on it.") + "Please look.",
	}
	for name, text := range cases {
		gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
		tr, j := tracker(t, gh, issuestest.Bug("Save does nothing", "Tapping Save leaves the form open.", "Settings"), issuestest.MatchAnswer(0, 0))
		out := tr.Triage(context.Background(), report(text), "owner/app", nil, issues.Options{})
		if out.Triage.Action == issues.ActionSkipped || out.Triage.SkipReason != "" {
			t.Errorf("%s: skipped as an FYI copy: %+v", name, out.Triage)
			continue
		}
		if name == "a Release Clock alarm with no FYI line" {
			if out.Triage.Kind != issues.KindAlarm || len(j.Prompts) != 0 {
				t.Errorf("%s: not the alarm rule: %+v", name, out.Triage)
			}
			continue
		}
		if out.Triage.Kind != issues.KindBug || out.Triage.Issue == 0 || len(j.Prompts) == 0 {
			t.Errorf("%s: not triaged by the judge: %+v", name, out.Triage)
		}
	}
}

func TestARequestGetsNoIssue(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	tr, _ := tracker(t, gh, issuestest.Request())
	out := tr.Triage(context.Background(), report("Could the list also sort by name?"), "owner/app", nil, issues.Options{})
	if out.Triage.Status != issues.StatusDone || out.Triage.Kind != issues.KindRequest || len(gh.Writes) != 0 {
		t.Fatalf("%+v writes=%v", out.Triage, gh.Writes)
	}
}

func TestANewBugOpensAnIssueFromTheTemplate(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Add("owner/app", 7, "Dark mode colors wrong", "open", "", "feedback", "bug")
	tr, _ := tracker(t, gh, issuestest.Bug("Save button does nothing", "Tapping Save leaves the form open.", "Settings"), issuestest.MatchAnswer(7, 0.6))
	r := report("Robin Example here: the Save button on settings does nothing")
	r.Build = "1.2.3 (45)"
	out := tr.Triage(context.Background(), r, "owner/app", nil, issues.Options{})
	tg := out.Triage
	if tg.Status != issues.StatusDone || tg.Action != issues.ActionOpened || tg.Issue != 8 || tg.Related != 7 {
		t.Fatalf("%+v", tg)
	}
	i := gh.Issue("owner/app", 8)
	for _, want := range []string{"**Symptom:** Tapping Save leaves the form open.", "**Where:** Settings · iPhone · build 1.2.3 (45)", "**First seen:** 2026-03-04, in Feedback chat fb_0000000000000001.", "Possibly related: #7", "<!-- feedbackkit-chat: fb_0000000000000001 -->"} {
		if !strings.Contains(i.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, i.Body)
		}
	}
	if strings.Contains(i.Body, "Robin") || strings.Contains(i.Body, "as sent") {
		t.Errorf("a public issue carries the sender's words:\n%s", i.Body)
	}
	if i.Title != "Save button does nothing" || strings.Join(i.Labels, ",") != "feedback,bug" {
		t.Errorf("title %q labels %v", i.Title, i.Labels)
	}
}

func TestAPrivateRepoAlsoGetsTheReportAsSent(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/private-app": true})
	tr, _ := tracker(t, gh, issuestest.Bug("Save button does nothing", "Nothing happens.", "Settings"), issuestest.MatchAnswer(0, 0))
	out := tr.Triage(context.Background(), report("Save does nothing\nsecond line"), "owner/private-app", nil, issues.Options{})
	body := gh.Issue("owner/private-app", out.Triage.Issue).Body
	if !strings.Contains(body, "> Save does nothing\n> second line") {
		t.Fatalf("body:\n%s", body)
	}
}

func TestPrivateDetailsInAPublicIssueFailClosed(t *testing.T) {
	leaks := map[string]string{
		"an email":          "Mail robin@example.com about it",
		"a phone number":    "Call +66 81 234 5678",
		"an @-name":         "As @someone said",
		"a URL":             "See https://example.org/x",
		"a host":            "Runs on box.tail1234.ts.net",
		"an IP address":     "Server 10.1.2.3 is down",
		"a home path":       "Crash in /Users/robin/app",
		"money":             "Shows ฿1,200 wrong",
		"health":            "My heart rate graph is empty",
		"a private name":    "Robin Example saw it",
		"a private pattern": "Only on build-box-7",
	}
	for what, symptom := range leaks {
		gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
		tr, _ := tracker(t, gh, issuestest.Bug("Graph is empty", symptom, "Charts"), issuestest.MatchAnswer(0, 0))
		out := tr.Triage(context.Background(), report("x"), "owner/app", nil, issues.Options{})
		i := gh.Issue("owner/app", out.Triage.Issue)
		if !out.Triage.Gated || i.Title != "Bug in Charts" || strings.Contains(i.Body, symptom) || !strings.Contains(i.Body, "The details are private.") {
			t.Errorf("%s went out: title %q body %q", what, i.Title, i.Body)
		}
	}
}

func TestAnUnknownRepoCountsAsPublic(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{}) // Private fails
	gh.Repos = nil
	gh.Issues = map[string]*issuestest.FakeIssue{}
	tr, _ := tracker(t, gh, issuestest.Bug("Graph is empty", "Robin Example saw it", "Charts"), issuestest.MatchAnswer(0, 0))
	out := tr.Triage(context.Background(), report("the words as sent"), "owner/app", nil, issues.Options{})
	if !out.Triage.Gated || strings.Contains(gh.Issue("owner/app", out.Triage.Issue).Body, "as sent") {
		t.Fatalf("%+v", out.Triage)
	}
}

func TestARepeatOfAClosedBugReopensItAsARegressionAndUnlinkPutsItBack(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Add("owner/app", 3, "Save button does nothing", "closed", "completed", "feedback", "bug")
	tr, _ := tracker(t, gh, issuestest.Bug("Save does nothing again", "Tapping Save leaves the form open.", "Settings"), issuestest.MatchAnswer(3, 0.9))
	out := tr.Triage(context.Background(), report("save broke again"), "owner/app", nil, issues.Options{})
	tg := out.Triage
	old := gh.Issue("owner/app", 3)
	if tg.Action != issues.ActionReopened || tg.Issue != 3 || tg.PriorState != "closed" || old.State != "open" || !strings.Contains(strings.Join(old.Labels, ","), "regression") || len(old.Comments) != 1 {
		t.Fatalf("triage %+v issue %+v", tg, old)
	}
	if _, ok := gh.Issues["owner/app#4"]; ok {
		t.Fatal("a repeat opened a new issue")
	}

	un, err := tr.Unlink(context.Background(), report("save broke again"), tg, "the sender replied \"not #3\"", issues.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if old.State != "closed" || old.StateReason != "completed" || strings.Contains(strings.Join(old.Labels, ","), "regression") {
		t.Errorf("#3 was not put back: %+v", old)
	}
	if un.Triage.Issue != 4 || un.Triage.Related != 3 || len(un.Triage.Overrides) != 1 || un.Triage.Overrides[0].From != 3 || un.Triage.Overrides[0].To != 4 {
		t.Errorf("after unlink: %+v", un.Triage)
	}
}

func TestAnOpenMatchIsLinkedAndAWeakOneIsNot(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Add("owner/app", 5, "Save button does nothing", "open", "", "bug")
	tr, _ := tracker(t, gh, issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(5, 0.85))
	out := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{})
	if out.Triage.Action != issues.ActionLinked || out.Triage.Issue != 5 || gh.Issue("owner/app", 5).State != "open" {
		t.Fatalf("%+v", out.Triage)
	}
	tr2, _ := tracker(t, gh, issuestest.Bug("Save does nothing", "s", "Settings"), issuestest.MatchAnswer(5, 0.3))
	out = tr2.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{})
	if out.Triage.Action != issues.ActionOpened || out.Triage.Related != 0 {
		t.Fatalf("a weak match: %+v", out.Triage)
	}
}

func TestAMadeUpMatchNumberIsNoMatch(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Add("owner/app", 5, "Other bug", "open", "", "bug")
	tr, _ := tracker(t, gh, issuestest.Bug("Save", "s", "Settings"), issuestest.MatchAnswer(99, 0.99))
	out := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{})
	if out.Triage.Action != issues.ActionOpened || out.Triage.Issue == 99 {
		t.Fatalf("%+v", out.Triage)
	}
}

func TestAFailureLeavesTheTriagePendingAndCountsTries(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	tr, _ := tracker(t, gh, issuestest.Answer{When: "You sort", Err: errors.New("model down")})
	first := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{})
	if first.Triage.Status != issues.StatusPending || !strings.Contains(first.Triage.Error, "model down") || first.Triage.Attempts != 1 {
		t.Fatalf("%+v", first.Triage)
	}
	gh.FailList = errors.New("rate limited")
	tr2, _ := tracker(t, gh, issuestest.Bug("Save", "s", "Settings"))
	second := tr2.Triage(context.Background(), report("save"), "owner/app", &first.Triage, issues.Options{})
	if second.Triage.Status != issues.StatusPending || second.Triage.Attempts != 2 || !second.Triage.Since.Equal(first.Triage.Since) {
		t.Fatalf("%+v", second.Triage)
	}
}

func TestAFinishedChatGetsAClosedIssueAndADryRunWritesNothing(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Add("owner/app", 2, "Old bug", "closed", "completed", "bug")
	tr, _ := tracker(t, gh, issuestest.Bug("Save", "s", "Settings"), issuestest.MatchAnswer(0, 0))
	dry := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{DryRun: true, Closed: true})
	if len(gh.Writes) != 0 || dry.Rendered == nil || dry.Rendered.Title != "Save" {
		t.Fatalf("dry run: writes %v, %+v", gh.Writes, dry)
	}
	out := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{Closed: true})
	if i := gh.Issue("owner/app", out.Triage.Issue); i.State != "closed" || i.StateReason != "completed" {
		t.Fatalf("%+v", i)
	}
	tr2, _ := tracker(t, gh, issuestest.Bug("Old bug", "s", "Settings"), issuestest.MatchAnswer(2, 0.95))
	linked := tr2.Triage(context.Background(), report("old"), "owner/app", nil, issues.Options{Closed: true})
	if linked.Triage.Action != issues.ActionLinked || gh.Issue("owner/app", 2).State != "closed" {
		t.Fatalf("a finished chat reopened its match: %+v", linked.Triage)
	}
}

func TestCommitsReferenceTheirIssueOnlyInTheSameRepo(t *testing.T) {
	cases := []struct {
		msg, commitRepo string
		want            bool
	}{
		{"fix(save): keep the form\n\nRefs #12", "owner/app", true},
		{"Refs owner/app#12", "owner/kit", true},
		{"refs: #12", "owner/app", true},
		{"Fixes #12", "owner/app", true},
		{"Refs #12", "owner/kit", false},
		{"Refs other/app#12", "owner/app", false},
		{"Refs #123", "owner/app", false},
		{"see #12", "owner/app", false},
		{"https://github.com/owner/app/issues/12", "owner/kit", true},
		{"https://github.com/owner/app/issues/120", "owner/kit", false},
	}
	for _, c := range cases {
		if got := issues.References(c.msg, c.commitRepo, "owner/app", 12); got != c.want {
			t.Errorf("References(%q, %s) = %v", c.msg, c.commitRepo, got)
		}
	}
}

func TestTestFilesAndTestsNamedAfterTheIssue(t *testing.T) {
	tests := [][]string{
		{"rex-runner/cmd/x/main_test.go"}, {"Tests/AppTests/SaveTests.swift"}, {"worker/test/unit/save.test.ts"},
		{"runner/tests/unit/test_save.py"}, {"src/save.spec.tsx"}, {"AppUITests/SaveUITest.swift"},
	}
	for _, names := range tests {
		if !issues.TouchesTest([]issues.File{{Name: names[0]}}) {
			t.Errorf("%s is a test file", names[0])
		}
	}
	for _, name := range []string{"Sources/Save.swift", "README.md", "testdata.json"} {
		if issues.TouchesTest([]issues.File{{Name: name}}) {
			t.Errorf("%s is not a test file", name)
		}
	}
	named := []issues.File{{Name: "Tests/SaveTests.swift", Patch: "+ func testIssue12SaveKeepsTheForm()"}}
	if !issues.NamesIssueInTest(named, 12) || issues.NamesIssueInTest(named, 1) {
		t.Error("NamesIssueInTest")
	}
}

func TestTheJudgesAnswerIsReadFromProseAndBadKindsFail(t *testing.T) {
	j := &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Say: `Sure: {"kind":"feature","confidence":2}`}}}
	if _, err := issues.Classify(context.Background(), j, report("x")); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
	j = &issuestest.Judge{Answers: []issuestest.Answer{{When: "You sort", Say: "Here it is:\n{\"kind\":\"BUG\",\"confidence\":7,\"reason\":\"r\",\"fields\":{\"title\":\"  A   title  \",\"symptom\":\"s\",\"expected\":\"e\"}}\nDone."}}}
	c, err := issues.Classify(context.Background(), j, report("x"))
	if err != nil || c.Kind != issues.KindBug || c.Confidence != 1 || c.Fields.Title != "A title" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestARetryAfterAPartFailedNeverOpensASecondIssue(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.FailClose = errors.New("server error")
	tr, j := tracker(t, gh, issuestest.Bug("Save", "s", "Settings"), issuestest.MatchAnswer(0, 0))
	first := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{Closed: true})
	if first.Triage.Status != issues.StatusPending || first.Triage.Issue != 1 || !first.Triage.Finished {
		t.Fatalf("%+v", first.Triage)
	}
	asked := len(j.Prompts)
	second := tr.Triage(context.Background(), report("save"), "owner/app", &first.Triage, issues.Options{})
	if second.Triage.Status != issues.StatusDone || second.Triage.Issue != 1 || gh.Issue("owner/app", 1).State != "closed" {
		t.Fatalf("%+v", second.Triage)
	}
	if _, ok := gh.Issues["owner/app#2"]; ok || len(j.Prompts) != asked {
		t.Fatal("the retry asked the judge again or opened a second issue")
	}
}

func TestAnUnlinkedChatsNewIssueCarriesNothingOfTheOldOnesLife(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Add("owner/app", 3, "Save does nothing", "open", "", "bug")
	tr, _ := tracker(t, gh, issuestest.Bug("Save", "s", "Settings"), issuestest.MatchAnswer(3, 0.9))
	out := tr.Triage(context.Background(), report("save"), "owner/app", nil, issues.Options{})
	linked := out.Triage
	linked.ClosedTag, linked.FixCommits, linked.NoFixReason = "v1.0.0", []string{"owner/app@abc"}, "none"
	un, err := tr.Unlink(context.Background(), report("save"), linked, "not #3", issues.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if un.Triage.ClosedTag != "" || un.Triage.FixCommits != nil || un.Triage.NoFixReason != "" || un.Triage.DecidedAt.IsZero() {
		t.Fatalf("%+v", un.Triage)
	}
}

func TestANonLatinPrivateNameIsCaught(t *testing.T) {
	g, err := issues.NewGate(nil, []string{"สมชาย"})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Check("สมชาย cannot save")) == 0 {
		t.Fatal("a Thai name went through")
	}
}

func TestATimelineTooLongToReadIsAnErrorNotAPartialList(t *testing.T) {
	page := "[" + strings.TrimSuffix(strings.Repeat(`{"event":"commented"},`, 100), ",") + "]"
	gh := issues.GH{Do: func(repo, method, path string, body []byte) ([]byte, error) { return []byte(page), nil }}
	if _, err := gh.Referencing("owner/app", 1); err == nil {
		t.Fatal("a truncated timeline was read as whole")
	}
}

func TestIssueCycleCommentsReadOnlyTheCurrentCycle(t *testing.T) {
	gh := issues.GH{Do: func(repo, method, path string, body []byte) ([]byte, error) {
		if method != "GET" || path != "repos/owner/app/issues/7/timeline?per_page=100&page=1" {
			t.Fatalf("unexpected call: %s %s", method, path)
		}
		return []byte(`[
		  {"event":"commented","body":"Included in ios-v1.2.3"},
		  {"event":"closed"},
		  {"event":"reopened"},
		  {"event":"commented","body":"Included in ios-v1.2.4","user":{"login":"release[bot]"},"created_at":"2026-03-10T12:00:00Z"},
		  {"event":"closed"}
		]`), nil
	}}
	comments, err := gh.CycleComments("owner/app", 7)
	if err != nil || len(comments) != 1 || comments[0].Body != "Included in ios-v1.2.4" || comments[0].Author != "release[bot]" || comments[0].CreatedAt.IsZero() {
		t.Fatalf("comments=%q err=%v", comments, err)
	}
}
