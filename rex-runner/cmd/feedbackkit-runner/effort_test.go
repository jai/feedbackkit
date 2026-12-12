package main

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/eval"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// TestBuilderEffortTable checks every agent × effort (each level, none, and ones refused), on a new builder and a
// resumed one: claude and agy take `--effort <level>`, codex `-c model_reasoning_effort=<level>`, and no effort
// leaves each command line exactly as before.
func TestBuilderEffortTable(t *testing.T) {
	orig := resolveAgyBin
	resolveAgyBin = func() string { return "agy" }
	defer func() { resolveAgyBin = orig }()

	want := map[string]func(level string) []string{
		"claude": func(l string) []string { return []string{"--effort", l} },
		"agy":    func(l string) []string { return []string{"--effort", l} },
		"codex":  func(l string) []string { return []string{"-c", "model_reasoning_effort=" + l} },
	}
	for _, agent := range []string{"claude", "codex", "agy"} {
		for _, resume := range []bool{false, true} {
			plain, err := builderCommand(agent, codexFeatureModel, "", "sid", "go", claudeLaunch{}, resume)
			if err != nil {
				t.Fatalf("%s resume=%v without effort: %v", agent, resume, err)
			}
			if slices.Contains(plain, "--effort") || slices.Contains(plain, "-c") {
				t.Fatalf("%s resume=%v: no effort must add no effort argument: %q", agent, resume, plain)
			}
			for _, level := range BuilderEfforts {
				got, err := builderCommand(agent, codexFeatureModel, level, "sid", "go", claudeLaunch{}, resume)
				if level == "persistent" && agent != "codex" {
					if err == nil {
						t.Fatalf("%s resume=%v: effort %q should be refused", agent, resume, level)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s %s resume=%v: %v", agent, level, resume, err)
				}
				flags := want[agent](level)
				if !containsRun(got, flags) {
					t.Fatalf("%s %s resume=%v: %q does not carry %q", agent, level, resume, got, flags)
				}
				if without := removeRun(got, flags); !reflect.DeepEqual(without, plain) {
					t.Fatalf("%s %s resume=%v: effort changed more than its own arguments:\n%q\n%q", agent, level, resume, without, plain)
				}
			}
			for _, bad := range []string{"max", "minimal", "HIGH", "extreme"} {
				if _, err := builderCommand(agent, codexFeatureModel, bad, "sid", "go", claudeLaunch{}, resume); err == nil {
					t.Fatalf("%s resume=%v: effort %q should be refused", agent, resume, bad)
				}
			}
		}
	}
	if _, err := builderEffortArgs("gemini", "m", "high"); err == nil {
		t.Fatal("an agent without an effort flag must refuse one")
	}
	if len(builderEffortFlags) != 3 {
		t.Fatalf("every builder agent is in the table: %d", len(builderEffortFlags))
	}
}

func TestPersistentEffortRejectsNonAstraAndModelFallback(t *testing.T) {
	for _, model := range []string{"", codexDefaultModel} {
		_, err := resumeBuilderCommand(config.Config{}, state.RunManifest{
			Agent: "codex", Model: model, Effort: "persistent", CodexAccount: codexDefaultAccount,
		})
		if err == nil || !strings.Contains(err.Error(), "requires Codex with "+codexFeatureModel) {
			t.Fatalf("resume with model %q returned %v", model, err)
		}
	}

	t.Setenv("CODEX_HOME", t.TempDir())
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	err := cmdSpawn(context.Background(), cfg, []string{
		"--chat", "fb_test", "--app", "demo", "--repo", "owner/repo", "--kind", "feature", "--effort", "persistent", "--dry-run",
	})
	if err == nil || !strings.Contains(err.Error(), "requires Codex with "+codexFeatureModel) {
		t.Fatalf("spawn that falls back from Astra returned %v", err)
	}
}

func TestIssue414CodexBuilderApprovalBypass(t *testing.T) {
	for _, tc := range []struct {
		name   string
		resume bool
		want   []string
	}{
		{"fresh", false, []string{"codex", "--yolo", "-c", "model_reasoning_effort=high", "do it"}},
		{"resume", true, []string{"codex", "resume", "--yolo", "-c", "model_reasoning_effort=high", "sid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := builderCommand("codex", "", "high", "sid", "do it", claudeLaunch{}, tc.resume)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			t.Logf("argv: %q", got)
		})
	}
}

func TestEvalRecordFillsEffortFromTheRun(t *testing.T) {
	for _, m := range []state.RunManifest{
		{ChatID: "fb_1", Agent: "codex", Model: "m", RequestedEffort: "xhigh", Effort: "xhigh"},
		{ChatID: "fb_2", Agent: "claude", Model: "m"},
	} {
		var record eval.BuilderRunEval
		applyManifestDefaults(&record, m)
		if got := deref(record.RequestedEffort); got != m.RequestedEffort {
			t.Fatalf("%s requested_effort %q, want %q", m.ChatID, got, m.RequestedEffort)
		}
		if got := deref(record.ActualEffort); got != m.Effort {
			t.Fatalf("%s actual_effort %q, want %q", m.ChatID, got, m.Effort)
		}
	}
	// A flag wins over run.json.
	record := eval.BuilderRunEval{}
	applyEvalFlags(&record, map[string]bool{"actual-effort": true}, evalFlagValues{actualEffort: "low"})
	applyManifestDefaults(&record, state.RunManifest{ChatID: "fb_3", Effort: "high"})
	if deref(record.ActualEffort) != "low" {
		t.Fatalf("flag should win: %v", deref(record.ActualEffort))
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func containsRun(args, run []string) bool {
	for i := 0; i+len(run) <= len(args); i++ {
		if reflect.DeepEqual(args[i:i+len(run)], run) {
			return true
		}
	}
	return false
}

func removeRun(args, run []string) []string {
	for i := 0; i+len(run) <= len(args); i++ {
		if reflect.DeepEqual(args[i:i+len(run)], run) {
			return append(append([]string{}, args[:i]...), args[i+len(run):]...)
		}
	}
	return args
}
