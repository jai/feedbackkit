package main

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
)

// jai/prhub#220: a new chat's triage shows the judge the first message's screenshot, the app it came from and what
// that app is, so "Approve" in a review app is not read as a sign-in. All names and texts here are made up.
func TestPrhub220NewChatTriageShowsTheJudgeTheScreenshotAndTheApp(t *testing.T) {
	s := &claimServer{text: "I tapped Approve and the screen jumped up like this", images: []map[string]any{
		{"media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"))},
	}}
	cfg, wc := s.start(t)
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	gh.Abouts = map[string]string{"owner/repo": "Review your pull requests on a phone."}
	j := &issuestest.Judge{Answers: []issuestest.Answer{issuestest.Bug("Approve under the diff hides the diff", "The review box fills the screen.", "Diff review box"), issuestest.MatchAnswer(0, 0)}}
	withIssueTracking(t, cfg, gh, j, time.Now().UTC())

	deliver(t, cfg, wc, "m_1", true)
	if tg := triageOf(t, cfg, "fb_1"); tg.Issue != 1 {
		t.Fatalf("%+v", tg)
	}
	still := filepath.Join(cfg.RunsDir, "_shots", "fb_1", "m_1-1.jpg")
	if len(j.Images) == 0 || strings.Join(j.Images[0], "|") != still {
		t.Fatalf("judge shown %v, want %s", j.Images, still)
	}
	for _, want := range []string{`"app":"demo"`, `"about":"Review your pull requests on a phone."`, `"screenshots":1`} {
		if !strings.Contains(j.Prompts[0], want) {
			t.Errorf("classify prompt lacks %s", want)
		}
	}
}
