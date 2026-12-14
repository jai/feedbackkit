package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRuntimeBuilderConfigDir(t *testing.T) {
	dir := t.TempDir()
	if got := LoadRuntimeBuilderConfigDir(dir, ""); got != "" {
		t.Fatalf("no file: got %q", got)
	}
	raw := []byte(`{"claim_apps": ["prhub"], "builder_config_dir": " /home/x/.claude-two "}`)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadRuntimeBuilderConfigDir(dir, ""); got != "/home/x/.claude-two" {
		t.Fatalf("from file: got %q", got)
	}
	if got := LoadRuntimeBuilderConfigDir(dir, "/env/wins"); got != "/env/wins" {
		t.Fatalf("env wins: got %q", got)
	}
	if apps := LoadRuntimeClaimApps(dir, nil); !apps["prhub"] {
		t.Fatalf("claim_apps still read: %v", apps)
	}
}

func TestLoadRuntimeCoordLauncher(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FEEDBACK_COORD_LAUNCHER", "")
	if got := LoadRuntimeCoordLauncher(dir, "cly"); got != "cly" {
		t.Fatalf("no file: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"coord_launcher": "cl1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadRuntimeCoordLauncher(dir, "cly"); got != "cl1" {
		t.Fatalf("from file: got %q", got)
	}
	t.Setenv("FEEDBACK_COORD_LAUNCHER", "cw")
	if got := LoadRuntimeCoordLauncher(dir, "cw"); got != "cw" {
		t.Fatalf("env wins: got %q", got)
	}
}

func TestLoadRuntimeOrchestratorOverrides(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FEEDBACK_ORCHESTRATOR_ENABLED", "")
	t.Setenv("FEEDBACK_ORCHESTRATOR_WINDOW", "")
	t.Setenv("FEEDBACK_ORCHESTRATOR_AGENT", "")
	t.Setenv("FEEDBACK_ORCHESTRATOR_MODEL", "")

	base := Default()
	base.StateDir = dir
	if base.OrchestratorEnabled {
		t.Fatal("expected orchestrator disabled by default")
	}
	if base.OrchestratorWindow != DefaultOrchestratorWindow || base.OrchestratorAgent != DefaultOrchestratorAgent || base.OrchestratorModel != DefaultOrchestratorModel {
		t.Fatalf("unexpected orchestrator defaults: %+v", base)
	}

	raw := []byte(`{
		"orchestrator_enabled": true,
		"orchestrator_window": "orch-tab",
		"orchestrator_agent": "agy",
		"orchestrator_model": "gemini-4-neon-xhigh"
	}`)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got := ApplyRuntimeOverrides(base)
	if !got.OrchestratorEnabled || got.OrchestratorWindow != "orch-tab" || got.OrchestratorModel != "gemini-4-neon-xhigh" {
		t.Fatalf("from config.json: %+v", got)
	}

	t.Setenv("FEEDBACK_ORCHESTRATOR_ENABLED", "0")
	t.Setenv("FEEDBACK_ORCHESTRATOR_MODEL", "gemini-4-neon-high")
	baseEnv := Default()
	baseEnv.StateDir = dir
	gotEnv := ApplyRuntimeOverrides(baseEnv)
	if gotEnv.OrchestratorEnabled {
		t.Fatal("env FEEDBACK_ORCHESTRATOR_ENABLED=0 should override config.json")
	}
	if gotEnv.OrchestratorModel != "gemini-4-neon-high" {
		t.Fatalf("env model should win, got %q", gotEnv.OrchestratorModel)
	}
}

func TestLoadRuntimePublicBaseURL(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FEEDBACKKIT_PUBLIC_URL", "")
	if got := LoadRuntimePublicBaseURL(dir, ""); got != "" {
		t.Fatalf("no file: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"public_base_url": " https://feedback.example.com/ "}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadRuntimePublicBaseURL(dir, ""); got != "https://feedback.example.com" {
		t.Fatalf("from file: got %q", got)
	}
	base := Default()
	base.StateDir = dir
	if got := ApplyRuntimeOverrides(base).PublicBaseURL; got != "https://feedback.example.com" {
		t.Fatalf("ApplyRuntimeOverrides: got %q", got)
	}
	t.Setenv("FEEDBACKKIT_PUBLIC_URL", "https://env.example.com")
	if got := LoadRuntimePublicBaseURL(dir, "https://env.example.com"); got != "https://env.example.com" {
		t.Fatalf("env wins: got %q", got)
	}
	t.Setenv("FEEDBACKKIT_PUBLIC_URL", "")
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"public_base_url": "not a url"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadRuntimePublicBaseURL(dir, ""); got != "" {
		t.Fatalf("invalid value must be ignored: got %q", got)
	}
}

func TestLoadRuntimeCoordAndRunsDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FEEDBACK_COORD_DIR", "")
	t.Setenv("FEEDBACK_RUNS_DIR", "")
	if got := LoadRuntimeCoordDir(dir, "/default/coord"); got != "/default/coord" {
		t.Fatalf("no file coord: got %q", got)
	}
	if got := LoadRuntimeRunsDir(dir, "/default/runs"); got != "/default/runs" {
		t.Fatalf("no file runs: got %q", got)
	}
	raw := []byte(`{"coord_dir": "/custom/coord", "runs_dir": "/custom/runs"}`)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	base := Default()
	base.StateDir = dir
	got := ApplyRuntimeOverrides(base)
	if got.CoordDir != "/custom/coord" || got.RunsDir != "/custom/runs" {
		t.Fatalf("from config.json: coord=%q runs=%q", got.CoordDir, got.RunsDir)
	}
	t.Setenv("FEEDBACK_COORD_DIR", "/env/coord")
	t.Setenv("FEEDBACK_RUNS_DIR", "/env/runs")
	baseEnv := Default()
	baseEnv.StateDir = dir
	gotEnv := ApplyRuntimeOverrides(baseEnv)
	if gotEnv.CoordDir != "/env/coord" || gotEnv.RunsDir != "/env/runs" {
		t.Fatalf("env wins: coord=%q runs=%q", gotEnv.CoordDir, gotEnv.RunsDir)
	}
}

func TestIssueJudgeDefaultsAndLegacyClaudeSettings(t *testing.T) {
	dir := t.TempDir()
	for _, old := range []string{`{}`, `{"issues":{"command":"claude","model":"claude-haiku-5-5","config_dir":"unused"}}`} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(old), 0600); err != nil {
			t.Fatal(err)
		}
		if got := LoadIssueSettings(dir); got.Model != "gpt-6.2-sol" || got.Command != "" {
			t.Fatal(got)
		}
	}
}

func TestIssueJudgeOrder(t *testing.T) {
	dir := t.TempDir()
	for raw, want := range map[string]string{
		`{}`: "codex,claude",
		`{"issues":{"judge_order":["Claude","codex","claude","gemini"]}}`: "claude,codex",
		`{"issues":{"judge_order":["gemini"]}}`:                           "codex,claude",
	} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		got := LoadIssueSettings(dir)
		if strings.Join(got.JudgeOrder, ",") != want || got.ClaudeModel != DefaultIssueClaudeModel {
			t.Fatalf("%s: %+v", raw, got)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"issues":{"config_dir":" /judge ","claude_model":"claude-haiku-5-5"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := LoadIssueSettings(dir); got.ConfigDir != "/judge" || got.ClaudeModel != "claude-haiku-5-5" {
		t.Fatal(got)
	}
}
