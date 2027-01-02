package issues

import (
	"context"
	"strings"
	"testing"
	"time"
)

// fakeCodexAtLimit is a codex CLI at its usage limit: it echoes the prompt to stderr, as the real one does, then fails.
const fakeCodexAtLimit = `echo "OpenAI Codex" >&2
echo "user" >&2
cat >&2
echo "" >&2
echo "ERROR: You’ve hit your usage limit. Visit https://example.invalid/usage to purchase more credits or try again at Dec 20th, 2026 4:09 AM." >&2
exit 1
`

func TestTriageFallsBackToClaudeWhenCodexIsAtItsLimit(t *testing.T) {
	codex := fakeBin(t, "codex", fakeCodexAtLimit)
	claude := fakeBin(t, "claude", `grep -q '`+privateMarker+`' && printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"request\",\"confidence\":0.9,\"reason\":\"asks for a change\",\"fields\":{}}"}'`)
	r := Report{Chat: "fb_1", Text: "Please add a dark theme " + privateMarker, At: time.Now()}

	// Codex alone: the status names the limit, not "exit status 1", and never the prompt.
	alone := Tracker{Judge: FallbackJudge{{"codex", CodexJudge{Bin: codex}}}}.Triage(context.Background(), r, "owner/repo", nil, Options{})
	if alone.Triage.Status != StatusPending || alone.Triage.Error != "codex: usage limit until Dec 20th, 2026 4:09 AM" {
		t.Fatalf("codex alone: %+v", alone.Triage)
	}

	both := FallbackJudge{{"codex", CodexJudge{Bin: codex}}, {"claude", ClaudeJudge{Bin: claude}}}
	out := Tracker{Judge: both}.Triage(context.Background(), r, "owner/repo", nil, Options{})
	if out.Triage.Status != StatusDone || out.Triage.Kind != KindRequest || out.Triage.Error != "" {
		t.Fatalf("fallback: %+v", out.Triage)
	}
}

func TestTriageNamesBothReasonsWhenBothJudgesFail(t *testing.T) {
	codex := fakeBin(t, "codex", fakeCodexAtLimit)
	claude := fakeBin(t, "claude", `cat >/dev/null
echo "Not logged in · Please run /login"
exit 1
`)
	r := Report{Chat: "fb_1", Text: "The save button is broken " + privateMarker, At: time.Now()}
	both := FallbackJudge{{"codex", CodexJudge{Bin: codex}}, {"claude", ClaudeJudge{Bin: claude}}}
	out := Tracker{Judge: both}.Triage(context.Background(), r, "owner/repo", nil, Options{})
	want := "codex: usage limit until Dec 20th, 2026 4:09 AM; claude: not signed in"
	if out.Triage.Status != StatusPending || out.Triage.Error != want {
		t.Fatalf("got %+v", out.Triage)
	}
	if strings.Contains(out.Triage.Error, privateMarker) || strings.Contains(out.Triage.Error, "save button") {
		t.Fatal("prompt text in status")
	}
}

type slowJudge struct{}

func (slowJudge) Ask(ctx context.Context, _ string, _ ...string) (string, error) {
	<-ctx.Done()
	return "", ClassifyFailure("codex", ctx.Err(), ctx.Err(), "", "")
}

type okJudge struct{ deadline *time.Duration }

func (j okJudge) Ask(ctx context.Context, _ string, _ ...string) (string, error) {
	if dl, ok := ctx.Deadline(); ok {
		*j.deadline = time.Until(dl)
	}
	return "answer", nil
}

func TestFallbackLeavesTheNextJudgeTime(t *testing.T) {
	old := minFallbackTime
	minFallbackTime = 500 * time.Millisecond
	t.Cleanup(func() { minFallbackTime = old })
	var left time.Duration
	ctx, cancel := context.WithTimeout(context.Background(), 2*minFallbackTime+200*time.Millisecond)
	defer cancel()
	start := time.Now()
	out, err := FallbackJudge{{"codex", slowJudge{}}, {"claude", okJudge{&left}}}.Ask(ctx, "x")
	if err != nil || out != "answer" {
		t.Fatal(out, err)
	}
	if took := time.Since(start); took > 2*minFallbackTime+100*time.Millisecond || left < minFallbackTime*3/4 {
		t.Fatalf("took %s, left %s", time.Since(start), left)
	}
}

func TestFallbackWithNoJudges(t *testing.T) {
	if _, err := (FallbackJudge{}).Ask(context.Background(), "x"); err == nil {
		t.Fatal("no judges answered")
	}
}

func TestFallbackSharesAShortBudget(t *testing.T) {
	old := minFallbackTime
	minFallbackTime = time.Hour
	t.Cleanup(func() { minFallbackTime = old })
	var left time.Duration
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := FallbackJudge{{"codex", slowJudge{}}, {"claude", okJudge{&left}}}.Ask(ctx, "x")
	if err != nil || out != "answer" || left < 500*time.Millisecond {
		t.Fatal(out, err, left)
	}
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if _, err := (FallbackJudge{{"codex", slowJudge{}}}).Ask(cancelled, "x"); err == nil || err.Error() != "codex: canceled" {
		t.Fatal(err)
	}
}

type failJudge struct{ err error }

func (j failJudge) Ask(context.Context, string, ...string) (string, error) { return "", j.err }

// jai/prhub#220: a real fallback's error says whether a judge refused the call, which decides the words-only retry.
func TestPrhub220AFallbackErrorSaysWhetherAJudgeRefused(t *testing.T) {
	limit := failJudge{&JudgeError{Judge: "codex", Reason: FailUsageLimit}}
	refused := failJudge{&JudgeError{Judge: "claude", Reason: FailOther, Detail: "empty answer"}}
	_, err := FallbackJudge{{"codex", limit}, {"claude", refused}}.Ask(context.Background(), "x", "shot.png")
	if err == nil || err.Error() != "codex: usage limit; claude: empty answer" || !RejectedByJudge(err) {
		t.Fatalf("%v", err)
	}
	if _, err := (FallbackJudge{{"codex", limit}, {"claude", limit}}).Ask(context.Background(), "x"); RejectedByJudge(err) {
		t.Fatal("two usage limits are not a refusal")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (FallbackJudge{{"codex", refused}}).Ask(cancelled, "x"); err == nil || RejectedByJudge(err) {
		t.Fatalf("a canceled call is not a refusal: %v", err)
	}
}
