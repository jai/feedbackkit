package issues_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
)

// jai/prhub#220: the judge read "Approve" in a pull-request review app as a two-factor sign-in prompt, because it saw
// neither the screenshot nor which app the feedback came from. All apps and texts here are made up.

// Picture bytes as the judges sniff them: the first bytes of each type.
const (
	jpegBytes = "\xff\xd8\xff\xe0\x00\x10JFIF\x00"
	pngBytes  = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	gifBytes  = "GIF89a\x01\x00\x01\x00"
	webpBytes = "RIFF\x24\x00\x00\x00WEBPVP8 "
)

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrhub220TriageGivesTheJudgeTheAppWhatItIsAndItsScreenshots(t *testing.T) {
	dir := t.TempDir()
	shot := writeFile(t, filepath.Join(dir, "m_1-1.jpg"), jpegBytes)
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.Abouts = map[string]string{"owner/app": "Review your pull requests on a phone."}
	tr, j := tracker(t, gh, issuestest.Bug("Approve under the diff hides the diff", "The review box fills the screen.", "Diff review box"), issuestest.MatchAnswer(0, 0))
	r := report("I tapped Approve and the screen jumped up like this")
	r.App = "reviewer"
	r.Images = []string{shot, filepath.Join(dir, "m_1-video-1.mp4")}
	out := tr.Triage(context.Background(), r, "owner/app", nil, issues.Options{})
	if out.Triage.Status != issues.StatusDone || out.Triage.Issue == 0 {
		t.Fatalf("%+v", out.Triage)
	}
	for _, want := range []string{`"app":"reviewer"`, `"about":"Review your pull requests on a phone."`, `"screenshots":1`, `in the sense of the app it came from`, `"Approve" approves a change, not a sign-in`, `never copy other text from it`, `Never join two words with a slash`} {
		if !strings.Contains(j.Prompts[0], want) {
			t.Errorf("classify prompt lacks %s:\n%s", want, j.Prompts[0])
		}
	}
	if !slices.Equal(j.Images[0], []string{shot}) {
		t.Fatalf("judge shown %v, want only the screenshot", j.Images[0])
	}
	if len(j.Images) > 1 && len(j.Images[1]) != 0 {
		t.Fatalf("the match prompt is text only, got %v", j.Images[1])
	}
}

func TestPrhub220AnUnreadableAppDescriptionLeavesTheAppName(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	gh.FailAbout = os.ErrPermission // the one repo read fails: no description, and the repo counts as public
	tr, j := tracker(t, gh, issuestest.Request())
	r := report("Could the list be sorted by date?")
	r.App = "reviewer"
	out := tr.Triage(context.Background(), r, "owner/app", nil, issues.Options{})
	if out.Triage.Status != issues.StatusDone || out.Triage.Kind != issues.KindRequest {
		t.Fatalf("%+v", out.Triage)
	}
	if !strings.Contains(j.Prompts[0], `"app":"reviewer"`) || strings.Contains(j.Prompts[0], `"about":`) || !strings.Contains(j.Prompts[0], `"screenshots":0`) {
		t.Fatalf("prompt: %s", j.Prompts[0])
	}
}

func TestPrhub220JudgesSeeOnlyPicturesTheyRead(t *testing.T) {
	dir := t.TempDir()
	var shots []string
	for name, body := range map[string]string{"a-1.png": pngBytes, "a-2.JPG": jpegBytes, "a-3.webp": webpBytes, "a-4.gif": gifBytes, "a-5.jpeg": pngBytes} {
		shots = append(shots, writeFile(t, filepath.Join(dir, name), body))
	}
	slices.Sort(shots)
	empty := writeFile(t, filepath.Join(dir, "empty.png"), "")
	video := writeFile(t, filepath.Join(dir, "a-video-1.mp4"), "mp4")
	comma := writeFile(t, filepath.Join(dir, "a,b.png"), pngBytes)
	notAPicture := writeFile(t, filepath.Join(dir, "a-0.png"), "<html>not a picture</html>")
	big := filepath.Join(dir, "big.png")
	if err := os.WriteFile(big, make([]byte, 3_750_001), 0o644); err != nil {
		t.Fatal(err)
	}
	in := append([]string{filepath.Join(dir, "gone.png"), empty, video, comma, big, notAPicture}, shots...)
	got := issues.JudgeImages(in)
	if !slices.Equal(got, shots[:issues.MaxJudgeImages]) {
		t.Fatalf("got %v", got)
	}
	if issues.JudgeImages(nil) != nil {
		t.Fatal("no screenshots, no images")
	}
}

func TestPrhub220CodexAttachesEachScreenshotAheadOfThePrompt(t *testing.T) {
	args := issues.CodexArgs("gpt-6.2-sol", "/tmp/answer", []string{"/shots/a-1.jpg", "/shots/a-2.png"})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--image /shots/a-1.jpg --image /shots/a-2.png -c project_doc_max_bytes=0") {
		t.Fatalf("images not attached before the flags that end their list: %s", joined)
	}
	if args[len(args)-1] != "-" || !strings.HasSuffix(joined, "--model gpt-6.2-sol --output-last-message /tmp/answer -") {
		t.Fatalf("prompt must come on stdin last: %s", joined)
	}
	if strings.Contains(strings.Join(issues.CodexArgs("m", "a", nil), " "), "--image") {
		t.Fatal("no screenshots, no --image")
	}
}

func TestPrhub220TriageReadsTheRepoOnceForItsDescriptionAndPrivacy(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": true})
	gh.Abouts = map[string]string{"owner/app": "Review your pull requests on a phone."}
	tr, _ := tracker(t, gh, issuestest.Bug("Approve under the diff hides the diff", "The review box fills the screen.", "Diff review box"), issuestest.MatchAnswer(0, 0))
	out := tr.Triage(context.Background(), report("I tapped Approve and the screen jumped"), "owner/app", nil, issues.Options{})
	if out.Triage.Issue == 0 || gh.RepoCalls != 1 {
		t.Fatalf("issue %d after %d repo reads, want one read: %+v", out.Triage.Issue, gh.RepoCalls, out.Triage)
	}
	if body := gh.Issue("owner/app", out.Triage.Issue).Body; !strings.Contains(body, "as sent") {
		t.Fatalf("the one read said private, so the report goes in as sent:\n%s", body)
	}
}

func TestPrhub220AJudgeThatRefusesTheScreenshotsStillGetsTheWords(t *testing.T) {
	dir := t.TempDir()
	shot := writeFile(t, filepath.Join(dir, "m_1-1.jpg"), jpegBytes)
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	tr, j := tracker(t, gh, issuestest.Bug("Approve under the diff hides the diff", "The review box fills the screen.", "Diff review box"), issuestest.MatchAnswer(0, 0))
	// Codex at its limit, and Claude refusing the picture: the words alone go to the judges once more.
	j.FailWithImages = &issues.FallbackError{Summary: "codex: usage limit; claude: empty answer", Errs: []error{
		&issues.JudgeError{Judge: "codex", Reason: issues.FailUsageLimit}, &issues.JudgeError{Judge: "claude", Reason: issues.FailOther, Detail: "empty answer"}}}
	r := report("I tapped Approve and the screen jumped up like this")
	r.Images = []string{shot}
	out := tr.Triage(context.Background(), r, "owner/app", nil, issues.Options{})
	if out.Triage.Status != issues.StatusDone || out.Triage.Issue == 0 {
		t.Fatalf("%+v", out.Triage)
	}
	if len(j.Images) < 2 || len(j.Images[0]) != 1 || len(j.Images[1]) != 0 || !strings.Contains(j.Prompts[1], `"screenshots":0`) {
		t.Fatalf("want one try with the screenshot, then one with none: %v", j.Images)
	}
	if !strings.HasSuffix(out.Triage.Reason, "(screenshots dropped)") {
		t.Fatalf("a words-only answer is marked for audit: %q", out.Triage.Reason)
	}
}

func TestPrhub220WhenTheWordsAloneFailTooBothReasonsAreNamed(t *testing.T) {
	dir := t.TempDir()
	shot := writeFile(t, filepath.Join(dir, "m_1-1.jpg"), jpegBytes)
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	tr, j := tracker(t, gh, issuestest.Answer{When: "You sort in-app feedback", Err: &issues.JudgeError{Judge: "claude", Reason: issues.FailTimeout}})
	j.FailWithImages = &issues.JudgeError{Judge: "claude", Reason: issues.FailOther, Detail: "empty answer"}
	r := report("tapped Approve")
	r.Images = []string{shot}
	out := tr.Triage(context.Background(), r, "owner/app", nil, issues.Options{})
	if out.Triage.Status != issues.StatusPending || out.Triage.Error != "claude: empty answer; words only: claude: timed out" {
		t.Fatalf("%q", out.Triage.Error)
	}
}

func TestPrhub220TheTriageRecordNamesWhatTheGateFoundButNotTheText(t *testing.T) {
	gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
	tr, _ := tracker(t, gh, issuestest.Bug("Diff of sample-org/sample-app hides comments", "Comments cover the code.", "Diff view"), issuestest.MatchAnswer(0, 0))
	out := tr.Triage(context.Background(), report("the comments cover the code"), "owner/app", nil, issues.Options{})
	tg := out.Triage
	if !tg.Gated || strings.Join(tg.GateFound, ",") != "an owner/repo name" {
		t.Fatalf("gated %v found %v", tg.Gated, tg.GateFound)
	}
	if i := gh.Issue("owner/app", tg.Issue); strings.Contains(i.Title+i.Body, "sample-org") || i.Title != "Bug in Diff view" {
		t.Fatalf("%q\n%s", i.Title, i.Body)
	}
}

func TestPrhub220NoWordsOnlyRetryWhenEveryJudgeWasUnavailable(t *testing.T) {
	dir := t.TempDir()
	shot := writeFile(t, filepath.Join(dir, "m_1-1.jpg"), jpegBytes)
	for _, reason := range []string{issues.FailUsageLimit, issues.FailAuth, issues.FailTimeout, issues.FailNotInstalled} {
		gh := issuestest.NewGitHub(map[string]bool{"owner/app": false})
		tr, j := tracker(t, gh, issuestest.Request())
		j.FailWithImages = &issues.JudgeError{Judge: "claude", Reason: reason}
		r := report("tapped Approve")
		r.Images = []string{shot}
		out := tr.Triage(context.Background(), r, "owner/app", nil, issues.Options{})
		if out.Triage.Status != issues.StatusPending || len(j.Prompts) != 1 {
			t.Fatalf("%s: retried without the screenshot (%d prompts): %+v", reason, len(j.Prompts), out.Triage)
		}
	}
}

// A screenshot can show repo and branch names; the public-repo gate holds an owner/repo name back.
func TestPrhub220TheGateHoldsBackOwnerRepoNames(t *testing.T) {
	g, err := issues.NewGate(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Diff of acme/web-app hides comments", "On example-org/sample-app the box fills the screen", "Branch feature/avatar-cache", "octo/widgets review box", "Acme-Labs/api diff"} {
		if why := g.Check(s); !slices.Contains(why, "an owner/repo name") {
			t.Errorf("passed %q: %v", s, why)
		}
	}
	// The trade-off, pinned: everyday lowercase pairs outside the short list are held back too (the judge is told
	// never to write them), so the issue falls back to the minimal text rather than risk a real name.
	for _, s := range []string{"Works on client/server setups", "The approve/reject buttons overlap"} {
		if why := g.Check(s); !slices.Contains(why, "an owner/repo name") {
			t.Errorf("passed %q: %v", s, why)
		}
	}
	for _, s := range []string{"Approve/Cancel buttons float mid-screen", "Review box hides the diff on iPhone/iPad", "Sync runs 24/7", "Works on light/dark mode and/or landscape", "N/A", "Approve, Request changes or Comment"} {
		if why := g.Check(s); len(why) != 0 {
			t.Errorf("held back %q: %v", s, why)
		}
	}
}
