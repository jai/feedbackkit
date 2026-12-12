package issues

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CodexJudge uses the default local sign-in, independent of builder rotation.
type CodexJudge struct {
	Bin, Model string
}

func (c CodexJudge) Ask(ctx context.Context, prompt string) (string, error) {
	bin := c.Bin
	if bin == "" {
		bin = "codex"
	}
	dir, err := os.MkdirTemp("", "feedbackkit-judge-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	answer := filepath.Join(dir, "answer")
	cmd := exec.CommandContext(ctx, bin, "exec", "--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "--sandbox", "read-only", "--disable", "apps", "--disable", "hooks", "--disable", "shell_tool",
		"-c", "project_doc_max_bytes=0", "-c", "model_reasoning_effort=\"low\"", "--model", c.Model, "--output-last-message", answer, "-")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		switch key {
		case "CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL", "OPENAI_ORG_ID", "OPENAI_ORGANIZATION", "CODEX_ACCESS_TOKEN", "CODEX_THREAD_ID":
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	// Neither the progress stream nor diagnostics (which can echo private feedback) are answers.
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("codex triage: %w", err)
	}
	raw, err := os.ReadFile(answer)
	if err != nil {
		return "", fmt.Errorf("codex final message: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}
