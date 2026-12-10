package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/eval"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func TestCmdEvalRecordPostsAutoPopulatedTypedPayload(t *testing.T) {
	var (
		gotPath   string
		gotAuth   string
		gotRecord eval.BuilderRunEval
		hits      int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotRecord); err != nil {
			t.Errorf("decode posted eval: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	root := t.TempDir()
	runsDir := filepath.Join(root, "runs")
	stateDir := filepath.Join(root, "state")

	runDir := filepath.Join(runsDir, "fb_0123456789abcdef_v1")
	if err := state.Save(state.RunManifest{
		ChatID:            "fb_0123456789abcdef_v1",
		App:               "notes",
		Repo:              "acme/notes",
		Dir:               runDir,
		Agent:             "claude",
		Model:             "claude-opus-4-6",
		RequestedAgent:    "claude",
		RequestedModel:    "claude-sonnet-4-6",
		OverriddenByAgent: true,
		OverrideReason:    "Multi-layer schema and UI work",
		Status:            state.StatusDone,
		PR:                "acme/notes@1234567",
		CreatedAt:         time.Now().UTC().Add(-10 * time.Minute),
	}); err != nil {
		t.Fatalf("save manifest: %v", err)
	}

	cfg := config.Config{
		RunsDir:     runsDir,
		StateDir:    stateDir,
		WorkerURL:   srv.URL,
		RunnerToken: "secret-runner-token",
	}

	err := cmdEvalRecord(context.Background(), cfg, []string{
		"--run", "fb_0123456789abcdef_v1",
		"--outcome", "shipped",
		"--first-pass-ci=false",
		"--bounces", "1",
		"--ci-failure", "test-unit-kit|unit|unit|1|Missed edge case",
		"--fuckup", "missed_spec|medium|Initial pass skipped dark mode border",
		"--code-quality", "5",
		"--spec-fit", "4",
		"--proof-quality", "5",
		"--notes", "Clean recovery on bounce 1",
	})
	if err != nil {
		t.Fatalf("cmdEvalRecord failed: %v", err)
	}
	if hits != 1 || gotPath != "/evals" || gotAuth != "Bearer secret-runner-token" {
		t.Fatalf("unexpected request hits=%d path=%q auth=%q", hits, gotPath, gotAuth)
	}
	if gotRecord.ChatID != "fb_0123456789abcdef" || gotRecord.RunID != "fb_0123456789abcdef_v1" {
		t.Fatalf("unexpected IDs: chat=%q run=%q", gotRecord.ChatID, gotRecord.RunID)
	}
	if gotRecord.ActualAgent != "claude" || gotRecord.ActualModel != "claude-opus-4-6" {
		t.Fatalf("unexpected actual model: %s/%s", gotRecord.ActualAgent, gotRecord.ActualModel)
	}
	if !gotRecord.OverriddenByAgent || gotRecord.OverrideReason == nil || *gotRecord.OverrideReason != "Multi-layer schema and UI work" {
		t.Fatalf("expected override details from manifest, got overridden=%v reason=%v", gotRecord.OverriddenByAgent, gotRecord.OverrideReason)
	}
	if len(gotRecord.CIFailures) != 1 || gotRecord.CIFailures[0].Category != eval.CIFailureUnit {
		t.Fatalf("unexpected ci failures: %+v", gotRecord.CIFailures)
	}
	if len(gotRecord.ModelFuckups) != 1 || gotRecord.ModelFuckups[0].Kind != eval.FuckupMissedSpec {
		t.Fatalf("unexpected model fuckups: %+v", gotRecord.ModelFuckups)
	}
	if len(gotRecord.ShippedRefs) != 1 || gotRecord.ShippedRefs[0] != "acme/notes@1234567" {
		t.Fatalf("unexpected shipped refs: %+v", gotRecord.ShippedRefs)
	}
	if gotRecord.LeadTimeSeconds == nil || *gotRecord.LeadTimeSeconds < 500 {
		t.Fatalf("expected computed lead time >= 500s, got %v", gotRecord.LeadTimeSeconds)
	}
}

func TestCmdEvalRecordRejectsInvalidInputBeforePosting(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := config.Config{
		RunsDir:     t.TempDir(),
		StateDir:    t.TempDir(),
		WorkerURL:   srv.URL,
		RunnerToken: "tok",
	}

	err := cmdEvalRecord(context.Background(), cfg, []string{
		"--chat", "fb_0123456789abcdef",
		"--app", "notes",
		"--repo", "acme/notes",
		"--actual-agent", "claude",
		"--actual-model", "claude-opus-4-6",
		"--outcome", "shipped",
		"--code-quality", "9",
		"--spec-fit", "5",
		"--proof-quality", "5",
	})
	if err == nil {
		t.Fatal("expected validation error for code-quality=9")
	}
	if hits != 0 {
		t.Fatalf("expected 0 HTTP requests on validation error, got %d", hits)
	}
}

func TestCmdEvalRecordJSONDryRun(t *testing.T) {
	cfg := config.Config{RunsDir: t.TempDir(), StateDir: t.TempDir()}
	err := cmdEvalRecord(context.Background(), cfg, []string{
		"--dry-run",
		"--json", `{"chat_id":"fb_0123456789abcdef","run_id":"run_json","app":"notes","repo":"acme/notes","actual_agent":"codex","actual_model":"gpt-5-codex","overridden_by_agent":false,"outcome":"shipped","first_pass_ci":true,"bounce_count":0,"code_quality":4,"spec_fit":5,"proof_quality":4}`,
	})
	if err != nil {
		t.Fatalf("expected valid dry-run json eval, got: %v", err)
	}
}

func TestResolveSpawnModelSelectionHonorsAndTracksOverrides(t *testing.T) {
	honored := resolveSpawnModelSelection(
		"agy", "gemini-2.5-pro",
		"agy", "gemini-2.5-pro",
		false, false,
		"claude", "claude-opus-4-6",
		"",
	)
	if honored.ActualAgent != "claude" || honored.ActualModel != "claude-opus-4-6" || honored.OverriddenByAgent {
		t.Fatalf("expected user preference to be honored without override, got %+v", honored)
	}

	overridden := resolveSpawnModelSelection(
		"agy", "gemini-2.5-pro",
		"codex", "gpt-5-codex",
		true, true,
		"claude", "claude-sonnet-4-6",
		"Large mechanical refactor",
	)
	if !overridden.OverriddenByAgent || overridden.OverrideReason != "Large mechanical refactor" || overridden.ActualModel != "gpt-5-codex" {
		t.Fatalf("expected tracked override, got %+v", overridden)
	}

	autoChoice := resolveSpawnModelSelection(
		"claude", "claude-sonnet-4-6",
		"claude", "claude-opus-4-6",
		false, true,
		"", "",
		"",
	)
	if autoChoice.OverriddenByAgent || autoChoice.ActualModel != "claude-opus-4-6" {
		t.Fatalf("expected Auto preference to allow explicit model without override flag, got %+v", autoChoice)
	}
}

func TestClaimedWorkAndDelegateSurfaceRequestedModelInInbox(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	runsDir := t.TempDir()
	cfg := config.Config{
		StateDir:            stateDir,
		RunsDir:             runsDir,
		WorkerURL:           srv.URL,
		RunnerToken:         "tok",
		OrchestratorEnabled: true,
	}
	wc := worker.NewClient(srv.URL, "tok")
	item := worker.WorkItem{
		Chat:           "fb_0123456789abcdef",
		Message:        "m_0123456789abcdef",
		App:            "notes",
		Login:          "octocat",
		Repo:           "acme/notes",
		Role:           "owner",
		PreferredAgent: "claude",
		PreferredModel: "claude-opus-4-6",
		First:          true,
	}
	claimed := &worker.ClaimResponse{
		Chat:           item.Chat,
		App:            item.App,
		Login:          item.Login,
		Repo:           item.Repo,
		Role:           item.Role,
		Text:           "Polish the composer chip",
		Title:          "Polish the composer chip",
		PreferredAgent: "claude",
		PreferredModel: "claude-opus-4-6",
	}

	if err := handleClaimedWork(context.Background(), cfg, wc, item, claimed); err != nil {
		t.Fatalf("handleClaimedWork failed: %v", err)
	}

	mainPending, _, err := inbox.ForTarget(stateDir, inbox.TargetMain).Pending()
	if err != nil || len(mainPending) != 1 {
		t.Fatalf("expected 1 main event, got %d err=%v", len(mainPending), err)
	}
	formattedMain := inbox.FormatBatchFor(inbox.TargetMain, mainPending)
	if !strings.Contains(formattedMain, "requested_agent=claude") || !strings.Contains(formattedMain, "requested_model=claude-opus-4-6") {
		t.Fatalf("expected requested model/agent in formatted inbox:\n%s", formattedMain)
	}

	if err := cmdDelegate(context.Background(), cfg, []string{
		"--chat", "fb_0123456789abcdef",
		"--brief", "Implement composer chip",
	}); err != nil {
		t.Fatalf("cmdDelegate failed: %v", err)
	}

	orchPending, _, err := inbox.ForTarget(stateDir, inbox.TargetOrchestrator).Pending()
	if err != nil || len(orchPending) != 1 {
		t.Fatalf("expected 1 orchestrator event, got %d err=%v", len(orchPending), err)
	}
	formattedOrch := inbox.FormatBatchFor(inbox.TargetOrchestrator, orchPending)
	if !strings.Contains(formattedOrch, "requested_agent=claude") || !strings.Contains(formattedOrch, "requested_model=claude-opus-4-6") {
		t.Fatalf("expected requested model/agent forwarded to orchestrator inbox:\n%s", formattedOrch)
	}
}

// Invariant: without an explicit model, a builder never runs with a model configured or requested for another agent.
func TestResolveSpawnModelSelectionModelFollowsAgent(t *testing.T) {
	agents := []string{"claude", "agy", "codex"}
	configured := map[string]string{"claude": "claude-configured", "agy": "gemini-configured", "codex": "gpt-configured"}
	requested := map[string]string{"claude": "claude-requested", "agy": "gemini-requested", "codex": "gpt-requested"}
	for _, defaultAgent := range agents {
		for _, flagAgent := range append([]string{""}, agents...) {
			for _, reqAgent := range append([]string{""}, agents...) {
				for _, withReqModel := range []bool{false, true} {
					reqModel := ""
					if withReqModel && reqAgent != "" {
						reqModel = requested[reqAgent]
					}
					got := resolveSpawnModelSelection(
						defaultAgent, configured[defaultAgent],
						flagAgent, configured[defaultAgent],
						flagAgent != "", false,
						reqAgent, reqModel,
						"",
					)
					want := config.DefaultBuilderModelFor(got.ActualAgent)
					if got.ActualAgent == defaultAgent {
						want = configured[defaultAgent]
					}
					if reqModel != "" && got.ActualAgent == reqAgent {
						want = reqModel
					}
					if got.ActualModel != want {
						t.Errorf("default=%s flag=%q requested=%q/%q: agent %s got model %q, want %q",
							defaultAgent, flagAgent, reqAgent, reqModel, got.ActualAgent, got.ActualModel, want)
					}
				}
			}
		}
	}
}
