package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestFirstReleaseIsComponentAware(t *testing.T) {
	releases := []ghRelease{
		{TagName: "worker-v1.0.0", Name: "Worker 1.0.0", PublishedAt: "2026-12-01T01:00:00Z"},
		{TagName: "ios-v2.0.0", Name: "iOS 2.0.0", PublishedAt: "2026-12-01T02:00:00Z"},
		{TagName: "ios-v2.1.0", Name: "iOS 2.1.0", PublishedAt: "2026-12-01T05:00:00Z"},
	}
	tags := map[string]bool{
		"worker-v1.0.0": true,
		"ios-v2.0.0":    true,
		"ios-v2.1.0":    true,
	}

	gotIOS := firstRelease(releases, tags, "fix(ios): enlarge button")
	if gotIOS == nil || gotIOS.TagName != "ios-v2.0.0" {
		t.Fatalf("expected ios-v2.0.0 for ios-scoped commit, got %+v", gotIOS)
	}

	gotWorker := firstRelease(releases, tags, "feat(worker): add changelog")
	if gotWorker == nil || gotWorker.TagName != "worker-v1.0.0" {
		t.Fatalf("expected worker-v1.0.0 for worker-scoped commit, got %+v", gotWorker)
	}

	// Multi-scope commit (`feat(ios,mac):`) still maps to the known `ios` release prefix.
	gotMulti := firstRelease(releases, tags, "feat(ios,mac): separate topic headers")
	if gotMulti == nil || gotMulti.TagName != "ios-v2.0.0" {
		t.Fatalf("expected ios-v2.0.0 for multi-scope ios,mac commit, got %+v", gotMulti)
	}

	// Feature-scoped commit touching both ios/ and worker/ waits until BOTH components ship, returning the later tag.
	onlyWorkerTags := map[string]bool{"worker-v1.0.0": true}
	if got := firstReleaseWithFiles(releases, onlyWorkerTags, "feat(questions): add voice mode", []string{"ios/App.swift", "worker/src/index.ts"}); got != nil {
		t.Fatalf("expected nil when ios has not released yet, got %+v", got)
	}
	if got := firstReleaseWithFiles(releases, tags, "feat(questions): add voice mode", []string{"ios/App.swift", "worker/src/index.ts"}); got == nil || got.TagName != "ios-v2.0.0" {
		t.Fatalf("expected ios-v2.0.0 once both worker and ios released, got %+v", got)
	}

	// Docs-only commit in a component-only repo is never misattributed to an unrelated service release.
	if got := firstReleaseWithFiles(releases, tags, "docs: update architecture", []string{"docs/readme.md"}); got != nil {
		t.Fatalf("expected nil for docs-only commit in component-only repo, got %+v", got)
	}

	// Unscoped commit with no touched file list falls back to earliest containing release.
	gotUnscoped := firstRelease(releases, tags, "fix: global helper")
	if gotUnscoped == nil || gotUnscoped.TagName != "worker-v1.0.0" {
		t.Fatalf("expected earliest release for unscoped commit, got %+v", gotUnscoped)
	}
}

func TestSyncReleasesPromotesWorkerAndLocalChatCache(t *testing.T) {
	oldGH := ghAPI
	defer func() { ghAPI = oldGH }()

	sha := strings.Repeat("b", 40)
	chatID := "fb_9988776655443322"

	ghAPI = func(repo, path string) ([]byte, error) {
		if path == "repos/acme/pager/releases?per_page=100" {
			return []byte(`[
				{"tag_name":"worker-v0.45.0","name":"Worker 0.45.0","html_url":"https://github.com/acme/pager/releases/tag/worker-v0.45.0","draft":false,"prerelease":false,"published_at":"2026-12-03T08:00:00Z"},
				{"tag_name":"ios-v1.22.0","name":"iOS 1.22.0","html_url":"https://github.com/acme/pager/releases/tag/ios-v1.22.0","draft":false,"prerelease":false,"published_at":"2026-12-03T09:00:00Z"}
			]`), nil
		}
		if path == "repos/acme/pager/compare/"+sha+"...ios-v1.22.0" {
			return []byte(`{"status":"ahead"}`), nil
		}
		return []byte(`{"status":"diverged"}`), nil
	}

	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/runner/changelog/unreleased":
			_, _ = w.Write([]byte(`{"items":[{
				"chat_id":"` + chatID + `",
				"app":"pager",
				"login":"octocat",
				"repo":"acme/pager",
				"title":"Fix banner",
				"area":"Alerts",
				"agent":{
					"messages":[{"id":"rex-1","text":"Merged.","at":"2026-12-03T07:45:00Z"}],
					"isWorking":false,
					"activity":null,
					"thread":null,
					"shipped":{
						"commits":[{"sha":"` + sha + `","title":"fix(ios): align banner","at":"2026-12-03T07:30:00Z","url":"https://github.com/acme/pager/commit/` + sha + `","ci":"success","release":null}],
						"prs":[]
					}
				}
			}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/runner/agent":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &posted)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	// Seed local chat cache with unreleased commit to verify sync-releases updates it too.
	if err := state.SaveChat(stateDir, state.ChatRecord{
		ChatID:  chatID,
		App:     "pager",
		Login:   "octocat",
		Shipped: json.RawMessage(`{"commits":[{"sha":"` + sha + `","release":null}],"prs":[]}`),
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{StateDir: stateDir, WorkerURL: srv.URL, RunnerToken: "tok"}
	res, err := syncReleases(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Checked != 1 || res.Promoted != 1 || res.Errors != 0 {
		t.Fatalf("unexpected summary: %+v", res)
	}
	shippedObj := posted["shipped"].(map[string]any)
	commits := shippedObj["commits"].([]any)
	rel := commits[0].(map[string]any)["release"].(map[string]any)
	if rel["tag"] != "ios-v1.22.0" || rel["published_at"] != "2026-12-03T09:00:00Z" {
		t.Fatalf("expected ios-v1.22.0 promotion, got %+v", rel)
	}
	if posted["area"] != "Alerts" {
		t.Fatalf("expected area preserved, got %+v", posted)
	}

	updatedLocal, err := state.LoadChat(stateDir, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedLocal.Shipped), `"ios-v1.22.0"`) {
		t.Fatalf("local chat cache was not updated: %s", string(updatedLocal.Shipped))
	}
}
