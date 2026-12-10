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

// claudeLaunch says how a Claude builder gets its account. With an Account it runs through `claude-switch`, which signs it
// in there; without one it uses the sign-in of ConfigDir. Its settings and sessions are in ConfigDir either way ("" is the
// default folder), so a picked account changes only whose quota is used.
type claudeLaunch struct {
	SwitchBin string
	Account   string
	ConfigDir string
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

// builderLaunch is the launch for a builder on account, or on the sign-in of the configured folder when account is "".
func builderLaunch(cfg config.Config, account string) claudeLaunch {
	launch := claudeLaunch{ConfigDir: config.LoadRuntimeBuilderConfigDir(cfg.StateDir, cfg.BuilderConfigDir)}
	if account != "" {
		launch.SwitchBin, launch.Account = resolveClaudeSwitchBin(cfg.ClaudeSwitchBin), account
	}
	return launch
}

// switchConfigDirArgs tells claude-switch to use the launch's folder instead of the default one.
func (l claudeLaunch) switchConfigDirArgs() []string {
	if l.ConfigDir == "" {
		return nil
	}
	return []string{"--config-dir", l.ConfigDir}
}
