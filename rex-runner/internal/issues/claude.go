package issues

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
)

// ClaudeJudge answers one prompt with Claude Code in print mode: no tools, no MCP servers, no settings files (so no
// hooks or plugins), no slash commands and no saved session. ConfigDir picks the Claude account (CLAUDE_CONFIG_DIR);
// API keys, tokens and cloud-provider switches in the runner's environment are dropped, so it runs only on that
// sign-in. The prompt and its images go in as one stream-json user message, and the answer is the stream's result.
type ClaudeJudge struct {
	Bin, Model, ConfigDir string
	// OnUsage, when set, is told the tokens of each answered run (the eval reports them).
	OnUsage func(Usage)
}

// Usage is what one judge run used, as Claude Code's result reports it.
type Usage struct {
	InputTokens      int     `json:"input_tokens"`
	CacheWriteTokens int     `json:"cache_creation_input_tokens"`
	CacheReadTokens  int     `json:"cache_read_input_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	CostUSD          float64 `json:"-"`
}

// AllInput is every input token of the run: new, written to the cache and read from it.
func (u Usage) AllInput() int { return u.InputTokens + u.CacheWriteTokens + u.CacheReadTokens }

// ClaudeArgs are the flags of one judge run, after the binary.
func ClaudeArgs(model string) []string {
	args := []string{"-p", "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--settings", `{"disableAllHooks":true}`,
		"--disable-slash-commands", "--no-session-persistence", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	if model != "" {
		args = append(args, "--model", model)
	}
	return args
}

// claudeInput is the one stream-json user message of a run: the prompt, then each image.
func claudeInput(prompt string, images []string) ([]byte, error) {
	type source struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	}
	type block struct {
		Type   string  `json:"type"`
		Text   string  `json:"text,omitempty"`
		Source *source `json:"source,omitempty"`
	}
	content := []block{{Type: "text", Text: prompt}}
	for _, path := range images {
		data, err := os.ReadFile(path)
		mediaType := sniffImageType(data)
		if err != nil || mediaType == "" {
			continue // a screenshot gone or changed since it was picked: judge without it
		}
		content = append(content, block{Type: "image", Source: &source{Type: "base64", MediaType: mediaType, Data: base64.StdEncoding.EncodeToString(data)}})
	}
	line, err := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	return append(line, '\n'), err
}

// claudeResult is the stream's result event.
type claudeResult struct {
	Type    string  `json:"type"`
	Subtype string  `json:"subtype"`
	IsError bool    `json:"is_error"`
	Result  string  `json:"result"`
	Usage   Usage   `json:"usage"`
	CostUSD float64 `json:"total_cost_usd"`
}

// lastResult is the last result event in the stream, if any. Lines that are not JSON (a cut first line, a CLI's
// plain-text error) are skipped.
func lastResult(stream string) (claudeResult, bool) {
	var res claudeResult
	found := false
	sc := bufio.NewScanner(strings.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64<<10), diagLimit+1)
	for sc.Scan() {
		var ev claudeResult
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "result" {
			res, found = ev, true
		}
	}
	return res, found
}

func (c ClaudeJudge) Ask(ctx context.Context, prompt string, images ...string) (string, error) {
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	input, err := claudeInput(prompt, JudgeImages(images))
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "feedbackkit-judge-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cmd := exec.CommandContext(ctx, bin, ClaudeArgs(c.Model)...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(string(input))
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
	// Claude Code prints its errors (a usage limit, a missing sign-in) on stdout, as plain text or as an error
	// result, so a failed run's stdout is diagnostics too; like stderr it is read only to name the failure.
	out := &tailBuffer{max: diagLimit}
	diag := &tailBuffer{max: diagLimit}
	cmd.Stdout, cmd.Stderr = out, diag
	cmd.WaitDelay = judgeWaitDelay
	runErr := cmd.Run()
	if runErr != nil && exitedCleanly(cmd, runErr) {
		runErr = nil
	}
	res, found := lastResult(out.String())
	switch {
	case found && res.IsError:
		return "", ClassifyFailure("claude", runErr, ctx.Err(), diag.String()+"\n"+res.Result, prompt)
	case runErr != nil:
		return "", ClassifyFailure("claude", runErr, ctx.Err(), diag.String()+"\n"+out.String(), prompt)
	}
	answer := strings.TrimSpace(res.Result)
	if answer == "" {
		return "", &JudgeError{Judge: "claude", Reason: FailOther, Detail: "empty answer"}
	}
	if c.OnUsage != nil {
		u := res.Usage
		u.CostUSD = res.CostUSD
		c.OnUsage(u)
	}
	return answer, nil
}
