package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	DefaultSessionName        = "feedback-loop"
	DefaultCoordWindow        = "fable-coordinator"
	DefaultCoordAgent         = "claude"
	DefaultCoordLauncher      = "cly"
	DefaultCoordModel         = "claude-fable-5-2"
	DefaultAgyCoordModel      = "gemini-4-neon-medium"
	DefaultAgyBuilderModel    = "gemini-4-neon-high"
	DefaultBuilderAgent       = "claude"
	DefaultClaudeBuilderModel = "claude-opus-5-5"
	DefaultOrchestratorWindow = "orchestrator"
	DefaultOrchestratorAgent  = "agy"
	DefaultOrchestratorModel  = "gemini-4-neon-high"
	DefaultWorkerURL          = "https://featurekit.jai-f89.workers.dev"
)

// Config holds runtime paths and options for feedbackkit-runner.
type Config struct {
	BuilderStallAfter time.Duration
	SessionName       string
	CoordWindow       string
	CoordDir          string
	CoordAgent        string
	CoordLauncher     string
	CoordModel        string
	// CoordEffort is the Claude effort level of the coordinator tab. Empty leaves it to Claude Code.
	CoordEffort     string
	ClaudeSwitchBin string
	// Optional 3-layer routing (Main Session -> Orchestrator -> Builders).
	// Disabled by default for 100% backwards compatibility with 2-layer setups.
	OrchestratorEnabled        bool
	OrchestratorWindow         string
	OrchestratorDir            string
	OrchestratorAgent          string
	OrchestratorLauncher       string
	OrchestratorModel          string
	OrchestratorAddressCommand []string
	OrchestratorAddressHost    string
	// OrchestratorEffort is the Claude effort level of the orchestrator tab. Empty leaves it to Claude Code.
	OrchestratorEffort string
	BuilderAgent       string
	BuilderModel       string
	// BuilderConfigDir is passed to Claude builders as CLAUDE_CONFIG_DIR, so they run on that Claude account.
	// Empty leaves the builder on the default account.
	BuilderConfigDir string
	RunsDir          string
	StateDir         string
	CredsPath        string
	RexBinary        string
	WorkerURL        string
	RunnerToken      string
	// PublicBaseURL is the browser-facing origin for links the runner hands to people (`/changelog#<chat>`, proof
	// links). It may sit behind an SSO proxy that the API client cannot pass, so API calls keep using WorkerURL.
	// Empty falls back to WorkerURL.
	PublicBaseURL string
	// ClaimApps restricts which apps feedbackkit-runner may claim from the Worker.
	// Empty by default so feedbackkit-runner is strictly nondestructive to the existing Python/Orca runner.
	ClaimApps map[string]bool
}

// Default returns machine-local defaults rooted under $HOME.
func Default() Config {
	home, _ := os.UserHomeDir()
	return Config{
		SessionName:          envOr("FEEDBACK_REX_SESSION", DefaultSessionName),
		CoordWindow:          envOr("FEEDBACK_COORD_WINDOW", DefaultCoordWindow),
		CoordDir:             envOr("FEEDBACK_COORD_DIR", filepath.Join(home, "Developer", "feedback-coordinator")),
		CoordAgent:           envOr("FEEDBACK_COORD_AGENT", DefaultCoordAgent),
		CoordLauncher:        envOr("FEEDBACK_COORD_LAUNCHER", DefaultCoordLauncher),
		CoordModel:           envOr("FEEDBACK_COORD_MODEL", envOr("FABLE_MODEL", DefaultCoordModel)),
		CoordEffort:          envOr("FEEDBACK_COORD_EFFORT", ""),
		ClaudeSwitchBin:      envOr("CLAUDE_SWITCH_BIN", ""),
		OrchestratorEnabled:  envBool("FEEDBACK_ORCHESTRATOR_ENABLED", false),
		OrchestratorWindow:   envOr("FEEDBACK_ORCHESTRATOR_WINDOW", DefaultOrchestratorWindow),
		OrchestratorDir:      envOr("FEEDBACK_ORCHESTRATOR_DIR", filepath.Join(home, "Developer", "feedback-orchestrator")),
		OrchestratorAgent:    envOr("FEEDBACK_ORCHESTRATOR_AGENT", DefaultOrchestratorAgent),
		OrchestratorLauncher: envOr("FEEDBACK_ORCHESTRATOR_LAUNCHER", ""),
		OrchestratorModel:    envOr("FEEDBACK_ORCHESTRATOR_MODEL", DefaultOrchestratorModel),
		OrchestratorEffort:   envOr("FEEDBACK_ORCHESTRATOR_EFFORT", ""),
		BuilderAgent:         envOr("FEEDBACK_BUILDER_AGENT", DefaultBuilderAgent),
		BuilderModel:         envOr("FEEDBACK_BUILDER_MODEL", ""),
		BuilderConfigDir:     envOr("FEEDBACK_BUILDER_CONFIG_DIR", ""),
		PublicBaseURL:        envOr("FEEDBACKKIT_PUBLIC_URL", ""),
		RunsDir:              envOr("FEEDBACK_RUNS_DIR", filepath.Join(home, "Developer", "feedback-runs")),
		StateDir:             envOr("FEEDBACK_RUNNER_STATE_DIR", envOr("FEEDBACK_REX_STATE_DIR", filepath.Join(home, "Library", "Application Support", "feedbackkit-rex-runner"))),
		CredsPath:            envOr("FEEDBACK_CREDS_PATH", filepath.Join(home, ".credentials", "feedbackkit")),
		RexBinary:            envOr("REX_BIN", "rex"),
		ClaimApps:            map[string]bool{},
	}
}

// LoadCredentials populates WorkerURL and RunnerToken from CredsPath if not already set.
func (c *Config) LoadCredentials() error {
	if c.WorkerURL == "" {
		c.WorkerURL = strings.TrimSpace(os.Getenv("FEEDBACKKIT_URL"))
	}
	if c.RunnerToken == "" {
		c.RunnerToken = strings.TrimSpace(os.Getenv("FEEDBACKKIT_RUNNER_TOKEN"))
	}
	if c.WorkerURL != "" && c.RunnerToken != "" {
		return nil
	}
	candidates := []string{c.CredsPath}
	if home, err := os.UserHomeDir(); err == nil {
		alt := filepath.Join(home, ".credentials", "featurekit")
		if alt != c.CredsPath {
			candidates = append(candidates, alt)
		}
	}
	for _, path := range candidates {
		if err := c.readCredFile(path); err != nil {
			return err
		}
	}
	if c.WorkerURL == "" && c.RunnerToken != "" {
		c.WorkerURL = DefaultWorkerURL
	}
	return nil
}

func (c *Config) readCredFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "FEEDBACKKIT_URL":
			if c.WorkerURL == "" {
				c.WorkerURL = v
			}
		case "FEEDBACKKIT_RUNNER_TOKEN":
			if c.RunnerToken == "" {
				c.RunnerToken = v
			}
		}
	}
	return sc.Err()
}

// LoadRuntimeClaimApps reads `<stateDir>/config.json` (`{"claim_apps": [...]}`) if present
// and merges it with any CLI-provided app allowlist so switching apps requires no restart.
func LoadRuntimeClaimApps(stateDir string, base map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k, v := range base {
		if v {
			out[k] = true
		}
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return out
	}
	var file struct {
		ClaimApps []string `json:"claim_apps"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return out
	}
	for _, app := range file.ClaimApps {
		slug := strings.TrimSpace(app)
		if slug != "" {
			out[slug] = true
		}
	}
	return out
}

// LoadRuntimeBuilderConfigDir returns the Claude config dir for builders: `FEEDBACK_BUILDER_CONFIG_DIR` (already in
// base) wins, else `builder_config_dir` in `<stateDir>/config.json`, so `spawn` from any shell and the launchd
// `serve` agree without sharing an environment.
func LoadRuntimeBuilderConfigDir(stateDir, base string) string {
	if base != "" {
		return base
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return ""
	}
	var file struct {
		BuilderConfigDir string `json:"builder_config_dir"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return ""
	}
	return strings.TrimSpace(file.BuilderConfigDir)
}

// LoadRuntimeCoordLauncher returns the coordinator's launcher: `FEEDBACK_COORD_LAUNCHER` wins, else `coord_launcher`
// in `<stateDir>/config.json`, else base.
func LoadRuntimeCoordLauncher(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_COORD_LAUNCHER")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "coord_launcher", base)
}

// LoadRuntimeCoordAgent returns the coordinator agent (`claude` or `agy`): `FEEDBACK_COORD_AGENT` wins, else
// `coord_agent` in `<stateDir>/config.json`, else base.
func LoadRuntimeCoordAgent(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_COORD_AGENT")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "coord_agent", base)
}

// LoadRuntimeCoordModel returns the coordinator model: `FEEDBACK_COORD_MODEL` or `FABLE_MODEL` wins, else
// `coord_model` in `<stateDir>/config.json`, else base.
func LoadRuntimeCoordModel(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_COORD_MODEL")) != "" || strings.TrimSpace(os.Getenv("FABLE_MODEL")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "coord_model", base)
}

// LoadRuntimeCoordEffort returns the coordinator's Claude effort level: `FEEDBACK_COORD_EFFORT` wins, else
// `coord_effort` in `<stateDir>/config.json`, else base.
func LoadRuntimeCoordEffort(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_COORD_EFFORT")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "coord_effort", base)
}

// LoadRuntimeOrchestratorEffort returns the orchestrator's Claude effort level: `FEEDBACK_ORCHESTRATOR_EFFORT` wins,
// else `orchestrator_effort` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorEffort(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_EFFORT")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "orchestrator_effort", base)
}

// LoadRuntimeBuilderAgent returns the default builder agent (`claude`, `codex`, or `agy`): `FEEDBACK_BUILDER_AGENT`
// wins, else `builder_agent` in `<stateDir>/config.json`, else base.
func LoadRuntimeBuilderAgent(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_BUILDER_AGENT")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "builder_agent", base)
}

// DefaultBuilderModelFor returns the model a builder agent runs when none is configured for it. An empty result
// leaves the choice to that agent's own CLI.
func DefaultBuilderModelFor(agent string) string {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "agy":
		return DefaultAgyBuilderModel
	case "claude":
		return DefaultClaudeBuilderModel
	default:
		return ""
	}
}

// LoadRuntimeBuilderModel returns the default builder model: `FEEDBACK_BUILDER_MODEL` wins, else `builder_model` in
// `<stateDir>/config.json`, else base.
func LoadRuntimeBuilderModel(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_BUILDER_MODEL")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "builder_model", base)
}

// LoadRuntimeDependencyConsumers reads optional `dependency_consumers` from `<stateDir>/config.json`,
// mapping an upstream library repo (`owner/lib`) to one or more downstream host app repos (`owner/app`)
// so `sync-releases` can track two-hop adoption & release lead times for dual-purpose kit repos.
func LoadRuntimeDependencyConsumers(stateDir string) map[string][]string {
	return loadRuntimeStringListMap(stateDir, "dependency_consumers")
}

// LoadRuntimeDependencyAliases reads optional `dependency_aliases` from `<stateDir>/config.json`,
// mapping an upstream library repo (`owner/lib`) to additional lowercase package/module tokens used
// when matching downstream dependency-bump commits (e.g. when a Swift package name differs from the repo name).
func LoadRuntimeDependencyAliases(stateDir string) map[string][]string {
	return loadRuntimeStringListMap(stateDir, "dependency_aliases")
}

func loadRuntimeStringListMap(stateDir, key string) map[string][]string {
	out := map[string][]string{}
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return out
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return out
	}
	section, ok := root[key]
	if !ok {
		return out
	}
	var mapping map[string][]string
	if err := json.Unmarshal(section, &mapping); err != nil {
		return out
	}
	for src, vals := range mapping {
		k := strings.ToLower(strings.TrimSpace(src))
		if k == "" {
			continue
		}
		var clean []string
		for _, v := range vals {
			if s := strings.TrimSpace(v); s != "" {
				clean = append(clean, s)
			}
		}
		if len(clean) > 0 {
			out[k] = clean
		}
	}
	return out
}

// LoadRuntimeOrchestratorEnabled returns whether 3-layer routing is enabled:
// `FEEDBACK_ORCHESTRATOR_ENABLED` wins, else `orchestrator_enabled` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorEnabled(stateDir string, base bool) bool {
	if raw := strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_ENABLED")); raw != "" {
		return parseBool(raw, base)
	}
	return loadRuntimeBool(stateDir, "orchestrator_enabled", base)
}

// LoadRuntimeOrchestratorWindow returns the Tab 2 Rex window label: `FEEDBACK_ORCHESTRATOR_WINDOW` wins,
// else `orchestrator_window` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorWindow(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_WINDOW")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "orchestrator_window", base)
}

// LoadRuntimeCoordDir returns the Tab 1 working directory: `FEEDBACK_COORD_DIR` wins,
// else `coord_dir` in `<stateDir>/config.json`, else base.
func LoadRuntimeCoordDir(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_COORD_DIR")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "coord_dir", base)
}

// LoadRuntimeRunsDir returns the builder runs directory: `FEEDBACK_RUNS_DIR` wins,
// else `runs_dir` in `<stateDir>/config.json`, else base.
func LoadRuntimeRunsDir(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_RUNS_DIR")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "runs_dir", base)
}

// LoadRuntimeOrchestratorDir returns the Tab 2 working directory: `FEEDBACK_ORCHESTRATOR_DIR` wins,
// else `orchestrator_dir` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorDir(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_DIR")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "orchestrator_dir", base)
}

// LoadRuntimeOrchestratorAgent returns the Tab 2 agent (`agy` or `claude`): `FEEDBACK_ORCHESTRATOR_AGENT` wins,
// else `orchestrator_agent` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorAgent(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_AGENT")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "orchestrator_agent", base)
}

// LoadRuntimeOrchestratorLauncher returns the Tab 2 Claude account launcher: `FEEDBACK_ORCHESTRATOR_LAUNCHER` wins,
// else `orchestrator_launcher` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorLauncher(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_LAUNCHER")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "orchestrator_launcher", base)
}

// LoadRuntimeOrchestratorModel returns the Tab 2 model: `FEEDBACK_ORCHESTRATOR_MODEL` wins,
// else `orchestrator_model` in `<stateDir>/config.json`, else base.
func LoadRuntimeOrchestratorModel(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACK_ORCHESTRATOR_MODEL")) != "" {
		return base
	}
	return loadRuntimeString(stateDir, "orchestrator_model", base)
}

// LoadRuntimePublicBaseURL returns the browser-facing base URL for links: `FEEDBACKKIT_PUBLIC_URL` (already in base)
// wins, else `public_base_url` in `<stateDir>/config.json`, else base. Values that are not absolute http(s) URLs
// are ignored.
func LoadRuntimePublicBaseURL(stateDir, base string) string {
	if strings.TrimSpace(os.Getenv("FEEDBACKKIT_PUBLIC_URL")) != "" {
		return normalizeBaseURL(base)
	}
	if v := normalizeBaseURL(loadRuntimeString(stateDir, "public_base_url", "")); v != "" {
		return v
	}
	return normalizeBaseURL(base)
}

// PublicURL returns the base URL for links shown to people: PublicBaseURL when set, else WorkerURL, without a
// trailing slash.
func (c Config) PublicURL() string {
	if v := normalizeBaseURL(c.PublicBaseURL); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(c.WorkerURL), "/")
}

func normalizeBaseURL(raw string) string {
	v := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return v
}

// ApplyRuntimeOverrides reloads runtime agent, model, and orchestrator overrides from `<stateDir>/config.json`
// while preserving explicit environment-variable overrides.
func ApplyRuntimeOverrides(cfg Config) Config {
	cfg.OrchestratorAddressHost, cfg.OrchestratorAddressCommand = loadOrchestratorAddressSettings(cfg.StateDir)

	cfg.CoordDir = LoadRuntimeCoordDir(cfg.StateDir, cfg.CoordDir)
	cfg.CoordAgent = LoadRuntimeCoordAgent(cfg.StateDir, cfg.CoordAgent)
	cfg.CoordLauncher = LoadRuntimeCoordLauncher(cfg.StateDir, cfg.CoordLauncher)
	cfg.CoordModel = LoadRuntimeCoordModel(cfg.StateDir, cfg.CoordModel)
	cfg.CoordEffort = LoadRuntimeCoordEffort(cfg.StateDir, cfg.CoordEffort)
	cfg.OrchestratorEnabled = LoadRuntimeOrchestratorEnabled(cfg.StateDir, cfg.OrchestratorEnabled)
	cfg.OrchestratorWindow = LoadRuntimeOrchestratorWindow(cfg.StateDir, cfg.OrchestratorWindow)
	cfg.OrchestratorDir = LoadRuntimeOrchestratorDir(cfg.StateDir, cfg.OrchestratorDir)
	cfg.OrchestratorAgent = LoadRuntimeOrchestratorAgent(cfg.StateDir, cfg.OrchestratorAgent)
	cfg.OrchestratorLauncher = LoadRuntimeOrchestratorLauncher(cfg.StateDir, cfg.OrchestratorLauncher)
	cfg.OrchestratorModel = LoadRuntimeOrchestratorModel(cfg.StateDir, cfg.OrchestratorModel)
	cfg.OrchestratorEffort = LoadRuntimeOrchestratorEffort(cfg.StateDir, cfg.OrchestratorEffort)
	cfg.BuilderAgent = LoadRuntimeBuilderAgent(cfg.StateDir, cfg.BuilderAgent)
	cfg.BuilderModel = LoadRuntimeBuilderModel(cfg.StateDir, cfg.BuilderModel)
	cfg.RunsDir = LoadRuntimeRunsDir(cfg.StateDir, cfg.RunsDir)
	cfg.PublicBaseURL = LoadRuntimePublicBaseURL(cfg.StateDir, cfg.PublicBaseURL)
	return cfg
}

func loadRuntimeBool(stateDir, key string, fallback bool) bool {
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return fallback
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return fallback
	}
	if v, ok := m[key].(bool); ok {
		return v
	}
	return fallback
}

func loadRuntimeString(stateDir, key, fallback string) string {
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return fallback
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return fallback
	}
	if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

// ParseAppList parses a comma-separated list of app slugs into a lookup set.
func ParseAppList(csv string) map[string]bool {
	out := map[string]bool{}
	for _, raw := range strings.Split(csv, ",") {
		slug := strings.TrimSpace(raw)
		if slug != "" {
			out[slug] = true
		}
	}
	return out
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return parseBool(v, fallback)
}

func parseBool(raw string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// LoadRuntimeGitIncludes reads optional `git_includes` from `<stateDir>/config.json`: a GitHub owner to the full path of a
// git config file that builders use in their clones of that owner's repos, such as one with the commit address.
func LoadRuntimeGitIncludes(stateDir string) map[string]string {
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return nil
	}
	var file struct {
		GitIncludes map[string]string `json:"git_includes"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil
	}
	out := map[string]string{}
	for owner, path := range file.GitIncludes {
		if path = strings.TrimSpace(path); path != "" {
			out[owner] = path
		}
	}
	return out
}

// LoadRuntimeGitTemplateDir reads optional `git_template_dir` from `<stateDir>/config.json`: the full path of a folder git
// copies into the .git of each clone a builder makes, such as one with commit hooks. Empty when it is not set.
func LoadRuntimeGitTemplateDir(stateDir string) string {
	return loadRuntimeString(stateDir, "git_template_dir", "")
}

// IssueSettings configure issue tracking for bug chats (config.json `issues`, read on every use so it hot-reloads).
// The names and patterns the public-repo gate adds stay in this private file, never in the repo.
type IssueSettings struct {
	// Enabled turns on triage at claim, the gates and the daily audit. FEEDBACK_ISSUES_ENABLED overrides it.
	Enabled bool `json:"enabled"`
	// Optional Codex model and CLI overrides for issue judging.
	Model   string `json:"model"`
	Command string `json:"command"`
	// ClaudeModel and ClaudeCommand configure the Claude judge; ConfigDir is the Claude config dir (account) it runs
	// on, falling back to the builder's.
	ClaudeModel   string `json:"claude_model"`
	ClaudeCommand string `json:"claude_command"`
	ConfigDir     string `json:"config_dir"`
	// JudgeOrder lists the judges to try, first to last: "codex" and "claude". Default: codex, then claude.
	JudgeOrder []string `json:"judge_order"`
	// DenyPatterns (regular expressions) and DenyNames are added to the gate for public repos.
	DenyPatterns []string `json:"deny_patterns"`
	DenyNames    []string `json:"deny_names"`
	// AuditHour (0-23) in AuditTZ is when the daily audit runs.
	AuditHour *int   `json:"audit_hour"`
	AuditTZ   string `json:"audit_tz"`
}

// DefaultIssueAuditHour is the audit's hour when config.json names none, in UTC unless `audit_tz` names a zone.
const DefaultIssueAuditHour = 2

// DefaultIssueModel is the judge's model when config.json names none.
const DefaultIssueModel = "gpt-6.2-sol"

// DefaultIssueClaudeModel is the Claude judge's model when config.json names none.
const DefaultIssueClaudeModel = "claude-sonnet-5-5"

// DefaultIssueJudgeOrder is the judges' order when config.json names none.
var DefaultIssueJudgeOrder = []string{"codex", "claude"}

// LoadIssueSettings reads config.json `issues` with its defaults.
func LoadIssueSettings(stateDir string) IssueSettings {
	s := IssueSettings{}
	if raw, err := os.ReadFile(filepath.Join(stateDir, "config.json")); err == nil {
		var m struct {
			Issues *IssueSettings `json:"issues"`
		}
		if json.Unmarshal(raw, &m) == nil && m.Issues != nil {
			s = *m.Issues
		}
	}
	if v, ok := os.LookupEnv("FEEDBACK_ISSUES_ENABLED"); ok {
		s.Enabled = parseBool(v, s.Enabled)
	}
	if strings.TrimSpace(s.Model) == "" || strings.HasPrefix(s.Model, "claude-") {
		s.Model = DefaultIssueModel
	}
	if s.AuditHour == nil || *s.AuditHour < 0 || *s.AuditHour > 23 {
		hour := DefaultIssueAuditHour
		s.AuditHour = &hour
	}
	if strings.TrimSpace(s.AuditTZ) == "" {
		s.AuditTZ = "UTC"
	}
	if filepath.Base(s.Command) == "claude" {
		s.Command = ""
	}
	if strings.TrimSpace(s.ClaudeModel) == "" {
		s.ClaudeModel = DefaultIssueClaudeModel
	}
	if filepath.Base(s.ClaudeCommand) == "codex" {
		s.ClaudeCommand = ""
	}
	s.ConfigDir = strings.TrimSpace(s.ConfigDir)
	s.JudgeOrder = issueJudgeOrder(s.JudgeOrder)
	return s
}

// issueJudgeOrder keeps the known judges once each, in the order given; none known means the default.
func issueJudgeOrder(order []string) []string {
	var out []string
	for _, j := range order {
		j = strings.ToLower(strings.TrimSpace(j))
		if (j == "codex" || j == "claude") && !slices.Contains(out, j) {
			out = append(out, j)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), DefaultIssueJudgeOrder...)
	}
	return out
}

var codexAccountID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

// LoadCodexAccounts loads the explicit allowlist of local, already authenticated Codex homes.
func LoadCodexAccounts(stateDir string) (map[string]string, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file struct {
		Accounts map[string]string `json:"codex_accounts"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("read Codex accounts: %w", err)
	}
	seen := make(map[string]bool, len(file.Accounts))
	for id, home := range file.Accounts {
		if id == "default" || !codexAccountID.MatchString(id) || !filepath.IsAbs(home) {
			return nil, fmt.Errorf("invalid codex_accounts entry %q: use a short alias other than default, and an absolute Codex home", id)
		}
		resolved, err := filepath.EvalSymlinks(home)
		if os.IsNotExist(err) {
			resolved = filepath.Clean(home)
		} else if err != nil {
			return nil, fmt.Errorf("resolve Codex home for %q: %w", id, err)
		}
		if seen[resolved] {
			return nil, fmt.Errorf("codex_accounts contains aliases for the same home")
		}
		seen[resolved] = true
	}
	return file.Accounts, nil
}

func loadOrchestratorAddressSettings(stateDir string) (string, []string) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "config.json"))
	if err != nil {
		return "", nil
	}
	var file struct {
		Host    string   `json:"orchestrator_address_host"`
		Command []string `json:"orchestrator_address_command"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Command) == 0 || file.Command[0] == "" {
		return "", nil
	}
	return strings.TrimSpace(file.Host), file.Command
}
