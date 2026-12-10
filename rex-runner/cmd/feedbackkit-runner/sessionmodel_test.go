package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func stubClaudeConfigDirs(t *testing.T, dirs ...string) {
	t.Helper()
	orig := claudeConfigDirs
	claudeConfigDirs = func() []string { return dirs }
	t.Cleanup(func() { claudeConfigDirs = orig })
}

func assistantLine(model string) string {
	return fmt.Sprintf(`{"type":"assistant","isSidechain":false,"message":{"model":%q,"role":"assistant"}}`, model)
}

func userLine(text string) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":%q}}`, text)
}

// writeTranscript writes lines as a session's transcript where Claude Code keeps it for a session started in dir.
func writeTranscript(t *testing.T, configDir, dir, sessionID string, lines ...string) string {
	t.Helper()
	encoded := strings.NewReplacer("/", "-", "_", "-", ".", "-").Replace(dir)
	path := filepath.Join(configDir, "projects", encoded, sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSessionReportedModelReadsTheTranscript(t *testing.T) {
	configDir := t.TempDir()
	workDir := filepath.Join(t.TempDir(), "run_1.builder")
	writeTranscript(t, configDir, workDir, "session-1",
		userLine("hello"), assistantLine("claude-fable-5-2"), userLine("thanks"))

	got := sessionReportedModel([]string{configDir}, "claude", workDir, "session-1", "claude-opus-5-5")
	if want := (reportedModel{Model: "claude-fable-5-2", Source: modelSourceSession}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestSessionReportedModelFallsBackToTheConfiguredModel(t *testing.T) {
	configDir := t.TempDir()
	workDir := t.TempDir()
	writeTranscript(t, configDir, workDir, "session-1", assistantLine("claude-fable-5-2"))
	configured := reportedModel{Model: "claude-opus-5-5", Source: modelSourceConfigured}

	for _, tc := range []struct {
		name, agent, sessionID string
		configDirs             []string
	}{
		{name: "no session id", agent: "claude", configDirs: []string{configDir}},
		{name: "no transcript", agent: "claude", sessionID: "session-2", configDirs: []string{configDir}},
		{name: "no config dir", agent: "claude", sessionID: "session-1"},
		{name: "not a Claude session", agent: "agy", sessionID: "session-1", configDirs: []string{configDir}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sessionReportedModel(tc.configDirs, tc.agent, workDir, tc.sessionID, " claude-opus-5-5 ")
			if got != configured {
				t.Errorf("got %+v, want %+v", got, configured)
			}
		})
	}
}

func TestSessionReportedModelWithoutAModelInTheTranscript(t *testing.T) {
	for name, lines := range map[string][]string{
		"empty":             {""},
		"only user lines":   {userLine("hello"), userLine("assistant")},
		"client message":    {assistantLine("<synthetic>")},
		"no model field":    {`{"type":"assistant","message":{"role":"assistant"}}`},
		"subagent only":     {`{"type":"assistant","isSidechain":true,"message":{"model":"claude-haiku-5-5"}}`},
		"truncated last":    {`{"type":"assistant","message":{"model":"claude-fable`},
		"assistant as text": {userLine(`"type":"assistant","message":{"model":"claude-fable-5-2"}`)},
	} {
		t.Run(name, func(t *testing.T) {
			configDir := t.TempDir()
			workDir := t.TempDir()
			writeTranscript(t, configDir, workDir, "session-1", lines...)
			got := sessionReportedModel([]string{configDir}, "claude", workDir, "session-1", "claude-opus-5-5")
			if want := (reportedModel{Model: "claude-opus-5-5", Source: modelSourceConfigured}); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestSessionReportedModelFollowsAModelChangeMidSession(t *testing.T) {
	configDir := t.TempDir()
	workDir := t.TempDir()
	path := writeTranscript(t, configDir, workDir, "session-1",
		userLine("start"), assistantLine("claude-opus-5-5"), userLine("/model"), assistantLine("claude-fable-5-2"),
		`{"type":"assistant","isSidechain":true,"message":{"model":"claude-haiku-5-5"}}`,
		assistantLine("<synthetic>"), userLine("go on"))

	read := func() reportedModel {
		return sessionReportedModel([]string{configDir}, "claude", workDir, "session-1", "claude-opus-5-5")
	}
	if got := read(); got.Model != "claude-fable-5-2" || got.Source != modelSourceSession {
		t.Fatalf("got %+v, want the newest main-thread model", got)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(assistantLine("claude-sonnet-5-5") + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Model != "claude-sonnet-5-5" {
		t.Errorf("after another change got %+v, want claude-sonnet-5-5", got)
	}
}

// Invariant: for any transcript, the model read is the one on the last main-thread assistant line, however the lines
// fall across the chunks the file is read in.
func TestNewestAssistantModelIsTheLastAssistantLine(t *testing.T) {
	models := []string{"claude-opus-5-5", "claude-fable-5-2", "claude-sonnet-5-5"}
	rng := rand.New(rand.NewPCG(1, 2))
	for trial := range 300 {
		var buf bytes.Buffer
		want := ""
		for range rng.IntN(12) {
			switch rng.IntN(4) {
			case 0:
				model := models[rng.IntN(len(models))]
				buf.WriteString(assistantLine(model))
				want = model
			case 1:
				buf.WriteString(`{"type":"assistant","isSidechain":true,"message":{"model":"claude-haiku-5-5"}}`)
			case 2:
				buf.WriteString(userLine(strings.Repeat("x", rng.IntN(3*transcriptChunkBytes))))
			default:
				buf.WriteString(userLine("short"))
			}
			buf.WriteByte('\n')
		}
		data := buf.Bytes()
		if got := newestAssistantModel(bytes.NewReader(data), int64(len(data))); got != want {
			t.Fatalf("trial %d (%d bytes): got %q, want %q", trial, len(data), got, want)
		}
	}
}

// Exhaustive over where a chunk boundary falls: before, inside and after the assistant line.
func TestNewestAssistantModelAcrossEveryChunkBoundary(t *testing.T) {
	line := assistantLine("claude-fable-5-2")
	base := len(userLine("")) + 1
	for after := transcriptChunkBytes - base - len(line) - 2; after <= transcriptChunkBytes-base+2; after++ {
		data := []byte(userLine("earlier") + "\n" + line + "\n" + userLine(strings.Repeat("x", after)) + "\n")
		if got := newestAssistantModel(bytes.NewReader(data), int64(len(data))); got != "claude-fable-5-2" {
			t.Fatalf("padding %d: got %q", after, got)
		}
	}
}

func TestNewestAssistantModelStopsAtTheScanLimit(t *testing.T) {
	data := []byte(assistantLine("claude-opus-5-5") + "\n" + userLine(strings.Repeat("x", transcriptScanLimit)) + "\n")
	if got := newestAssistantModel(bytes.NewReader(data), int64(len(data))); got != "" {
		t.Errorf("got %q, want nothing past the scan limit", got)
	}
}

func TestClaudeSessionTranscriptPrefersTheNewestCopy(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	workDir := t.TempDir()
	older := writeTranscript(t, first, workDir, "session-1", assistantLine("claude-opus-5-5"))
	newer := writeTranscript(t, second, workDir, "session-1", assistantLine("claude-fable-5-2"))
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(older, past, past); err != nil {
		t.Fatal(err)
	}
	if got := claudeSessionTranscript([]string{first, second}, workDir, "session-1"); got != newer {
		t.Errorf("got %q, want %q", got, newer)
	}

	// A session whose folder name Claude Code shortened is still found by its id.
	moved := filepath.Join(first, "projects", "shortened-name", "session-2.jsonl")
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moved, []byte(assistantLine("claude-fable-5-2")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := claudeSessionTranscript([]string{first, second}, workDir, "session-2"); got != moved {
		t.Errorf("got %q, want %q", got, moved)
	}
}

// The status push names the model each session runs: the coordinator's from its transcript, the orchestrator's
// configured model when it has none, and each builder's from its own transcript.
func TestPushLiveStatusSendsTheModelEachSessionRuns(t *testing.T) {
	for _, key := range []string{
		"FEEDBACK_COORD_AGENT", "FEEDBACK_COORD_MODEL", "FABLE_MODEL",
		"FEEDBACK_ORCHESTRATOR_ENABLED", "FEEDBACK_ORCHESTRATOR_AGENT", "FEEDBACK_ORCHESTRATOR_MODEL",
	} {
		t.Setenv(key, "")
	}
	configDir := t.TempDir()
	stubClaudeConfigDirs(t, configDir)

	coordDir, orchDir, runsDir := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(coordDir, ".session-id"), []byte("coord-session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orchDir, ".session-id"), []byte("orch-session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, configDir, coordDir, "coord-session", assistantLine("claude-fable-5-2"))

	builderDir := filepath.Join(runsDir, "fb_one")
	if err := state.Save(state.RunManifest{
		Version: 1, ChatID: "fb_one", App: "demo", Dir: builderDir, Agent: "claude",
		Model: "claude-opus-5-5", SessionID: "builder-session", Status: state.StatusActive,
	}); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, configDir, builderDir, "builder-session", assistantLine("claude-sonnet-5-5"))

	var got worker.RexStatusPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/rex-status" {
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode status: %v", err)
			}
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	cfg := config.Config{
		StateDir: t.TempDir(), RunsDir: runsDir, WorkerURL: srv.URL, RunnerToken: "test",
		CoordAgent: "claude", CoordModel: "claude-opus-5-5", CoordDir: coordDir,
		OrchestratorEnabled: true, OrchestratorAgent: "claude", OrchestratorModel: "claude-opus-5-5",
		OrchestratorDir: orchDir,
	}
	rc := &rex.Client{Bin: "rex", Exec: func(context.Context, []byte, string, ...string) ([]byte, error) {
		return nil, errors.New("rex is not running")
	}}
	if err := pushLiveStatus(context.Background(), cfg, rc, "idle", "idle", true); err != nil {
		t.Fatal(err)
	}

	if got.CoordinatorModel != "claude-fable-5-2" || got.CoordinatorModelSource != "session" {
		t.Errorf("coordinator = %q (%s), want claude-fable-5-2 (session)", got.CoordinatorModel, got.CoordinatorModelSource)
	}
	if got.OrchestratorModel != "claude-opus-5-5" || got.OrchestratorModelSource != "configured" {
		t.Errorf("orchestrator = %q (%s), want claude-opus-5-5 (configured)", got.OrchestratorModel,
			got.OrchestratorModelSource)
	}
	if len(got.Runs) != 1 || got.Runs[0].Model != "claude-sonnet-5-5" || got.Runs[0].ModelSource != "session" {
		t.Errorf("runs = %+v, want the builder's claude-sonnet-5-5 (session)", got.Runs)
	}
}

// A tab resumed by hand under another session than the pinned one reports the session that wrote last in its folder.
func TestTabReportedModelFollowsTheSessionThatRunsInTheTab(t *testing.T) {
	configDir := t.TempDir()
	tabDir := t.TempDir()
	spec := persistentTabSpec{Role: "orchestrator", Agent: "claude", Model: "claude-opus-5-5", Dir: tabDir}
	if err := os.WriteFile(filepath.Join(tabDir, ".session-id"), []byte("pinned-session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() reportedModel {
		_, got := tabReportedModel([]string{configDir}, spec)
		return got
	}

	if got := read(); got != (reportedModel{Model: "claude-opus-5-5", Source: modelSourceConfigured}) {
		t.Errorf("without a transcript got %+v", got)
	}

	pinned := writeTranscript(t, configDir, tabDir, "pinned-session", assistantLine("claude-opus-5-5"))
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(pinned, past, past); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, configDir, tabDir, "resumed-by-hand", assistantLine("claude-fable-5-2"))
	if got := read(); got != (reportedModel{Model: "claude-fable-5-2", Source: modelSourceSession}) {
		t.Errorf("with a newer session in the folder got %+v", got)
	}

	spec.Agent = "agy"
	if got := read(); got.Source != modelSourceConfigured {
		t.Errorf("an Antigravity tab got %+v, want its configured model", got)
	}
}
