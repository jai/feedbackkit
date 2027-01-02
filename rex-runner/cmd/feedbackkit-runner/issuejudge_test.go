package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
)

const judgeTestMarker = "PRIVATE-FEEDBACK-4417"

// The runner's configured judges, with stand-in CLIs: codex at its usage limit (echoing the prompt to stderr, as the
// real one does) and claude on the account issues.config_dir names.
func configuredTracker(t *testing.T, claudeScript string) issues.Tracker {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	codex := write("codex", `echo "user" >&2
cat >&2
echo "ERROR: You’ve hit your usage limit. Visit https://example.invalid/usage to purchase more credits or try again at Dec 20th, 2026 4:09 AM." >&2
exit 1
`)
	claude := write("claude-judge", claudeScript)
	cfg := config.Config{StateDir: filepath.Join(dir, "state")}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	conf := `{"issues":{"enabled":true,"command":"` + codex + `","claude_command":"` + claude + `","config_dir":"` + filepath.Join(dir, "judge-account") + `"}}`
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "config.json"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	old := issueGitHub
	issueGitHub = issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	t.Cleanup(func() { issueGitHub = old })
	tr, err := issueTracker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestNewChatTriagesWhenCodexIsAtItsUsageLimit(t *testing.T) {
	tr := configuredTracker(t, `case "$CLAUDE_CONFIG_DIR" in */judge-account) ;; *) exit 4;; esac
grep -q '`+judgeTestMarker+`' && printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"request\",\"confidence\":0.9,\"reason\":\"asks for a change\",\"fields\":{}}"}'
`)
	r := issues.Report{Chat: "fb_1", Text: "Please add a dark theme " + judgeTestMarker, At: time.Now()}
	out := tr.Triage(context.Background(), r, "owner/repo", nil, issues.Options{})
	if out.Triage.Status != issues.StatusDone || out.Triage.Kind != issues.KindRequest {
		t.Fatalf("triage pending: %q", out.Triage.Error)
	}
}

func TestTriageStatusNamesBothJudgesWithoutThePrompt(t *testing.T) {
	tr := configuredTracker(t, `cat >/dev/null
echo "Not logged in · Please run /login"
exit 1
`)
	r := issues.Report{Chat: "fb_1", Text: "The save button is broken " + judgeTestMarker, At: time.Now()}
	out := tr.Triage(context.Background(), r, "owner/repo", nil, issues.Options{})
	want := "codex: usage limit until Dec 20th, 2026 4:09 AM; claude: not signed in"
	if out.Triage.Status != issues.StatusPending || out.Triage.Error != want {
		t.Fatalf("got %q", out.Triage.Error)
	}
	if strings.Contains(out.Triage.Error, judgeTestMarker) {
		t.Fatal("prompt text in status")
	}
}

func TestJudgeOrderAndClaudeAccount(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), BuilderConfigDir: "/builder-account"}
	names := func(f issues.FallbackJudge) (out []string) {
		for _, j := range f {
			out = append(out, j.Name)
		}
		return out
	}
	s := config.IssueSettings{JudgeOrder: []string{"codex", "claude"}, ClaudeModel: "m"}
	f := judgeFor(cfg, s)
	if strings.Join(names(f), ",") != "codex,claude" || f[1].Judge.(issues.ClaudeJudge).ConfigDir != "/builder-account" {
		t.Fatalf("%+v", f)
	}
	s.JudgeOrder, s.ConfigDir = []string{"claude"}, "/issues-account"
	f = judgeFor(cfg, s)
	if strings.Join(names(f), ",") != "claude" || f[0].Judge.(issues.ClaudeJudge).ConfigDir != "/issues-account" {
		t.Fatalf("%+v", f)
	}
}
