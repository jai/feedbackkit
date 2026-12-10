package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
)

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// Invariant: trusting a folder changes only that folder's trust flag, and a trusted folder is never rewritten.
func TestEnsureClaudeTrustedDirChangesOnlyTheTrustFlag(t *testing.T) {
	cases := map[string]string{
		"empty state":        `{}`,
		"no projects":        `{"numStartups":7,"big":12345678901234567890}`,
		"null projects":      `{"projects":null}`,
		"other project":      `{"projects":{"/other":{"hasTrustDialogAccepted":false,"x":[1]}}}`,
		"declined before":    `{"projects":{"/runs":{"hasTrustDialogAccepted":false,"allowedTools":["a"]}}}`,
		"project is null":    `{"projects":{"/runs":null}}`,
		"parent not trusted": `{"projects":{"/":{"hasTrustDialogAccepted":false}}}`,
	}
	for name, before := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".claude.json")
			if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := ensureClaudeTrustedDir(dir, "/runs"); err != nil {
				t.Fatal(err)
			}
			got := readJSONMap(t, path)
			var want map[string]any
			if err := json.Unmarshal([]byte(before), &want); err != nil {
				t.Fatal(err)
			}
			projects, _ := want["projects"].(map[string]any)
			if projects == nil {
				projects = map[string]any{}
			}
			project, _ := projects["/runs"].(map[string]any)
			if project == nil {
				project = map[string]any{}
			}
			project[claudeTrustKey] = true
			projects["/runs"] = project
			want["projects"] = projects
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("state = %v, want %v", got, want)
			}
			first, _ := os.Stat(path)
			if err := ensureClaudeTrustedDir(dir, "/runs/"); err != nil {
				t.Fatal(err)
			}
			second, _ := os.Stat(path)
			if !os.SameFile(first, second) {
				t.Fatal("a trusted folder was written again")
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Fatalf("left files behind: %v", entries)
			}
		})
	}
}

func TestEnsureClaudeTrustedDirFailsWithoutChangingState(t *testing.T) {
	dir := t.TempDir()
	if err := ensureClaudeTrustedDir(dir, "/runs"); !os.IsNotExist(err) {
		t.Fatalf("missing state: err = %v", err)
	}
	path := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureClaudeTrustedDir(dir, "/runs"); err == nil {
		t.Fatal("broken state was accepted")
	}
	if raw, _ := os.ReadFile(path); string(raw) != "{broken" {
		t.Fatalf("broken state was changed to %q", raw)
	}
	if err := ensureClaudeTrustedDir(dir, "runs"); err == nil {
		t.Fatal("relative folder was accepted")
	}
}

func TestEnsureClaudeTrustedDirKeepsEveryConcurrentWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(path, []byte(`{"keep":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	folders := []string{"/a", "/b", "/c", "/d", "/e"}
	var wg sync.WaitGroup
	for _, folder := range folders {
		wg.Go(func() {
			if err := ensureClaudeTrustedDir(dir, folder); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	projects, _ := readJSONMap(t, path)["projects"].(map[string]any)
	if len(projects) != len(folders) {
		t.Fatalf("projects = %v, want all of %v", projects, folders)
	}
}

// Invariant: a tab's effort reaches Claude on a fresh start and on a resume, only when it is set, and never Antigravity.
func TestTabCommandPassesEffortToClaudeOnly(t *testing.T) {
	for _, agent := range []string{"claude", "agy"} {
		for _, effort := range []string{"", "medium"} {
			for _, resume := range []bool{false, true} {
				cfg := config.Config{
					CoordAgent: agent, CoordEffort: effort,
					OrchestratorAgent: agent, OrchestratorEffort: effort,
				}
				for _, spec := range []persistentTabSpec{mainTabSpec(cfg), orchestratorTabSpec(cfg)} {
					args := tabCommand(cfg, spec, "session-1", resume)
					at := slices.Index(args, "--effort")
					if want := agent == "claude" && effort != ""; (at >= 0) != want {
						t.Fatalf("%s %s effort=%q resume=%v: args %v", spec.Role, agent, effort, resume, args)
					}
					if at >= 0 && (args[at+1] != effort || at < slices.Index(args, "--")) {
						t.Fatalf("%s: --effort is not passed to claude: %v", spec.Role, args)
					}
				}
			}
		}
	}
}

func TestTabEffortIsReadFromRuntimeConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"coord_effort":"medium","orchestrator_effort":"high"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.ApplyRuntimeOverrides(config.Config{StateDir: dir})
	if cfg.CoordEffort != "medium" || cfg.OrchestratorEffort != "high" {
		t.Fatalf("efforts = %q, %q", cfg.CoordEffort, cfg.OrchestratorEffort)
	}
}
