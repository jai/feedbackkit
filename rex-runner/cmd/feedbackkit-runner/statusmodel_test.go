package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// Invariant: the configured model the status falls back to for a tab is the model its launch command passes, for every
// configuration.
func TestTabAgentModelIsWhatTheTabLaunchesWith(t *testing.T) {
	for _, agent := range []string{"", "claude", "agy", " AGY "} {
		for _, model := range []string{"", "claude-opus-5-5", "claude-fable-5-2", "gemini-4-neon-medium"} {
			cfg := config.Config{
				CoordAgent: agent, CoordModel: model,
				OrchestratorAgent: agent, OrchestratorModel: model,
			}
			for _, spec := range []persistentTabSpec{mainTabSpec(cfg), orchestratorTabSpec(cfg)} {
				gotAgent, gotModel := tabAgentModel(spec)
				args := tabCommand(cfg, spec, "session-1", true)
				at := slices.Index(args, "--model")
				if at < 0 || args[at+1] != gotModel {
					t.Errorf("%s agent=%q model=%q: status says %q, launch is %v", spec.Role, agent, model, gotModel, args)
				}
				// Only a Claude tab is resumed through claude-switch.
				if isClaude := slices.Contains(args, "resume"); isClaude != (gotAgent == "claude") {
					t.Errorf("%s agent=%q: status says %q, launch is %v", spec.Role, agent, gotAgent, args)
				}
			}
		}
	}
}

func TestPushLiveStatusSendsTheConfiguredModels(t *testing.T) {
	for _, key := range []string{
		"FEEDBACK_COORD_AGENT", "FEEDBACK_COORD_MODEL", "FABLE_MODEL",
		"FEEDBACK_ORCHESTRATOR_ENABLED", "FEEDBACK_ORCHESTRATOR_AGENT", "FEEDBACK_ORCHESTRATOR_MODEL",
	} {
		t.Setenv(key, "")
	}
	for _, tc := range []struct {
		name, file                 string
		coordAgent, coordModel     string
		orchestAgent, orchestModel string
	}{
		{
			name: "both tabs",
			file: `{"coord_agent":"claude","coord_model":"claude-opus-5-5","orchestrator_enabled":true,` +
				`"orchestrator_agent":"agy","orchestrator_model":"gemini-4-neon-high"}`,
			coordAgent: "claude", coordModel: "claude-opus-5-5",
			orchestAgent: "agy", orchestModel: "gemini-4-neon-high",
		},
		{
			name:       "no orchestrator",
			file:       `{"coord_agent":"agy","coord_model":"gemini-4-neon-medium","orchestrator_model":"claude-opus-5-5"}`,
			coordAgent: "agy", coordModel: "gemini-4-neon-medium",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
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

			stubClaudeConfigDirs(t, t.TempDir())
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := config.ApplyRuntimeOverrides(config.Config{
				StateDir: dir, RunsDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "test",
			})
			rc := &rex.Client{Bin: "rex", Exec: func(context.Context, []byte, string, ...string) ([]byte, error) {
				return nil, errors.New("rex is not running")
			}}
			if err := pushLiveStatus(context.Background(), cfg, rc, "idle", "idle", true); err != nil {
				t.Fatal(err)
			}
			if got.CoordinatorAgent != tc.coordAgent || got.CoordinatorModel != tc.coordModel ||
				got.CoordinatorModelSource != "configured" {
				t.Errorf("coordinator = %q %q %q", got.CoordinatorAgent, got.CoordinatorModel, got.CoordinatorModelSource)
			}
			wantOrchestSource := ""
			if tc.orchestModel != "" {
				wantOrchestSource = "configured"
			}
			if got.OrchestratorAgent != tc.orchestAgent || got.OrchestratorModel != tc.orchestModel ||
				got.OrchestratorModelSource != wantOrchestSource {
				t.Errorf("orchestrator = %q %q %q", got.OrchestratorAgent, got.OrchestratorModel, got.OrchestratorModelSource)
			}
		})
	}
}
