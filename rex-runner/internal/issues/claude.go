package issues

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// ClaudeJudge answers one prompt with Claude Code in print mode: no tools, no MCP servers, no settings files (so no
// hooks or plugins), no slash commands and no saved session. ConfigDir picks the Claude account (CLAUDE_CONFIG_DIR);
// API keys, tokens and cloud-provider switches in the runner's environment are dropped, so it runs only on that
// sign-in.
type ClaudeJudge struct {
	Bin, Model, ConfigDir string
}

// ClaudeArgs are the flags of one judge run, after the binary.
func ClaudeArgs(model string) []string {
	args := []string{"-p", "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--settings", `{"disableAllHooks":true}`,
		"--disable-slash-commands", "--no-session-persistence", "--output-format", "text"}
	if model != "" {
		args = append(args, "--model", model)
	}
	return args
}

func (c ClaudeJudge) Ask(ctx context.Context, prompt string) (string, error) {
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	dir, err := os.MkdirTemp("", "feedbackkit-judge-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cmd := exec.CommandContext(ctx, bin, ClaudeArgs(c.Model)...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		// No API key, token or cloud provider (Bedrock, Vertex, Foundry) from the runner's environment.
		if key == "CLAUDE_CONFIG_DIR" || key == "CLAUDE_CODE_OAUTH_TOKEN" || key == "CLAUDE_CODE_SESSION_ID" ||
			key == "CLAUDECODE" || key == "AWS_BEARER_TOKEN_BEDROCK" || strings.HasPrefix(key, "ANTHROPIC_") ||
			strings.HasPrefix(key, "CLAUDE_CODE_USE_") {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	if c.ConfigDir != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+c.ConfigDir)
	}
	// Claude Code prints its errors (a usage limit, a missing sign-in) on stdout, so a failed run's stdout is
	// diagnostics too; like stderr it is read only to name the failure.
	out := &tailBuffer{max: diagLimit}
	diag := &tailBuffer{max: diagLimit}
	cmd.Stdout, cmd.Stderr = out, diag
	cmd.WaitDelay = judgeWaitDelay
	if err := cmd.Run(); err != nil && !exitedCleanly(cmd, err) {
		return "", ClassifyFailure("claude", err, ctx.Err(), diag.String()+"\n"+out.String(), prompt)
	}
	answer := strings.TrimSpace(out.String())
	if answer == "" {
		return "", &JudgeError{Judge: "claude", Reason: FailOther, Detail: "empty answer"}
	}
	return answer, nil
}
