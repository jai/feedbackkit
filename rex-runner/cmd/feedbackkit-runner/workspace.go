package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// A private adapter returns the live thread list and adds a canonical item to a workspace.
// The thread service can assign different runtime names to the same kind of builder.
type workspaceConfig struct {
	Host    string            `json:"host"`
	Apps    map[string]string `json:"apps"`
	Command []string          `json:"command"`
}

func workspaceSettings(dir string) workspaceConfig {
	var file struct {
		Filing workspaceConfig `json:"workspace_filing"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &file)
	}
	return file.Filing
}

type workspaceThread struct {
	Host, ID, Cwd string
	Started       time.Time `json:"started_at"`
}

func threadItem(host, dir, agent string, created time.Time, threads []workspaceThread) (string, error) {
	var match string
	for _, t := range threads {
		runtime, id, ok := strings.Cut(t.ID, ":")
		if !ok || !sessionUUID.MatchString(id) || t.Host != host || filepath.Clean(t.Cwd) != filepath.Clean(dir) ||
			t.Started.Before(created.Add(-5*time.Second)) || t.Started.After(created.Add(10*time.Minute)) {
			continue
		}
		switch strings.TrimPrefix(runtime, "rex-") {
		case "codex":
			if agent != "codex" {
				continue
			}
		case "claude", "claude-code":
			if agent != "claude" {
				continue
			}
		case "agy", "antigravity":
			if agent != "agy" {
				continue
			}
		default:
			continue
		}
		key := "thread:" + host + "/" + t.ID
		if match != "" && match != key {
			return "", errors.New("multiple matching builder threads")
		}
		match = key
	}
	if match == "" {
		return "", errors.New("builder thread not registered yet")
	}
	return match, nil
}

// The thread list goes back 12 hours, and a builder's thread starts with its run, so a filing older than that never finds
// one. A filing from 15 December 2026 asked for the whole list every 30 seconds for 15 days.
const filingGivesUpAfter = 12 * time.Hour

type filing struct {
	Dir, Block, Host, BuilderDir string
}

func pendingDir(cfg config.Config) string { return filepath.Join(cfg.StateDir, "pending-workspaces") }

func queueFiling(cfg config.Config, m state.RunManifest, host, dir string, logf func(string, ...any)) string {
	w := workspaceSettings(cfg.StateDir)
	if w.Apps[m.App] == "" {
		return ""
	}
	if host == "" {
		host = w.Host
	}
	path := filepath.Join(pendingDir(cfg), filepath.Base(m.Dir)+".json")
	if err := state.WriteAtomic(path, filing{m.Dir, m.RexBlockID, host, dir}); err != nil {
		logf("queue workspace filing: %v", err)
		return ""
	}
	return path
}

func fileBuilder(ctx context.Context, cfg config.Config, path string) error {
	if path == "" {
		return nil
	}
	return state.WithChatLock(cfg.StateDir, "filing-"+filepath.Base(path), func() error {
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var f filing
		if err := json.Unmarshal(raw, &f); err != nil {
			return err
		}
		m, err := state.Load(f.Dir)
		if err != nil {
			return err
		}
		if m.RexBlockID != f.Block || m.Status == state.StatusRelinquished || m.Status == state.StatusReaped {
			return os.Remove(path)
		}
		if time.Since(m.CreatedAt) > filingGivesUpAfter {
			log.Printf("workspace filing %s: gave up, no builder thread was found in %s", filepath.Base(path), filingGivesUpAfter)
			return os.Remove(path)
		}
		w := workspaceSettings(cfg.StateDir)
		workspace := w.Apps[m.App]
		if workspace == "" || !addressHost.MatchString(f.Host) || len(w.Command) == 0 {
			return errors.New("incomplete workspace filing configuration")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		invoke := func(args ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, w.Command[0], append(w.Command[1:], args...)...)
			cmd.WaitDelay = 2 * time.Second
			return cmd
		}
		out, err := invoke("list", f.Host).Output()
		if err != nil {
			return fmt.Errorf("thread lookup: %w", err)
		}
		var threads []workspaceThread
		if err := json.Unmarshal(out, &threads); err != nil {
			return err
		}
		item, err := threadItem(f.Host, f.BuilderDir, m.Agent, m.CreatedAt, threads)
		if err != nil {
			return err
		}
		current, err := state.Load(f.Dir)
		if err != nil {
			return err
		}
		if current.Status == state.StatusRelinquished || current.RexBlockID != f.Block {
			return os.Remove(path)
		}
		payload, _ := json.Marshal(map[string]string{"method": "add", "workspace": workspace, "item": item})
		cmd := invoke("add")
		cmd.Stdin = bytes.NewReader(payload)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("add workspace member: %w", err)
		}
		log.Printf("filed %s in %s", item, workspace)
		return os.Remove(path)
	})
}

func retryFilings(ctx context.Context, cfg config.Config) {
	entries, err := os.ReadDir(pendingDir(cfg))
	if err != nil && !os.IsNotExist(err) {
		log.Printf("workspace queue: %v", err)
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := fileBuilder(ctx, cfg, filepath.Join(pendingDir(cfg), entry.Name())); err != nil {
			log.Printf("workspace filing %s: %v", entry.Name(), err)
		}
	}
}
