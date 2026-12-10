package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	claudeTrustKey     = "hasTrustDialogAccepted"
	claudeLockAttempts = 40
	claudeLockWait     = 50 * time.Millisecond
)

// claudeStatePath is the file where a Claude account keeps per-project state: `.claude.json` in configDir, or in the
// home folder for the default account.
func claudeStatePath(configDir string) (string, error) {
	if dir := strings.TrimSpace(configDir); dir != "" {
		return filepath.Join(dir, ".claude.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude.json"), nil
}

// ensureClaudeTrustedDir marks dir as trusted for the Claude account in configDir, so that a builder started in dir or
// below it does not stop at the folder trust prompt. It writes only when dir is not trusted yet, under the lock Claude
// Code itself takes, and leaves every other field as it was.
func ensureClaudeTrustedDir(configDir, dir string) error {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("trusted folder %q is not absolute", dir)
	}
	path, err := claudeStatePath(configDir)
	if err != nil {
		return err
	}
	if _, trusted, err := readClaudeTrust(path, dir); err != nil || trusted {
		return err
	}
	unlock, err := lockClaudeState(path)
	if err != nil {
		return err
	}
	defer unlock()
	updated, trusted, err := readClaudeTrust(path, dir)
	if err != nil || trusted {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".claude-trust-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(updated); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// readClaudeTrust reports whether dir is trusted in the state file, and the file's content with dir trusted. A missing
// file is an error: the account was never set up, and creating its state here would hide that.
func readClaudeTrust(path, dir string) (updated []byte, trusted bool, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", path, err)
	}
	projects := map[string]json.RawMessage{}
	if section, ok := doc["projects"]; ok {
		if err := json.Unmarshal(section, &projects); err != nil {
			return nil, false, fmt.Errorf("parse projects in %s: %w", path, err)
		}
	}
	project := map[string]json.RawMessage{}
	if entry, ok := projects[dir]; ok {
		if err := json.Unmarshal(entry, &project); err != nil {
			return nil, false, fmt.Errorf("parse project %s in %s: %w", dir, path, err)
		}
	}
	if string(project[claudeTrustKey]) == "true" {
		return nil, true, nil
	}
	if project == nil {
		project = map[string]json.RawMessage{}
	}
	project[claudeTrustKey] = json.RawMessage("true")
	if projects == nil {
		projects = map[string]json.RawMessage{}
	}
	if projects[dir], err = json.Marshal(project); err != nil {
		return nil, false, err
	}
	if doc["projects"], err = json.Marshal(projects); err != nil {
		return nil, false, err
	}
	updated, err = json.MarshalIndent(doc, "", "  ")
	return updated, false, err
}

// lockClaudeState takes the lock folder Claude Code holds while it writes its state file.
func lockClaudeState(path string) (unlock func(), err error) {
	lock := path + ".lock"
	for range claudeLockAttempts {
		err = os.Mkdir(lock, 0o700)
		if err == nil {
			return func() { _ = os.Remove(lock) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		time.Sleep(claudeLockWait)
	}
	return nil, fmt.Errorf("%s is busy", lock)
}
