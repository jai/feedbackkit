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

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrhub220TriageGivesTheJudgeTheAppWhatItIsAndItsScreenshots(t *testing.T) {
	dir := t.TempDir()
	shot := writeFile(t, filepath.Join(dir, "m_1-1.jpg"), "a still")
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
	for _, want := range []string{`"app":"reviewer"`, `"about":"Review your pull requests on a phone."`, `"screenshots":1`, `in the sense of the app it came from`, `"Approve" approves a change, not a sign-in`} {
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
	gh.FailAbout = os.ErrPermission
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
	for _, name := range []string{"a-1.png", "a-2.JPG", "a-3.webp", "a-4.gif", "a-5.jpeg"} {
		shots = append(shots, writeFile(t, filepath.Join(dir, name), "px"))
	}
	empty := writeFile(t, filepath.Join(dir, "empty.png"), "")
	video := writeFile(t, filepath.Join(dir, "a-video-1.mp4"), "mp4")
	comma := writeFile(t, filepath.Join(dir, "a,b.png"), "px")
	big := filepath.Join(dir, "big.png")
	if err := os.WriteFile(big, make([]byte, 3_750_001), 0o644); err != nil {
		t.Fatal(err)
	}
	in := append([]string{filepath.Join(dir, "gone.png"), empty, video, comma, big}, shots...)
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
