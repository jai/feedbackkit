package issues

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeBin(t *testing.T, name, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestClaudeJudgeRunsPrintModeWithNoToolsOnItsAccount(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "app-key")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "app-token")
	t.Setenv("CLAUDE_CONFIG_DIR", "wrong-account")
	want := strings.Join(ClaudeArgs("claude-sonnet-5-5"), "|")
	bin := fakeBin(t, "claude", `set -eu
test -z "${ANTHROPIC_API_KEY-}${CLAUDE_CODE_OAUTH_TOKEN-}"
test "$CLAUDE_CONFIG_DIR" = judge-account
got=""
for a in "$@"; do got="$got|$a"; done
test "${got#|}" = '`+want+`' || exit 3
grep -q 'new color' && printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"request\",\"confidence\":0.9,\"reason\":\"asks for a change\",\"fields\":{}}"}'
`)
	judge := ClaudeJudge{Bin: bin, Model: "claude-sonnet-5-5", ConfigDir: "judge-account"}
	c, err := Classify(context.Background(), judge, Report{Text: "new color"})
	if err != nil || c.Kind != KindRequest || c.Confidence != .9 {
		t.Fatal(c, err)
	}
	for _, flag := range []string{"-p", "--tools", "--strict-mcp-config", "--setting-sources", "--no-session-persistence", "--input-format", "--output-format", "--verbose"} {
		if !strings.Contains(want, "|"+flag+"|") && !strings.HasPrefix(want, flag+"|") {
			t.Fatalf("missing %s in %s", flag, want)
		}
	}
	if !strings.Contains(want, "--tools||") || !strings.Contains(want, "--setting-sources||") {
		t.Fatalf("tools and setting sources must be empty: %s", want)
	}
}

func TestClaudeJudgeNamesItsFailure(t *testing.T) {
	bin := fakeBin(t, "claude", `cat >/dev/null
echo "You've hit your limit · resets 3pm (America/New_York)"
exit 1
`)
	_, err := ClaudeJudge{Bin: bin}.Ask(context.Background(), privateMarker)
	if err == nil || err.Error() != "claude: usage limit until 3pm (America/New_York)" {
		t.Fatal(err)
	}
	empty := fakeBin(t, "claude", "cat >/dev/null\n")
	if _, err := (ClaudeJudge{Bin: empty}).Ask(context.Background(), "x"); err == nil || err.Error() != "claude: empty answer" {
		t.Fatal(err)
	}
	if _, err := (ClaudeJudge{Bin: filepath.Join(t.TempDir(), "absent")}).Ask(context.Background(), "x"); err == nil || err.Error() != "claude: not installed" {
		t.Fatal(err)
	}
}

func TestJudgeKeepsAnAnswerWhenAChildHoldsThePipe(t *testing.T) {
	bin := fakeBin(t, "claude", `cat >/dev/null
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"request\",\"confidence\":0.9,\"reason\":\"r\",\"fields\":{}}"}'
sleep 5 &
`)
	out, err := ClaudeJudge{Bin: bin}.Ask(context.Background(), "x")
	if err != nil || !strings.Contains(out, `"request"`) {
		t.Fatal(out, err)
	}
}
