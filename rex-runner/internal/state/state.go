package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

var ErrRelinquished = errors.New("run has been relinquished")

const ManifestName = "run.json"

// RunStatus represents the lifecycle state of an ephemeral feedback builder run.
type RunStatus string

const (
	StatusActive       RunStatus = "active"
	StatusWorking      RunStatus = "working"
	StatusBlocked      RunStatus = "blocked"
	StatusDone         RunStatus = "done"
	StatusStopped      RunStatus = "stopped"
	StatusFailed       RunStatus = "failed"
	StatusRelinquished RunStatus = "relinquished"
	StatusKept         RunStatus = "kept"
	StatusReaped       RunStatus = "reaped"
)

// RunManifest is persisted as `<run_dir>/run.json` so a reboot or crash can
// resume the exact builder session in its own folder.
type RunManifest struct {
	// Set until the terminal report is durably queued.
	ReportPending bool `json:"report_pending,omitempty"`
	// Pin the agent that reported done even when its harness has no session ID.
	ReportedPID int `json:"reported_pid,omitempty"`
	// Set after submitting /exit so a delayed exit cannot cause a second submission.
	ExitRequestedBlock string `json:"exit_requested_block,omitempty"`
	// Host and RemoteDir belong to a controller index. Worker marks the actual remote checkout.
	DispatchID        string `json:"dispatch_id,omitempty"`
	Host              string `json:"host,omitempty"`
	RemoteDir         string `json:"remote_dir,omitempty"`
	Worker            bool   `json:"worker,omitempty"`
	Version           int    `json:"version"`
	ChatID            string `json:"chat_id"`
	App               string `json:"app"`
	Repo              string `json:"repo"`
	Branch            string `json:"branch,omitempty"`
	Dir               string `json:"dir"`
	Agent             string `json:"agent"` // claude | codex | agy
	Model             string `json:"model,omitempty"`
	RequestedAgent    string `json:"requested_agent,omitempty"`
	RequestedModel    string `json:"requested_model,omitempty"`
	OverriddenByAgent bool   `json:"overridden_by_agent,omitempty"`
	OverrideReason    string `json:"override_reason,omitempty"`
	// RequestedEffort is the reasoning effort the spawn asked for (`spawn --effort`); empty: none, the agent's default.
	RequestedEffort string `json:"requested_effort,omitempty"`
	// Effort is the effort the builder's command line carries, also on resume; empty: the agent's default.
	Effort    string `json:"effort,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// ClaudeAccount is the account a Claude builder was started on through claude-switch; empty when it uses the sign-in
	// of the configured config dir.
	ClaudeAccount      string    `json:"claude_account,omitempty"`
	CodexAccount       string    `json:"codex_account,omitempty"`
	CodexAccountReason string    `json:"codex_account_reason,omitempty"`
	BuilderKind        string    `json:"builder_kind,omitempty"`
	RexSessionID       string    `json:"rex_session_id,omitempty"`
	RexWindowID        string    `json:"rex_window_id,omitempty"`
	RexWindowLabel     string    `json:"rex_window_label,omitempty"`
	RexBlockID         string    `json:"rex_block_id,omitempty"`
	Status             RunStatus `json:"status"`
	// Stage is the builder's current human-readable stage (e.g. "Builder starting", "Running tests").
	Stage      string `json:"stage,omitempty"`
	Summary    string `json:"summary,omitempty"`
	PR         string `json:"pr,omitempty"`
	KeptReason string `json:"kept_reason,omitempty"`
	// StuckReason is why the runner last found this active builder not working; empty when it looked fine.
	StuckReason string    `json:"stuck_reason,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// IsWorking includes the legacy working spelling for the builder watchdog.
func (m RunManifest) IsWorking() bool {
	return !m.ReportPending && (m.Status == StatusActive || m.Status == StatusWorking)
}

// IsTerminal reports whether the run no longer needs resuming on reboot.
func (m RunManifest) IsTerminal() bool {
	return m.Status == StatusRelinquished || m.Status == StatusDone || m.Status == StatusStopped || m.Status == StatusReaped || m.Status == StatusFailed
}

// ManifestPath returns `<dir>/run.json`.
func ManifestPath(runDir string) string {
	return filepath.Join(runDir, ManifestName)
}

// WriteAtomic writes JSON to path via a temp file + rename with 0600 permissions.
func WriteAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Save writes the manifest atomically to `<m.Dir>/run.json`.
func Save(m RunManifest) error {
	return save(m, nil)
}

// SaveIfUnchanged prevents a slow sweep from overwriting a newer builder
// report. Compare the snapshot under the same directory lock as Save.
func SaveIfUnchanged(before, after RunManifest) error {
	return save(after, &before)
}

func save(m RunManifest, expected *RunManifest) error {
	if m.Dir == "" {
		return errors.New("run manifest dir is empty")
	}
	// A delayed watch or report must not restore runner ownership after handoff.
	if expected == nil {
		if err := os.MkdirAll(m.Dir, 0755); err != nil {
			return err
		}
	}
	return WithRunLock(m.Dir, func() error {
		return saveLocked(m, expected)
	})
}

// WithRunLock serializes observations with reports and handoffs for this run.
func WithRunLock(runDir string, fn func() error) error {
	dir, err := os.Open(runDir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

func saveLocked(m RunManifest, expected *RunManifest) error {
	old, err := Load(m.Dir)
	if expected != nil && (err != nil || old != *expected) {
		return errors.New("run changed during inspection")
	}
	if err == nil {
		if old.Status == StatusRelinquished {
			return ErrRelinquished
		}
		if old.Status == StatusReaped && m.Status == StatusRelinquished {
			return errors.New("run already reaped")
		}
	}
	if m.Version == 0 {
		m.Version = 1
	}
	now := time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	return WriteAtomic(ManifestPath(m.Dir), m)
}

// Load reads `<runDir>/run.json`.
func Load(runDir string) (RunManifest, error) {
	var m RunManifest
	raw, err := os.ReadFile(ManifestPath(runDir))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("parse %s: %w", ManifestPath(runDir), err)
	}
	return m, nil
}

// ListAll scans `<runsDir>/*/run.json`, sorted newest-updated first.
func ListAll(runsDir string) ([]RunManifest, error) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []RunManifest
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(runsDir, e.Name())
		m, err := Load(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// FindByChat locates a run manifest by chat ID under runsDir.
func FindByChat(runsDir, chatID string) (RunManifest, error) {
	direct := filepath.Join(runsDir, chatID)
	if m, err := Load(direct); err == nil {
		return m, nil
	}
	all, err := ListAll(runsDir)
	if err != nil {
		return RunManifest{}, err
	}
	for _, m := range all {
		if m.ChatID == chatID {
			return m, nil
		}
	}
	return RunManifest{}, os.ErrNotExist
}

// Location identifies where the Orchestrator must inspect files and grant push approval.
func (m RunManifest) Location() string {
	if m.Host != "" {
		return m.Host + ":" + m.RemoteDir
	}
	return m.Dir
}
