package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
)

const claudePickTimeout = 10 * time.Second

// claudeLaunch says how a Claude builder gets its account. With an Account it runs through `claude-switch`, which keeps
// its sessions in ~/.claude; without one it runs `claude` in ConfigDir.
type claudeLaunch struct {
	SwitchBin string
	Account   string
	ConfigDir string
}

// stateDir is the config dir whose state file holds the folder trust for this launch; "" is the default one.
func (l claudeLaunch) stateDir() string {
	if l.Account != "" {
		return ""
	}
	return l.ConfigDir
}

// pickClaudeAccount asks `claude-switch pick` which account a new session should start on. It returns "" when the
// configured account should be used: the command is missing or fails, or it has no usage reading for its choice.
var pickClaudeAccount = func(ctx context.Context, cfg config.Config, model string) string {
	args := []string{"pick", "--json", "--for", "new"}
	if model = strings.TrimSpace(model); model != "" {
		args = append(args, "--model", model)
	}
	ctx, cancel := context.WithTimeout(ctx, claudePickTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, resolveClaudeSwitchBin(cfg.ClaudeSwitchBin), args...).Output()
	if err != nil {
		return ""
	}
	return parseClaudePick(out)
}

func parseClaudePick(raw []byte) string {
	var picked struct {
		Account    string `json:"account"`
		Candidates []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &picked); err != nil || picked.Account == "" {
		return ""
	}
	for _, c := range picked.Candidates {
		if c.Name == picked.Account && c.State != "" && c.State != "unknown" {
			return picked.Account
		}
	}
	return ""
}

// newBuilderLaunch chooses the account for a new Claude builder.
func newBuilderLaunch(ctx context.Context, cfg config.Config, model string) claudeLaunch {
	return builderLaunch(cfg, pickClaudeAccount(ctx, cfg, model))
}

// builderLaunch is the launch for a builder on account, or on the configured config dir when account is "". A builder
// is resumed the way it was started, because the two ways keep sessions in different folders.
func builderLaunch(cfg config.Config, account string) claudeLaunch {
	if account != "" {
		return claudeLaunch{SwitchBin: resolveClaudeSwitchBin(cfg.ClaudeSwitchBin), Account: account}
	}
	return claudeLaunch{ConfigDir: config.LoadRuntimeBuilderConfigDir(cfg.StateDir, cfg.BuilderConfigDir)}
}
