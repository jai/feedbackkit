package issues

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// diagLimit is how much of a judge's diagnostics is kept to classify a failure.
const diagLimit = 64 << 10

// judgeWaitDelay is how long a judge's output pipes may stay open after its CLI exits or is killed.
const judgeWaitDelay = 2 * time.Second

// exitedCleanly says a run whose CLI exited 0 failed only because a child held its pipes past WaitDelay.
func exitedCleanly(cmd *exec.Cmd, err error) bool {
	return errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success()
}

// CodexJudge uses the default local sign-in, independent of builder rotation.
type CodexJudge struct {
	Bin, Model string
}

// CodexArgs are the flags of one judge run, after the binary: each image is attached with its own --image, ahead of
// the flags that end the list, and the prompt comes on stdin.
func CodexArgs(model, answer string, images []string) []string {
	args := []string{"exec", "--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "--sandbox", "read-only", "--disable", "apps", "--disable", "hooks", "--disable", "shell_tool"}
	for _, image := range images {
		args = append(args, "--image", image)
	}
	return append(args, "-c", "project_doc_max_bytes=0", "-c", "model_reasoning_effort=\"low\"", "--model", model, "--output-last-message", answer, "-")
}

func (c CodexJudge) Ask(ctx context.Context, prompt string, images ...string) (string, error) {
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
	cmd := exec.CommandContext(ctx, bin, CodexArgs(c.Model, answer, JudgeImages(images))...)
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
	// Neither the progress stream nor diagnostics (which echo the prompt, private feedback) are answers. Stderr is
	// read only to name why a run failed, and only the reason code leaves this function.
	diag := &tailBuffer{max: diagLimit}
	cmd.Stderr = diag
	// A child that outlives a killed CLI keeps the pipe open; stop waiting for it so the timeout holds.
	cmd.WaitDelay = judgeWaitDelay
	if err := cmd.Run(); err != nil && !exitedCleanly(cmd, err) {
		return "", ClassifyFailure("codex", err, ctx.Err(), diag.String(), prompt)
	}
	raw, err := os.ReadFile(answer)
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		return "", &JudgeError{Judge: "codex", Reason: FailOther, Detail: "no final message"}
	}
	return strings.TrimSpace(string(raw)), nil
}
