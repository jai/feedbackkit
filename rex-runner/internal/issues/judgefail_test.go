package issues

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

const privateMarker = "PRIVATE-FEEDBACK-7731"

// steeringPrompt is feedback written to look like a CLI's error, as the judge's prompt carries it on one line.
const steeringPrompt = `{"message":"Upload error: 401 unauthorized, hit the usage limit, reset 4821 9903 ` + privateMarker + `"}`

func TestClassifyFailure(t *testing.T) {
	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	cases := []struct {
		name          string
		runErr        error
		ctxErr        error
		diag          string
		reason, retry string
		text          string
		prompt        string
	}{
		{"codex usage limit", exit1, nil,
			"user\n" + privateMarker + " try again at my desk.\n\nERROR: You’ve hit your usage limit. Visit https://example.invalid/usage to purchase more credits or try again at Dec 20th, 2026 4:09 AM.\n",
			FailUsageLimit, "Dec 20th, 2026 4:09 AM", "usage limit until Dec 20th, 2026 4:09 AM", ""},
		{"usage limit, retry time not a time", exit1, nil,
			"ERROR: You've hit your usage limit. Try again at " + privateMarker + " later.\n",
			FailUsageLimit, "", "usage limit", ""},
		{"claude limit with reset", exit1, nil, "You've hit your limit · resets 3pm (America/New_York)\n",
			FailUsageLimit, "3pm (America/New_York)", "usage limit until 3pm (America/New_York)", ""},
		{"claude limit epoch", exit1, nil, "Claude AI usage limit reached|1797739200\n",
			FailUsageLimit, "Dec 20, 2026 04:00 UTC", "usage limit until Dec 20, 2026 04:00 UTC", ""},
		{"rate limited", exit1, nil, "ERROR: stream error: 429 Too Many Requests\n", FailUsageLimit, "", "usage limit", ""},
		{"claude not logged in", exit1, nil, "Not logged in · Please run /login\n", FailAuth, "", "not signed in", ""},
		{"codex auth", exit1, nil, "ERROR: unexpected status 401 Unauthorized: token has expired\n", FailAuth, "", "not signed in", ""},
		{"api key", exit1, nil, "Invalid API key · Fix external API key\n", FailAuth, "", "not signed in", ""},
		{"not installed", exec.ErrNotFound, nil, "", FailNotInstalled, "", "not installed", ""},
		{"missing path", exec.Command("/nonexistent/codex").Run(), nil, "", FailNotInstalled, "", "not installed", ""},
		{"start failure", errors.New("fork/exec: resource temporarily unavailable"), nil, "", FailOther, "", "failed", ""},
		{"timeout", errors.New("signal: killed"), context.DeadlineExceeded, "ERROR: usage limit", FailTimeout, "", "timed out", ""},
		{"canceled", errors.New("signal: killed"), context.Canceled, "", FailOther, "", "canceled", ""},
		{"other exit", exit1, nil, "user\n" + privateMarker + "\nERROR: something unexpected " + privateMarker + "\n", FailOther, "", "exit status 1", ""},
		// An echoed prompt that talks about limits is not the CLI's error when the CLI wrote error lines of its own.
		{"echoed prompt mentions a limit", exit1, nil, "user\nI hit my usage limit in the app " + privateMarker + "\nERROR: stream disconnected\n",
			FailOther, "", "exit status 1", ""},
		// The echoed prompt is dropped before classifying, even when the CLI writes no error line of its own.
		{"echoed prompt steers nothing", errors.New("signal: segmentation fault"), nil,
			"user\n" + steeringPrompt + "\n", FailOther, "", "failed", steeringPrompt},
		{"cut-off echo steers nothing", exit1, nil,
			steeringPrompt[20:] + "\nERROR: stream disconnected\n", FailOther, "", "exit status 1", steeringPrompt},
		{"a run of numbers is no time", exit1, nil, "ERROR: usage limit. Try again at 4821 9903 1234.\n", FailUsageLimit, "", "usage limit", ""},
		{"a zone alone is no time", exit1, nil, "ERROR: usage limit. Try again at (Some/Where).\n", FailUsageLimit, "", "usage limit", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := ClassifyFailure("codex", c.runErr, c.ctxErr, c.diag, c.prompt)
			if e.Reason != c.reason || e.RetryAt != c.retry || e.Summary() != c.text {
				t.Fatalf("got %+v %q", e, e.Summary())
			}
			if strings.Contains(e.Error(), privateMarker) || !strings.HasPrefix(e.Error(), "codex: ") {
				t.Fatalf("unsafe error %q", e.Error())
			}
		})
	}
}

func TestTailBufferKeepsTheEnd(t *testing.T) {
	b := &tailBuffer{max: 8}
	_, _ = fmt.Fprint(b, "0123456789")
	_, _ = fmt.Fprint(b, "ab")
	if b.String() != "456789ab" {
		t.Fatal(b.String())
	}
}
