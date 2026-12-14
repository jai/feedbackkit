package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Claude Code shows first-run screens (theme picker, security notes, the bypass-permissions warning) when an account's
// onboarding is not recorded as done for the installed version, and an unattended builder then waits there for good.
// The keys below are the ones Claude Code itself writes when a person finishes those screens: onboarding in the
// account's `.claude.json`, the theme and the bypass-mode acceptance in its `settings.json`.
const (
	claudeOnboardedKey   = "hasCompletedOnboarding"
	claudeOnboardVerKey  = "lastOnboardingVersion"
	claudeThemeKey       = "theme"
	claudeBypassOKKey    = "skipDangerousModePermissionPrompt"
	claudeDefaultTheme   = "dark"
	claudePreseedBackup  = ".feedbackkit-preseed.bak"
	claudeVersionTimeout = 5 * time.Second
)

var claudeVersionRe = regexp.MustCompile(`^\s*v?([0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?)`)

// installedClaudeVersion is the version `claude --version` prints, or "" when it cannot be read. A variable so tests can
// stub it.
var installedClaudeVersion = func(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, claudeVersionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "claude", "--version").Output()
	if err != nil {
		return ""
	}
	return parseClaudeVersion(string(out))
}

func parseClaudeVersion(out string) string {
	if m := claudeVersionRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// claudeSettingsPath is the account's settings file: `settings.json` in configDir, or in `~/.claude` for the default
// account.
func claudeSettingsPath(configDir string) (string, error) {
	if dir := strings.TrimSpace(configDir); dir != "" {
		return filepath.Join(dir, "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

// preseedClaudeOnboarding records Claude Code's first-run screens as done for the account in configDir, so a builder
// launched on it starts working instead of waiting at them: onboarding complete for version (the recorded version only
// moves forward, and is left as it is when version is ""), a theme (an existing one is kept, else "dark") and
// bypass-permissions mode accepted. It only adds or changes
// those keys, writes nothing when they are already set, keeps a one-time backup of each file before its first change,
// and refuses a file it cannot parse. A missing `.claude.json` is an error, as for folder trust: the account was never
// signed in.
func preseedClaudeOnboarding(configDir, version string) error {
	statePath, err := claudeStatePath(configDir)
	if err != nil {
		return err
	}
	settingsPath, err := claudeSettingsPath(configDir)
	if err != nil {
		return err
	}
	stateTheme := ""
	err = mergeClaudeJSON(statePath, false, true, func(doc map[string]json.RawMessage) bool {
		_ = json.Unmarshal(doc[claudeThemeKey], &stateTheme)
		changed := setJSONKey(doc, claudeOnboardedKey, true)
		var recorded string
		_ = json.Unmarshal(doc[claudeOnboardVerKey], &recorded)
		if version != "" && newerClaudeVersion(version, recorded) {
			changed = setJSONKey(doc, claudeOnboardVerKey, version) || changed
		}
		return changed
	})
	if err != nil {
		return err
	}
	return mergeClaudeJSON(settingsPath, true, false, func(doc map[string]json.RawMessage) bool {
		changed := false
		// A theme of another shape than a string is a person's choice too, and is kept.
		var theme string
		if cur, ok := doc[claudeThemeKey]; !ok || (json.Unmarshal(cur, &theme) == nil && strings.TrimSpace(theme) == "") {
			theme = stateTheme
			if strings.TrimSpace(theme) == "" {
				theme = claudeDefaultTheme
			}
			changed = setJSONKey(doc, claudeThemeKey, theme)
		}
		return setJSONKey(doc, claudeBypassOKKey, true) || changed
	})
}

// newerClaudeVersion reports whether version is later than recorded, comparing major.minor.patch; a recorded value
// that is not a version counts as older.
func newerClaudeVersion(version, recorded string) bool {
	parse := func(v string) []int {
		m := regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)`).FindStringSubmatch(strings.TrimSpace(v))
		if m == nil {
			return nil
		}
		out := make([]int, 3)
		for i := range out {
			out[i], _ = strconv.Atoi(m[i+1])
		}
		return out
	}
	a, b := parse(version), parse(recorded)
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// setJSONKey sets doc[key] to value and reports whether that changed it.
func setJSONKey(doc map[string]json.RawMessage, key string, value any) bool {
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	if cur, ok := doc[key]; ok {
		var compact bytes.Buffer
		if json.Compact(&compact, cur) == nil && bytes.Equal(compact.Bytes(), raw) {
			return false
		}
	}
	doc[key] = raw
	return true
}

// mergeClaudeJSON applies set to the JSON object in path and writes it back atomically (temp file and rename) when set
// changed it, keeping every other key. A missing file is created only when create is set; a file that is not a JSON
// object is an error and is left as it is. lock takes the lock Claude Code holds while it writes `.claude.json`. Before
// the first change it copies the file to path+claudePreseedBackup, once. A path that is a symbolic link is written
// through to the file it points at, so the link stays. Keys are written sorted and indented, without HTML escaping.
func mergeClaudeJSON(path string, create, lock bool, set func(map[string]json.RawMessage) bool) error {
	read := func() (map[string]json.RawMessage, []byte, os.FileMode, error) {
		raw, err := os.ReadFile(path)
		mode := os.FileMode(0o600)
		if errors.Is(err, os.ErrNotExist) && create {
			return map[string]json.RawMessage{}, nil, mode, nil
		}
		if err != nil {
			return nil, nil, 0, err
		}
		if info, statErr := os.Stat(path); statErr == nil {
			mode = info.Mode().Perm()
		}
		doc := map[string]json.RawMessage{}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, nil, 0, fmt.Errorf("parse %s: %w", path, err)
		}
		if doc == nil { // the file holds `null`
			return nil, nil, 0, fmt.Errorf("parse %s: not a JSON object", path)
		}
		return doc, raw, mode, nil
	}
	doc, _, _, err := read()
	if err != nil || !set(doc) {
		return err
	}
	if lock {
		unlock, err := lockClaudeState(path)
		if err != nil {
			return err
		}
		defer unlock()
	}
	// Read again under the lock: Claude Code may have written since.
	doc, original, mode, err := read()
	if err != nil || !set(doc) {
		return err
	}
	if original != nil {
		if err := writeOnce(path+claudePreseedBackup, original); err != nil {
			return fmt.Errorf("back up %s: %w", path, err)
		}
	}
	var updated bytes.Buffer
	enc := json.NewEncoder(&updated)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".claude-preseed-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(updated.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// writeOnce writes data to path unless path already exists.
func writeOnce(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Stall names for a builder stopped at a Claude Code screen, as its stuck reason gives them to the orchestrator.
const (
	claudeFirstRunStall     = "claude_first_run"
	claudeAnnouncementStall = "claude_announcement"
	claudePluginPromptStall = "claude_plugin_prompt"
)

// claudeFirstRunScreens are the Claude Code (2.1.x) screens that stop an unattended builder until someone answers:
// first-run setup, announcements of a changed default, and plugin install prompts. Each comes with the phrases that
// identify it on a captured pane; every phrase must be present.
var claudeFirstRunScreens = []struct {
	stall, name string
	// dialog screens appear mid-session too, so they count only with a dialog footer and only inside the dialog box.
	dialog  bool
	phrases []string
}{
	{claudeFirstRunStall, "theme picker", false, []string{"choose the text style"}},
	{claudeFirstRunStall, "security notes", false, []string{"security notes:", "claude can make mistakes"}},
	{claudeFirstRunStall, "bypass permissions warning", false, []string{"bypass permissions mode", "yes, i accept"}},
	{claudeFirstRunStall, "terminal setup", false, []string{"use claude code's terminal setup?"}},
	{claudeAnnouncementStall, "changed-default announcement", true, []string{"now defaults to", "enter to confirm"}},
	{claudePluginPromptStall, "lsp plugin install prompt", true, []string{"install this lsp plugin?"}},
}

// claudeFirstRunScreenLines is how much of the bottom of a pane is read: a first-run screen fills it, while the same
// words higher up are conversation text.
const claudeFirstRunScreenLines = 25

// claudeFirstRunScreen names the Claude Code screen a builder pane is stopped at and its stall, or "" for both. inDialog
// says the pane shows a dialog footer; without one, only the first-run screens are looked for.
func claudeFirstRunScreen(screen string, inDialog bool) (stall, name string) {
	var tail []string
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0 && len(tail) < claudeFirstRunScreenLines; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			tail = append([]string{line}, tail...)
		}
	}
	// The dialog box is what is below its top rule; conversation text above it does not count for a dialog screen.
	box := tail
	for i := len(tail) - 1; i >= 0; i-- {
		if strings.Contains(tail[i], "────") {
			box = tail[i+1:]
			break
		}
	}
	normalize := func(ls []string) string {
		return strings.NewReplacer("\u2019", "'", "\u2018", "'").Replace(strings.ToLower(strings.Join(ls, "\n")))
	}
	whole, dialog := normalize(tail), normalize(box)
	for _, s := range claudeFirstRunScreens {
		text := whole
		if s.dialog {
			if !inDialog {
				continue
			}
			text = dialog
		}
		all := true
		for _, p := range s.phrases {
			if !strings.Contains(text, p) {
				all = false
				break
			}
		}
		if all {
			return s.stall, s.name
		}
	}
	return "", ""
}
