package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// Only size and file identity cross the host boundary, never transcript text.
type transcriptSample struct {
	File  string
	Bytes int64
}

func (s transcriptSample) grewSince(old transcriptSample) bool {
	return s.Bytes > 0 && (s.File != old.File || s.Bytes > old.Bytes)
}

func builderTranscript(ctx context.Context, cfg config.Config, m state.RunManifest) (transcriptSample, error) {
	if m.Host == "" {
		return localBuilderTranscript(cfg, m)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := viaSSH(ctx, m.Host, "", "_builder", workerRequest{Transcript: &runIdentity{m.ChatID, m.RexBlockID}})
	var sample transcriptSample
	if err != nil || json.Unmarshal(raw, &sample) != nil || sample.Bytes < 0 {
		return sample, errors.New("builder transcript unavailable on checkout host")
	}
	return sample, nil
}

func remoteTranscript(cfg config.Config, id runIdentity) (transcriptSample, error) {
	if !runID.MatchString(id.ChatID) || id.Block == "" {
		return transcriptSample{}, errors.New("invalid transcript request")
	}
	m, err := state.Load(filepath.Join(cfg.RunsDir, id.ChatID))
	if err != nil || !m.Worker || m.Host != "" || m.ChatID != id.ChatID || m.RexBlockID != id.Block || !m.IsWorking() {
		return transcriptSample{}, errors.New("remote builder changed")
	}
	return localBuilderTranscript(cfg, m)
}

func localBuilderTranscript(cfg config.Config, m state.RunManifest) (transcriptSample, error) {
	var path string
	switch m.Agent {
	case "claude":
		if m.SessionID == "" {
			return transcriptSample{}, nil
		}
		if filepath.Base(m.SessionID) != m.SessionID {
			return transcriptSample{}, errors.New("invalid transcript session")
		}
		dirs := claudeConfigDirs()
		if cfg.BuilderConfigDir != "" {
			dirs = append(dirs, cfg.BuilderConfigDir)
		}
		path = claudeSessionTranscript(dirs, m.Dir, m.SessionID)
	case "codex":
		home := os.Getenv("CODEX_HOME")
		if m.CodexAccount != "" && m.CodexAccount != codexDefaultAccount {
			homes, err := config.LoadCodexAccounts(cfg.StateDir)
			if err != nil {
				return transcriptSample{}, err
			}
			home = homes[m.CodexAccount]
			if home == "" {
				return transcriptSample{}, errors.New("unknown builder account")
			}
		}
		if home == "" {
			dir, err := os.UserHomeDir()
			if err != nil {
				return transcriptSample{}, err
			}
			home = filepath.Join(dir, ".codex")
		}
		path = codexBuilderTranscript(home, m)
	}
	if path == "" {
		return transcriptSample{}, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return transcriptSample{}, err
	}
	return transcriptSample{File: filepath.Base(path), Bytes: info.Size()}, nil
}

// Codex chooses its session ID at launch. Match the session_meta working
// directory, not the newest transcript of an unrelated agent on this host.
func codexBuilderTranscript(home string, m state.RunManifest) string {
	if m.CreatedAt.IsZero() {
		return ""
	}
	day := m.CreatedAt.Local().Format("2006/01/02")
	dir := filepath.Join(home, "sessions", day)
	files, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for i := len(files) - 1; i >= 0; i-- {
		name := files[i].Name()
		if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") || !files[i].Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, name)
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		line, err := bufio.NewReaderSize(f, 64<<10).ReadSlice('\n')
		f.Close()
		var header struct {
			Type    string `json:"type"`
			Payload struct {
				Cwd string `json:"cwd"`
			} `json:"payload"`
		}
		if err == nil && json.Unmarshal(line, &header) == nil && header.Type == "session_meta" && filepath.Clean(header.Payload.Cwd) == filepath.Clean(m.Dir) {
			return path
		}
	}
	return ""
}
