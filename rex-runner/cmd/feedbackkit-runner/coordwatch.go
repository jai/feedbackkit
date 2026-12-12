package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// persistentTabSpec describes one long-lived Rex tab supervised by feedbackkit-runner
// (Tab 1 Coordinator Main or optional Tab 2 Orchestrator).
type persistentTabSpec struct {
	Role        string       // "coordinator" | "orchestrator"
	Target      inbox.Target // inbox.TargetMain | inbox.TargetOrchestrator
	WindowLabel string
	Dir         string
	Agent       string
	Launcher    string
	Model       string
	Effort      string
	ClaudeName  string
}

func mainTabSpec(cfg config.Config) persistentTabSpec {
	win := strings.TrimSpace(cfg.CoordWindow)
	if win == "" {
		win = config.DefaultCoordWindow
	}
	return persistentTabSpec{
		Role:        "coordinator",
		Target:      inbox.TargetMain,
		WindowLabel: win,
		Dir:         cfg.CoordDir,
		Agent:       cfg.CoordAgent,
		Launcher:    cfg.CoordLauncher,
		Model:       cfg.CoordModel,
		Effort:      cfg.CoordEffort,
		ClaudeName:  "feedback-coordinator",
	}
}

func orchestratorTabSpec(cfg config.Config) persistentTabSpec {
	win := strings.TrimSpace(cfg.OrchestratorWindow)
	if win == "" {
		win = config.DefaultOrchestratorWindow
	}
	agent := strings.TrimSpace(cfg.OrchestratorAgent)
	if agent == "" {
		agent = config.DefaultOrchestratorAgent
	}
	model := strings.TrimSpace(cfg.OrchestratorModel)
	if model == "" {
		model = config.DefaultOrchestratorModel
	}
	launcher := strings.TrimSpace(cfg.OrchestratorLauncher)
	if launcher == "" {
		launcher = cfg.CoordLauncher
	}
	return persistentTabSpec{
		Role:        "orchestrator",
		Target:      inbox.TargetOrchestrator,
		WindowLabel: win,
		Dir:         cfg.OrchestratorDir,
		Agent:       agent,
		Launcher:    launcher,
		Model:       model,
		Effort:      cfg.OrchestratorEffort,
		ClaudeName:  "feedback-orchestrator",
	}
}

const (
	coordRestartCooldown = 60 * time.Second
	coordRestartWindow   = 10 * time.Minute
	coordMaxRestarts     = 3
)

// resolveClaudeSwitchBin locates the Go `claude-switch` binary from jai/tools.
// Under launchd, mise shims may not be on PATH, so we check `~/.local/share/mise/shims/claude-switch` as a fallback.
var resolveClaudeSwitchBin = func(configured string) string {
	if s := strings.TrimSpace(configured); s != "" {
		return s
	}
	if p, err := exec.LookPath("claude-switch"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		shim := filepath.Join(home, ".local", "share", "mise", "shims", "claude-switch")
		if _, err := os.Stat(shim); err == nil {
			return shim
		}
	}
	return "claude-switch"
}

// ensureCoordSessionID reads the coordinator's pinned UUID from `<coordDir>/.session-id`,
// creating one if the file does not exist yet.
func ensureCoordSessionID(coordDir string) (string, error) {
	if err := os.MkdirAll(coordDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(coordDir, ".session-id")
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); id != "" {
			return id, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	id := newUUIDv4()
	if err := os.WriteFile(path, []byte(id+"\n"), 0o600); err != nil {
		return "", err
	}
	return id, nil
}

// coordTranscriptExists reports whether the coordinator's pinned Claude transcript exists under ~/.claude.
var coordTranscriptExists = func(coordDir, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	encoded := strings.ReplaceAll(coordDir, "/", "-")
	direct := filepath.Join(home, ".claude", "projects", encoded, sessionID+".jsonl")
	if _, err := os.Stat(direct); err == nil {
		return true
	}
	return transcriptExists(sessionID)
}

// resolveAgyBin locates the Antigravity CLI (`agy`), checking Homebrew's bin path as a launchd fallback.
var resolveAgyBin = func() string {
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	if _, err := os.Stat("/opt/homebrew/bin/agy"); err == nil {
		return "/opt/homebrew/bin/agy"
	}
	return "agy"
}

// agySettingsPath locates Antigravity CLI's settings.json where exact trustedWorkspaces paths are stored.
var agySettingsPath = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
}

// ensureAgyTrustedWorkspace idempotently appends dir to ~/.gemini/antigravity-cli/settings.json
// trustedWorkspaces so newly spawned Antigravity builders do not stall on the folder trust prompt.
func ensureAgyTrustedWorkspace(dir string) error {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" || dir == "." {
		return nil
	}
	settingsFile := agySettingsPath()
	if settingsFile == "" {
		return nil
	}
	doc := map[string]any{}
	if raw, err := os.ReadFile(settingsFile); err == nil {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	var list []string
	if existing, ok := doc["trustedWorkspaces"].([]any); ok {
		for _, item := range existing {
			if s, ok := item.(string); ok {
				if filepath.Clean(s) == dir {
					return nil
				}
				list = append(list, s)
			}
		}
	}
	list = append(list, dir)
	doc["trustedWorkspaces"] = list
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.MkdirAll(filepath.Dir(settingsFile), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(settingsFile), "settings-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, settingsFile)
}

// agyCoordStarted reports whether an Antigravity coordinator session has already run in coordDir.
var agyCoordStarted = func(coordDir string) bool {
	if coordDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(coordDir, ".agy-started"))
	return err == nil
}

// coordinatorCommand builds the command that launches or resumes the Tab 1 feedback coordinator inside Rex.
func coordinatorCommand(cfg config.Config, sessionID string, hasTranscript bool) []string {
	return tabCommand(cfg, mainTabSpec(cfg), sessionID, hasTranscript)
}

// tabAgentModel returns the agent and model a persistent tab launches with. The status push names this model only when
// it cannot read the model the tab's session runs (tabReportedModel).
func tabAgentModel(spec persistentTabSpec) (agent, model string) {
	model = strings.TrimSpace(spec.Model)
	if strings.EqualFold(strings.TrimSpace(spec.Agent), "agy") {
		if model == "" || strings.HasPrefix(model, "claude-fable") {
			model = config.DefaultAgyCoordModel
			if spec.Target == inbox.TargetOrchestrator {
				model = config.DefaultOrchestratorModel
			}
		}
		return "agy", model
	}
	if model == "" {
		model = config.DefaultCoordModel
	}
	return "claude", model
}

// tabCommand builds the command that launches or resumes one persistent tab (coordinator or orchestrator)
// inside Rex without any wrapper shell script. Supports both Claude (`claude-switch`) and Antigravity (`agy`). A new
// Claude session starts on the account `claude-switch pick` names, else on spec.Launcher.
func tabCommand(cfg config.Config, spec persistentTabSpec, sessionID string, hasTranscript bool) []string {
	agent, model := tabAgentModel(spec)
	if agent == "agy" {
		args := []string{
			"env", "REX_SESSION_NAMING=false",
			resolveAgyBin(), "--dangerously-skip-permissions", "--model", model,
		}
		if hasTranscript {
			args = append(args, "--continue")
		}
		return args
	}
	bin := resolveClaudeSwitchBin(cfg.ClaudeSwitchBin)
	claudeArgs := []string{"--dangerously-skip-permissions", "--model", model}
	if effort := strings.TrimSpace(spec.Effort); effort != "" {
		claudeArgs = append(claudeArgs, "--effort", effort)
	}
	if hasTranscript && sessionID != "" {
		return append([]string{
			"env", "REX_SESSION_NAMING=false",
			bin, "resume", sessionID, "--next", "--",
		}, claudeArgs...)
	}
	launcher := pickClaudeAccount(context.Background(), cfg, model)
	if launcher == "" {
		launcher = strings.TrimSpace(spec.Launcher)
	}
	if launcher == "" {
		launcher = config.DefaultCoordLauncher
	}
	args := append([]string{
		"env", "REX_SESSION_NAMING=false",
		bin, "run", "--account", launcher, "--",
	}, claudeArgs...)
	if sessionID != "" {
		args = append(args, "--session-id", sessionID)
	}
	claudeName := spec.ClaudeName
	if claudeName == "" {
		claudeName = "feedback-coordinator"
	}
	args = append(args, "--name", claudeName)
	return args
}

// rateLimitMarkers are unambiguous bottom-of-screen Claude usage-limit banners.
var rateLimitMarkers = []string{
	"you've hit your limit",
	"you've hit your weekly limit",
	"hit your weekly limit",
	"out of extra usage",
	"stop and wait for limit to reset",
}

// exitedMarkers are unambiguous bottom-of-screen lines showing Claude exited back to Rex/shell.
var exitedMarkers = []string{
	"resume this session with:",
	"[process exited",
	"process exited with status",
	"command not found",
}

// claudeAliveMarkers indicate Claude Code or Antigravity live TUI chrome is still drawn at the bottom of the pane.
var claudeAliveMarkers = []string{
	"bypass permissions",
	"shift+tab to cycle",
	"esc to interrupt",
	"ctrl+o to expand",
	"auto ·",
	"gemini 4",
	"gemini 3",
	"claude opus",
	"claude sonnet",
	"tip: use /",
	"esc to cancel",
}

func containsMarker(line string, markers []string) bool {
	return slices.ContainsFunc(markers, func(marker string) bool { return strings.Contains(line, marker) })
}

type tabLimitBaseline struct {
	BlockID    string         `json:"block_id"`
	LaunchedAt time.Time      `json:"launched_at"`
	Counts     map[string]int `json:"counts"`
}

func normalizedScreenTail(screen string) []string {
	var tail []string
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0 && len(tail) < 12; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			tail = append(tail, strings.ToLower(line))
		}
	}
	return tail
}

func limitLineCounts(screen string) map[string]int {
	counts := map[string]int{}
	for rawLine := range strings.SplitSeq(screen, "\n") {
		line := strings.ToLower(strings.TrimSpace(rawLine))
		if containsMarker(line, rateLimitMarkers) {
			counts[line]++
		}
	}
	return counts
}

func withTabLimitBaseline(stateDir string, spec persistentTabSpec, fn func(path string) error) error {
	key := spec.Role + "-limit-baseline"
	return state.WithChatLock(stateDir, key, func() error {
		return fn(filepath.Join(stateDir, key+".json"))
	})
}

// capturePersistentTab shares the launch's baseline between serve and independent drains.
// An existing pane has no baseline unless ensurePersistentTab launched that exact block.
func capturePersistentTab(ctx context.Context, rc *rex.Client, stateDir string, spec persistentTabSpec, tab rex.CreatedWindow) (screen, reason string, err error) {
	err = withTabLimitBaseline(stateDir, spec, func(path string) error {
		var captureErr error
		screen, captureErr = rc.Capture(ctx, tab.SessionID, tab.BlockID)
		if captureErr != nil {
			return captureErr
		}

		var baseline tabLimitBaseline
		raw, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if err := json.Unmarshal(raw, &baseline); err != nil {
				return err
			}
		}
		if baseline.BlockID != tab.BlockID || baseline.LaunchedAt.IsZero() {
			reason = coordinatorDownReason(screen, nil)
			return nil
		}
		if (baseline.Counts == nil || len(baseline.Counts) != 0) && slices.ContainsFunc(normalizedScreenTail(screen), func(line string) bool {
			return line == "❯" || line == ">" || containsMarker(line, claudeAliveMarkers) || containsMarker(line, rateLimitMarkers)
		}) {
			// Include scrollback: scrolling a resumed banner into the tail is not new output.
			counts := limitLineCounts(screen)
			changed := baseline.Counts == nil
			if changed {
				baseline.Counts = counts
			} else {
				// As old occurrences leave scrollback, release their allowance. If the
				// same banner appears again later, it is new even at its original count.
				for line, previous := range baseline.Counts {
					if count := counts[line]; count < previous {
						if count == 0 {
							delete(baseline.Counts, line)
						} else {
							baseline.Counts[line] = count
						}
						changed = true
					}
				}
			}
			if changed {
				if err := state.WriteAtomic(path, baseline); err != nil {
					return err
				}
			}
		}
		reason = coordinatorDownReason(screen, baseline.Counts)
		return nil
	})
	return screen, reason, err
}

// coordinatorDownReason inspects the bottom of the pane for a fresh limit or an exit.
func coordinatorDownReason(screen string, baseline map[string]int) string {
	tail := normalizedScreenTail(screen)
	if len(tail) == 0 {
		return ""
	}
	var counts map[string]int
	for _, line := range tail {
		if !containsMarker(line, rateLimitMarkers) {
			continue
		}
		if baseline[line] == 0 {
			return "rate_limit"
		}
		if counts == nil {
			counts = limitLineCounts(screen)
		}
		if counts[line] > baseline[line] {
			return "rate_limit"
		}
	}
	// Check exited markers on the last 5 non-empty lines only (older scrollback could quote them).
	lastFive := tail
	if len(lastFive) > 5 {
		lastFive = lastFive[:5]
	}
	for _, line := range lastFive {
		for _, m := range exitedMarkers {
			if strings.Contains(line, m) {
				return "exited"
			}
		}
	}
	// Bare shell prompt at the very bottom with zero Claude TUI chrome in the last 6 lines.
	lastLine := tail[0]
	hasChrome := false
	checkChrome := tail
	if len(checkChrome) > 6 {
		checkChrome = checkChrome[:6]
	}
	for _, line := range checkChrome {
		for _, c := range claudeAliveMarkers {
			if strings.Contains(line, c) {
				hasChrome = true
				break
			}
		}
	}
	if !hasChrome && looksLikeShell(lastLine) {
		return "exited"
	}
	return ""
}

var (
	// emptyPromptRe is a line that ends in a prompt sign with nothing typed after it. A digit before "%" is a percentage,
	// such as a progress line of a live agent.
	emptyPromptRe = regexp.MustCompile(`(?:^|[^0-9])%$|\$$`)
	// userHostPromptRe is a prompt that starts with user@host and a folder, with or without a typed command:
	// "user@host dir % ls", "user@host:~/dir$", "[user@host dir]$", "(venv) user@host:/#", "user@host ~>".
	userHostPromptRe = regexp.MustCompile(`^(?:\(\S+\) )?\[?[\w.-]+@[\w.-]+[: ]\s?\S*?\]?(?: \([^)]*\))?(?:\s?[%$#]|>)(?:\s|$)`)
)

// looksLikeShell reports whether the last line of a pane is a shell prompt or a zsh error, so the agent is gone.
func looksLikeShell(line string) bool {
	return emptyPromptRe.MatchString(line) || userHostPromptRe.MatchString(line) || strings.Contains(line, "zsh: ")
}

// scanSessionLimit asks `claude-switch limits --scan-session` to record a limit before failover. claude-switch knows which
// account the session runs on; the configured launcher may be another one.
var scanSessionLimit = func(ctx context.Context, cfg config.Config, sessionID string) {
	if sessionID == "" {
		return
	}
	bin := resolveClaudeSwitchBin(cfg.ClaudeSwitchBin)
	cmd := exec.CommandContext(ctx, bin, "limits", "--scan-session", sessionID)
	_ = cmd.Run()
}

var (
	coordAlertMu sync.Mutex
	coordAlertAt time.Time
)

var alertCoordinatorDown = func(reason string) {
	coordAlertMu.Lock()
	defer coordAlertMu.Unlock()
	if time.Since(coordAlertAt) < 10*time.Minute {
		return
	}
	coordAlertAt = time.Now()
	msg := fmt.Sprintf("Feedback coordinator watchdog needs attention: %s", reason)
	log.Printf("ALERT: %s", msg)
	var cmd *exec.Cmd
	if custom := strings.TrimSpace(os.Getenv("FEEDBACK_ALERT_CMD")); custom != "" {
		cmd = exec.Command(custom, msg)
	} else {
		cmd = exec.Command("osascript", "-e", "on run argv\ndisplay notification (item 1 of argv) with title \"FeedbackKit\"\nend run", msg)
	}
	if err := cmd.Run(); err != nil {
		log.Printf("coordinator alert failed: %v", err)
	}
}

// coordWatchdog supervises the feedback coordinator pane inside `rex-runner serve`.
// It enforces restart cooldown + sliding-window caps so a broken account never thrash-loops.
type coordWatchdog struct {
	mu          sync.Mutex
	shellSince  map[string]time.Time // block ID -> first check that found no agent in the foreground
	restarts    []time.Time
	lastRestart time.Time
	now         func() time.Time
	cooldown    time.Duration
	window      time.Duration
	maxInWindow int
}

func newCoordWatchdog() *coordWatchdog {
	return &coordWatchdog{
		now:         time.Now,
		cooldown:    coordRestartCooldown,
		window:      coordRestartWindow,
		maxInWindow: coordMaxRestarts,
	}
}

func (w *coordWatchdog) allowRestart() (bool, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	if !w.lastRestart.IsZero() && now.Sub(w.lastRestart) < w.cooldown {
		return false, fmt.Sprintf("restart cooldown active (%s remaining)", (w.cooldown - now.Sub(w.lastRestart)).Round(time.Second))
	}
	kept := w.restarts[:0]
	for _, t := range w.restarts {
		if now.Sub(t) < w.window {
			kept = append(kept, t)
		}
	}
	w.restarts = kept
	if len(w.restarts) >= w.maxInWindow {
		return false, fmt.Sprintf("coordinator restarted %d times in %s; pausing auto-restart", len(w.restarts), w.window)
	}
	w.lastRestart = now
	w.restarts = append(w.restarts, now)
	return true, ""
}

// processDownGrace is how long a tab may show a shell or no program before the watchdog relaunches its agent.
// After a reboot Rex resumes the agent from the user's shell, so the shell is briefly in the foreground.
const processDownGrace = 45 * time.Second

// processDownReason returns "exited" once the tab has shown a shell, or no program at all, for
// processDownGrace; the screen check alone misses a shell whose prompt does not end in % or $.
func (w *coordWatchdog) processDownReason(ctx context.Context, rc *rex.Client, tab rex.CreatedWindow) string {
	proc, err := rc.BlockProcess(ctx, tab.SessionID, tab.BlockID)
	if err != nil || proc == nil {
		return ""
	}
	fg := proc.Foreground
	down := fg.IsShell() || ((fg == nil || (fg.Name == "" && fg.Argv0 == "")) && proc.LastExit != nil)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.shellSince == nil {
		w.shellSince = map[string]time.Time{}
	}
	if !down {
		delete(w.shellSince, tab.BlockID)
		return ""
	}
	now := w.now()
	first, seen := w.shellSince[tab.BlockID]
	if !seen {
		w.shellSince[tab.BlockID] = now
		return ""
	}
	if now.Sub(first) < processDownGrace {
		return ""
	}
	delete(w.shellSince, tab.BlockID)
	return "exited"
}

// check verifies that the Tab 1 coordinator window exists and its agent is healthy inside it.
func (w *coordWatchdog) check(ctx context.Context, cfg config.Config, rc *rex.Client, current rex.CreatedWindow) (rex.CreatedWindow, bool, error) {
	return w.checkTab(ctx, cfg, rc, mainTabSpec(cfg), current)
}

// checkTab verifies that one persistent tab (coordinator or orchestrator) exists and its agent is healthy.
// Returns (updatedTab, changed, err). When changed is true, callers should rebind OSC 7501 tracking.
func (w *coordWatchdog) checkTab(ctx context.Context, cfg config.Config, rc *rex.Client, spec persistentTabSpec, current rex.CreatedWindow) (rex.CreatedWindow, bool, error) {
	sess, err := findCoordSession(ctx, cfg, rc)
	if err != nil {
		return current, false, err
	}
	var liveWin *rex.Window
	if sess != nil {
		wins, err := rc.ListWindows(ctx, sess.SessionID)
		if err != nil {
			return current, false, err
		}
		for i := range wins {
			if wins[i].Label == spec.WindowLabel {
				liveWin = &wins[i]
				break
			}
		}
	}

	// Case 1: session or target tab vanished.
	if sess == nil || liveWin == nil {
		ok, why := w.allowRestart()
		if !ok {
			alertCoordinatorDown(fmt.Sprintf("%s: %s", spec.Role, why))
			return current, false, nil
		}
		log.Printf("%s watchdog: tab %q missing; recreating (%s)", spec.Role, spec.WindowLabel, spec.Agent)
		recreated, err := ensurePersistentTab(ctx, cfg, rc, spec)
		if err != nil {
			alertCoordinatorDown(fmt.Sprintf("%s recreate failed: %s", spec.Role, err.Error()))
			return current, false, err
		}
		return recreated, true, nil
	}

	// Keep current target synced if another actor already recreated the tab.
	updated := rex.CreatedWindow{
		SessionID: sess.SessionID,
		WindowID:  liveWin.WindowID,
		BlockID:   liveWin.FocusedBlockID,
	}
	rebound := updated.SessionID != current.SessionID || updated.BlockID != current.BlockID

	screen, reason, err := capturePersistentTab(ctx, rc, cfg.StateDir, spec, updated)
	if err != nil {
		return updated, rebound, err
	}
	// Auto-dismiss non-destructive nag modals (e.g. "We recommend compacting earlier · esc not now")
	// so persistent tabs never stall overnight waiting for Escape.
	if rex.DialogMarker(screen) == "esc not now" {
		log.Printf("%s watchdog: dismissing %q modal via Escape in %s", spec.Role, "esc not now", updated.BlockID)
		if err := rc.SendKey(ctx, updated.SessionID, updated.BlockID, "escape"); err != nil {
			log.Printf("%s watchdog: send escape failed: %v", spec.Role, err)
		}
		return updated, rebound, nil
	}
	if reason == "" {
		reason = w.processDownReason(ctx, rc, updated)
	}
	if reason == "" {
		return updated, rebound, nil
	}

	ok, why := w.allowRestart()
	if !ok {
		alertCoordinatorDown(fmt.Sprintf("%s %s (%s)", spec.Role, reason, why))
		return updated, rebound, nil
	}
	log.Printf("%s watchdog: detected %s in %s; relaunching (%s)", spec.Role, reason, updated.BlockID, spec.Agent)
	if reason == "rate_limit" && !strings.EqualFold(strings.TrimSpace(spec.Agent), "agy") {
		if sid, err := ensureCoordSessionID(spec.Dir); err == nil {
			scanSessionLimit(ctx, cfg, sid)
		}
	}
	if err := rc.CloseWindow(ctx, updated.SessionID, updated.WindowID); err != nil {
		log.Printf("%s watchdog: close old window %s failed: %v", spec.Role, updated.WindowID, err)
	}
	recreated, err := ensurePersistentTab(ctx, cfg, rc, spec)
	if err != nil {
		alertCoordinatorDown(fmt.Sprintf("%s relaunch failed: %s", spec.Role, err.Error()))
		return updated, rebound, err
	}
	log.Printf("%s watchdog: relaunched %s session=%s window=%s block=%s", spec.Role, spec.Role, recreated.SessionID, recreated.WindowID, recreated.BlockID)
	return recreated, true, nil
}
