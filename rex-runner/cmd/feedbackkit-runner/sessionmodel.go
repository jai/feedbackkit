package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// modelSource says where a reported model comes from: the session's own transcript, or the configuration that
// started it when the session cannot be read.
type modelSource string

const (
	modelSourceSession    modelSource = "session"
	modelSourceConfigured modelSource = "configured"
)

// reportedModel is the model the status names for one session, and where it was read.
type reportedModel struct {
	Model  string
	Source modelSource
}

const (
	transcriptChunkBytes = 64 << 10
	// transcriptScanLimit bounds how far back from the end a transcript is read for its newest assistant message.
	transcriptScanLimit = 8 << 20
)

// claudeProjectDirRe matches the characters Claude Code replaces with "-" when it names a working folder's
// transcript directory.
var claudeProjectDirRe = regexp.MustCompile(`[^a-zA-Z0-9]`)

// claudeConfigDirs lists the Claude config dirs (`~/.claude`, `~/.claude-<account>`) whose transcripts are searched.
// A variable so tests can point it at a temporary folder.
var claudeConfigDirs = func() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	dirs, _ := filepath.Glob(filepath.Join(home, ".claude*"))
	return dirs
}

// claudeSessionTranscript returns the transcript of a Claude session that runs in dir, or "" when none exists. When
// more than one config dir holds it (a session resumed on another account), the most recently written one wins.
func claudeSessionTranscript(configDirs []string, dir, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	name := sessionID + ".jsonl"
	best, bestTime := newestFile(claudeProjectFiles(configDirs, dir, name))
	if best != "" {
		return best
	}
	for _, cd := range configDirs {
		hits, _ := filepath.Glob(filepath.Join(cd, "projects", "*", name))
		if p, t := newestFile(hits); p != "" && t.After(bestTime) {
			best, bestTime = p, t
		}
	}
	return best
}

// claudeProjectFiles lists name in the transcript directory of the working folder dir, under every config dir.
func claudeProjectFiles(configDirs []string, dir, name string) []string {
	if dir == "" {
		return nil
	}
	encoded := claudeProjectDirRe.ReplaceAllString(filepath.Clean(dir), "-")
	var paths []string
	for _, cd := range configDirs {
		paths = append(paths, filepath.Join(cd, "projects", encoded, name))
	}
	return paths
}

// newestFolderTranscript returns the most recently written transcript of any Claude session started in dir, or "".
func newestFolderTranscript(configDirs []string, dir string) string {
	var paths []string
	for _, pattern := range claudeProjectFiles(configDirs, dir, "*.jsonl") {
		hits, _ := filepath.Glob(pattern)
		paths = append(paths, hits...)
	}
	best, _ := newestFile(paths)
	return best
}

func newestFile(paths []string) (string, time.Time) {
	var best string
	var bestTime time.Time
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best, bestTime = p, info.ModTime()
		}
	}
	return best, bestTime
}

// transcriptModelCache keeps the model read from each transcript with the size and time it had, so a status push
// rereads only transcripts that changed since the last one.
var transcriptModelCache = struct {
	sync.Mutex
	entries map[string]transcriptModelEntry
}{entries: map[string]transcriptModelEntry{}}

type transcriptModelEntry struct {
	size    int64
	modTime time.Time
	model   string
}

// transcriptModel returns the model of the newest assistant message in a Claude transcript, or "" when it has none
// within transcriptScanLimit of its end or cannot be read.
func transcriptModel(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	transcriptModelCache.Lock()
	cached, ok := transcriptModelCache.entries[path]
	transcriptModelCache.Unlock()
	if ok && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		return cached.model
	}
	model := newestAssistantModel(f, info.Size())
	transcriptModelCache.Lock()
	transcriptModelCache.entries[path] = transcriptModelEntry{size: info.Size(), modTime: info.ModTime(), model: model}
	transcriptModelCache.Unlock()
	return model
}

// newestAssistantModel reads a JSONL transcript backwards in chunks and returns the model of its last assistant
// message. A message the client wrote itself (model "<synthetic>") and a subagent's message are not the session's
// model and are skipped.
func newestAssistantModel(r io.ReaderAt, size int64) string {
	var partial []byte
	for end := size; end > 0 && size-end < transcriptScanLimit; {
		start := max(0, end-transcriptChunkBytes)
		buf := make([]byte, end-start, int(end-start)+len(partial))
		if _, err := r.ReadAt(buf, start); err != nil && err != io.EOF {
			return ""
		}
		data := append(buf, partial...)
		complete := data
		partial = nil
		if start > 0 {
			cut := bytes.IndexByte(data, '\n')
			if cut < 0 {
				partial = data
				end = start
				continue
			}
			partial, complete = data[:cut], data[cut+1:]
		}
		lines := bytes.Split(complete, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			if model := assistantLineModel(lines[i]); model != "" {
				return model
			}
		}
		end = start
	}
	return ""
}

func assistantLineModel(line []byte) string {
	if !bytes.Contains(line, []byte(`"assistant"`)) {
		return ""
	}
	var entry struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		Message     struct {
			Model string `json:"model"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &entry); err != nil || entry.Type != "assistant" || entry.IsSidechain {
		return ""
	}
	model := strings.TrimSpace(entry.Message.Model)
	if strings.HasPrefix(model, "<") {
		return ""
	}
	return model
}

// sessionReportedModel is the model a builder's session runs: for a Claude session, the model of the newest assistant
// message in its transcript; otherwise, or when that cannot be read, the configured model marked as such.
func sessionReportedModel(configDirs []string, agent, dir, sessionID, configured string) reportedModel {
	transcript := ""
	if isClaudeAgent(agent) {
		transcript = claudeSessionTranscript(configDirs, dir, sessionID)
	}
	return transcriptReportedModel(transcript, configured)
}

// tabReportedModel is the model a persistent tab's session runs. A tab's folder is its own, and the tab can be resumed
// by hand under another session than the one pinned in `<dir>/.session-id`, so the session that wrote last in the
// folder is the one running; the pinned session is the fallback when the folder has no transcript of its own.
func tabReportedModel(configDirs []string, spec persistentTabSpec) (agent string, model reportedModel) {
	agent, configured := tabAgentModel(spec)
	transcript := ""
	if isClaudeAgent(agent) {
		transcript = newestFolderTranscript(configDirs, spec.Dir)
		if transcript == "" {
			transcript = claudeSessionTranscript(configDirs, spec.Dir, pinnedTabSessionID(spec.Dir))
		}
	}
	return agent, transcriptReportedModel(transcript, configured)
}

func isClaudeAgent(agent string) bool {
	return strings.EqualFold(strings.TrimSpace(agent), "claude")
}

func transcriptReportedModel(transcript, configured string) reportedModel {
	if transcript != "" {
		if model := transcriptModel(transcript); model != "" {
			return reportedModel{Model: model, Source: modelSourceSession}
		}
	}
	return reportedModel{Model: strings.TrimSpace(configured), Source: modelSourceConfigured}
}

// pinnedTabSessionID reads the session id a persistent tab resumes from `<dir>/.session-id`, without creating one.
func pinnedTabSessionID(dir string) string {
	if dir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".session-id"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
