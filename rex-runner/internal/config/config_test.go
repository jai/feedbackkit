package config

import (
	"os"
	"path/filepath"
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
