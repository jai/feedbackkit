package issues

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexJudge(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "judge")
	t.Setenv("CODEX_HOME", "rotated")
	t.Setenv("OPENAI_API_KEY", "override")
	script := `#!/bin/sh
set -eu
test -z "${CODEX_HOME-}${OPENAI_API_KEY-}"
test "$1" = exec
case "$*" in *"--ephemeral"*"--ignore-user-config"*"--sandbox read-only"*"--model gpt-6.2-sol"*) ;; *) exit 2;; esac
while [ "$1" != "--output-last-message" ]; do shift; done
echo '{"kind":"bug"}'
grep -q 'new color' && echo '{"kind":"request","confidence":0.95,"fields":{}}' > "$2"
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	judge := CodexJudge{Bin: bin, Model: "gpt-6.2-sol"}
	c, err := Classify(context.Background(), judge, Report{Text: "new color"})
	if err != nil || c.Kind != KindRequest || c.Confidence != .95 {
		t.Fatal(c, err)
	}
	if _, err := judge.Ask(context.Background(), "failure"); err == nil {
		t.Fatal("accepted failed command")
	}
}
