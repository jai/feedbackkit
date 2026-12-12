package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const (
	codexFeatureModel   = "gpt-6.3-astra"
	codexDefaultModel   = "gpt-6.2-sol"
	codexDefaultAccount = "default"
)

type codexLaunch struct {
	Account string
	Home    string
	Model   string
	Reason  string
}

var errNoUsableCodexAccount = errors.New("no configured Codex account is authenticated with quota available")

// The CLI's per-home cache is account-scoped. A fallback must not spend a turn
// or require a successful credential refresh just to choose a model.
func defaultCodexHasAstra() bool {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		home = filepath.Join(userHome, ".codex")
	}
	raw, err := os.ReadFile(filepath.Join(home, "models_cache.json"))
	if err != nil {
		return false
	}
	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return false
	}
	for _, model := range catalog.Models {
		if model.Slug == codexFeatureModel && model.Visibility == "list" {
			return true
		}
	}
	return false
}

func selectCodexLaunch(ctx context.Context, cfg config.Config, model string, modelFromDefault, dryRun bool) codexLaunch {
	result := codexLaunch{Account: codexDefaultAccount, Model: model}
	homes, err := config.LoadCodexAccounts(cfg.StateDir)
	switch {
	case err != nil:
		result.Reason = "Codex account configuration is unavailable"
	case len(homes) == 0:
		result.Reason = "no Codex rotation accounts configured"
	default:
		id, err := reserveCodexAccount(ctx, cfg, homes, model, dryRun)
		switch {
		case err == nil:
			return codexLaunch{Account: id, Home: homes[id], Model: model}
		case errors.Is(err, errNoUsableCodexAccount):
			result.Reason = errNoUsableCodexAccount.Error()
		default:
			result.Reason = "Codex rotation state is unavailable"
		}
	}
	if modelFromDefault && result.Model == codexFeatureModel && !defaultCodexHasAstra() {
		result.Model = codexDefaultModel
		result.Reason += "; Astra is absent from the default catalog"
	}
	return result
}

func codexArgs(home string, args ...string) []string {
	cmd := []string{"env"}
	if home != "" {
		// Match isolated account launchers. Inherited provider overrides must not select a different login.
		for _, key := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL", "OPENAI_ORG_ID", "OPENAI_ORGANIZATION", "CODEX_ACCESS_TOKEN"} {
			cmd = append(cmd, "-u", key)
		}
		cmd = append(cmd, "CODEX_HOME="+home)
	}
	return append(append(cmd, "REX_SESSION_NAMING=false", "codex"), args...)
}

type codexQuotaWindow struct {
	UsedPercent int `json:"usedPercent"`
}

type codexQuota struct {
	Model      string            `json:"normalModelSlug"`
	Primary    *codexQuotaWindow `json:"primary"`
	Secondary  *codexQuotaWindow `json:"secondary"`
	Reached    string            `json:"rateLimitReachedType"`
	SpendLimit bool              `json:"spendControlReached"`
}

func (q codexQuota) usage() int {
	if q.Reached != "" || q.SpendLimit {
		return 100
	}
	usage := 0
	for _, window := range []*codexQuotaWindow{q.Primary, q.Secondary} {
		if window != nil {
			usage = max(usage, window.UsedPercent)
		}
	}
	return usage
}

// Ask Codex itself, with the same profile and environment the builder will use.
// Keep account details and provider errors inside the process.
func codexAccountUsage(ctx context.Context, home, model string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	args := codexArgs(home, "app-server", "--listen", "stdio://")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	stopGroup := func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.Cancel = stopGroup
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	defer func() {
		_ = stdin.Close()
		_ = stopGroup()
		_ = cmd.Wait()
	}()

	encoder, decoder := json.NewEncoder(stdin), json.NewDecoder(stdout)
	call := func(id int, method string, params any, out any) error {
		if err := encoder.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return err
		}
		for {
			var reply struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
			}
			if err := decoder.Decode(&reply); err != nil {
				return err
			}
			if reply.ID != id {
				continue
			}
			if len(reply.Result) == 0 {
				return fmt.Errorf("Codex %s did not return a result", method)
			}
			return json.Unmarshal(reply.Result, out)
		}
	}
	var initialized json.RawMessage
	if err := call(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "feedbackkit-runner", "version": "1"}}, &initialized); err != nil {
		return 0, err
	}
	if err := encoder.Encode(map[string]string{"method": "initialized"}); err != nil {
		return 0, err
	}
	var account struct {
		Account struct {
			Type string `json:"type"`
		} `json:"account"`
	}
	if err := call(2, "account/read", map[string]bool{"refreshToken": false}, &account); err != nil {
		return 0, err
	}
	if account.Account.Type != "chatgpt" {
		return 0, errors.New("profile has no ChatGPT login")
	}
	var limits struct {
		Allowed *bool                 `json:"ordinaryUsageAllowed"`
		Default codexQuota            `json:"rateLimits"`
		Buckets map[string]codexQuota `json:"rateLimitsByLimitId"`
	}
	if err := call(3, "account/rateLimits/read", nil, &limits); err != nil {
		return 0, err
	}
	if limits.Allowed != nil && !*limits.Allowed {
		return 100, nil
	}
	used := limits.Default.usage()
	for id, bucket := range limits.Buckets {
		if id == "codex" || bucket.Model == model || id == model {
			used = max(used, bucket.usage())
		}
	}
	return used, nil
}

type codexCandidate struct {
	ID    string
	Usage int
}

func pickCodexAccount(candidates []codexCandidate, starts map[string]uint64) string {
	available := slices.DeleteFunc(slices.Clone(candidates), func(c codexCandidate) bool { return c.Usage >= 100 })
	slices.SortFunc(available, func(a, b codexCandidate) int {
		switch {
		case starts[a.ID] < starts[b.ID]:
			return -1
		case starts[a.ID] > starts[b.ID]:
			return 1
		case a.Usage != b.Usage:
			return a.Usage - b.Usage
		default:
			return strings.Compare(a.ID, b.ID)
		}
	})
	if len(available) == 0 {
		return ""
	}
	return available[0].ID
}

func reserveCodexAccount(ctx context.Context, cfg config.Config, homes map[string]string, model string, dryRun bool) (string, error) {
	candidates := make(chan codexCandidate, len(homes))
	for id, home := range homes {
		go func() {
			used, err := codexAccountUsage(ctx, home, model)
			if err != nil {
				used = 100
			}
			candidates <- codexCandidate{ID: id, Usage: used}
		}()
	}
	usage := make([]codexCandidate, 0, len(homes))
	for range homes {
		usage = append(usage, <-candidates)
	}
	path := filepath.Join(cfg.StateDir, "codex-rotation.json")
	read := func() (map[string]uint64, error) {
		starts := map[string]uint64{}
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return starts, nil
		}
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &starts); err != nil {
			return nil, err
		}
		if starts == nil {
			return nil, errors.New("invalid Codex rotation state")
		}
		return starts, nil
	}
	if !dryRun {
		if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
			return "", err
		}
		lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return "", err
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			return "", err
		}
	}
	starts, err := read()
	if err != nil {
		return "", err
	}
	id := pickCodexAccount(usage, starts)
	if id == "" {
		return "", errNoUsableCodexAccount
	}
	if dryRun {
		return id, nil
	}
	starts[id]++
	return id, state.WriteAtomic(path, starts)
}
