package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// Exercise the command dispatch and stdout protocol used for cross-host listings.
func TestCleanupListProcess(t *testing.T) {
	if os.Getenv("TEST_CLEANUP_LIST_PROCESS") == "1" {
		os.Args = append([]string{os.Args[0]}, os.Args[3:]...)
		main()
		os.Exit(0)
	}
}

func cleanupListing(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0],
		append([]string{"-test.run=^TestCleanupListProcess$", "--", "cleanup-list"}, args...)...)
	cmd.Env = append(os.Environ(), "TEST_CLEANUP_LIST_PROCESS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cleanup-list: %v\n%s", err, out)
	}
	if !json.Valid(out) {
		t.Fatalf("invalid listing JSON: %s", out)
	}
	return out
}

func TestCleanupListReconcilesBothRoots(t *testing.T) {
	primary, legacy := t.TempDir(), t.TempDir()
	folder := filepath.Join(legacy, "legacy-run")
	copyDir := filepath.Join(primary, "controller-copy")
	for _, dir := range []string{folder, copyDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	worker := map[string]any{
		"chat_id": "fb_0123456789abcdef", "app": "fixture-app", "dir": folder,
		"status": "active", "worker": true, "stage": "building",
	}
	writeListingFixture(t, folder, worker)
	worker["status"], worker["stage"] = "done", "older snapshot"
	writeListingFixture(t, copyDir, worker)
	other := filepath.Join(legacy, "separate-run")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	worker["dir"], worker["app"] = other, "other-app"
	writeListingFixture(t, other, worker)

	var listing struct {
		Mode string
		Runs []struct {
			Dir, Decision   string
			Sources         []struct{ Path string }
			DifferingFields []string `json:"differing_fields"`
		}
	}
	if err := json.Unmarshal(cleanupListing(t, "--root", primary, "--root", legacy), &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Mode != "PAUSED" || len(listing.Runs) != 2 {
		t.Fatalf("expected two protected folder identities: %+v", listing)
	}
	r := listing.Runs[0]
	if r.Dir != folder || r.Decision != "protected" || len(r.Sources) != 2 ||
		strings.Join(r.DifferingFields, ",") != "stage,status" {
		t.Fatalf("legacy copies: %+v", r)
	}
}

func writeListingFixture(t *testing.T, dir string, m map[string]any) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupListWorkerEvidenceIsAppScoped(t *testing.T) {
	list := reaper.PausedListing{Runs: []reaper.ListedRun{{Sources: []reaper.ListedManifest{
		{App: "first-app", Chat: "fb_0123456789abcdef", Dir: "/fixture/fb_0123456789abcdef_followup"},
		{App: "second-app", Chat: "fb_0123456789abcdef_followup", Dir: "/fixture/fb_0123456789abcdef_followup"},
		{App: "first-app", Chat: "fb_0123456789abcdef", Dir: "/fixture/fb_0123456789abcdef_another"},
		{App: "first-app", Chat: "fb_0123456789abcdef_followup", Dir: "/fixture/fb_0123456789abcdef_followup"},
	}}}}
	var calls []string
	got := cleanupListWorkerEvidence(t.Context(), list,
		func(_ context.Context, app, chat, run string) (worker.CleanupState, error) {
			calls = append(calls, app+"/"+chat+"/"+run)
			return worker.CleanupState{State: "unknown"}, nil
		})
	if len(got) != 3 || strings.Join(calls, ",") !=
		"first-app/fb_0123456789abcdef/fb_0123456789abcdef_followup,second-app/fb_0123456789abcdef/fb_0123456789abcdef_followup,first-app/fb_0123456789abcdef/fb_0123456789abcdef_another" {
		t.Fatalf("lookup keys: %v, results: %+v", calls, got)
	}
}
