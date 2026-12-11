package issues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ClaudeJudge runs a cheap Claude model through the `claude` CLI on its OAuth sign-in (no API key). The session has
// no tools, no MCP servers, no hooks and no saved session, and runs in an empty folder, so it only reads the prompt.
type ClaudeJudge struct {
	// Bin is the claude command; empty is "claude" on PATH.
	Bin   string
	Model string
	// ConfigDir, when set, is the CLAUDE_CONFIG_DIR of the account to run on.
	ConfigDir string
}

// Ask runs one prompt and returns the model's answer.
func (c ClaudeJudge) Ask(ctx context.Context, prompt string) (string, error) {
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	dir, err := os.MkdirTemp("", "feedbackkit-judge-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	args := []string{
		"-p", "--output-format", "json",
		"--settings", `{"disableAllHooks":true}`,
		"--setting-sources", "user",
		"--tools", "",
		"--strict-mcp-config",
		"--no-session-persistence",
		"--disable-slash-commands",
	}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = os.Environ()
	if c.ConfigDir != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+c.ConfigDir)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("claude: %w: %s", err, clip(stderr.String(), 300))
	}
	var res struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return "", fmt.Errorf("claude output: %w", err)
	}
	if res.IsError {
		return "", errors.New("claude: " + clip(res.Result, 300))
	}
	return res.Result, nil
}
