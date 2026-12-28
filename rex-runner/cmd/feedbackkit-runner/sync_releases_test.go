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
	res, err := syncReleases(context.Background(), cfg, false, false)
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

func TestSyncReleasesBackfillCrossRepoPublishedAtAndBuilderAttribution(t *testing.T) {
	oldGH := ghAPI
	defer func() { ghAPI = oldGH }()

	sha := strings.Repeat("c", 40)
	chatID := "fb_11223344aabbccdd"

	ghAPI = func(repo, path string) ([]byte, error) {
		switch path {
		case "repos/acme/kit/commits/" + sha:
			return []byte(`{"sha":"` + sha + `","commit":{"committer":{"date":"2026-12-01T10:00:00Z"}}}`), nil
		case "repos/acme/kit/releases?per_page=100":
			return []byte(`[{"tag_name":"v0.10.0","name":"v0.10.0","html_url":"https://github.com/acme/kit/releases/tag/v0.10.0","draft":false,"prerelease":false,"published_at":"2026-12-01T12:30:00Z"}]`), nil
		case "repos/acme/pager/releases?per_page=100", "repos/acme/pager/commits?per_page=100&page=1":
			return []byte(`[]`), nil
		default:
			return []byte(`{}`), nil
		}
	}

	var gotBackfillQuery string
	var posted map[string]any
	var entryPosted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/runner/changelog/unreleased":
			gotBackfillQuery = r.URL.Query().Get("backfill")
			_, _ = w.Write([]byte(`{"items":[{
				"chat_id":"` + chatID + `",
				"app":"pager",
				"login":"octocat",
				"repo":"acme/pager",
				"title":"Shared kit update",
				"entry_release_tag":"v0.10.0",
				"agent":{
					"messages":[{"id":"rex-1","text":"Done.","at":"2026-12-01T10:05:00Z"}],
					"isWorking":false,
					"activity":null,
					"thread":null,
					"shipped":{
						"commits":[{"sha":"` + sha + `","title":"feat(sdk): shared component","at":null,"url":"https://github.com/acme/kit/commit/` + sha + `","ci":"success","release":{"tag":"v0.10.0","name":"v0.10.0","url":"https://github.com/acme/kit/releases/tag/v0.10.0","prerelease":false}}],
						"prs":[]
					}
				}
			}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/runner/agent":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &posted)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/runner/changelog/entry":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &entryPosted)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	runDir := dir + "/runs/" + chatID + "_followup"
	if err := state.Save(state.RunManifest{
		ChatID: chatID + "_followup",
		App:    "pager",
		Repo:   "acme/kit",
		Dir:    runDir,
		Agent:  "claude",
		Model:  "claude-sonnet-4-6",
		Status: state.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{StateDir: dir + "/state", RunsDir: dir + "/runs", WorkerURL: srv.URL, RunnerToken: "tok"}
	res, err := syncReleases(context.Background(), cfg, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if gotBackfillQuery != "1" {
		t.Fatalf("expected ?backfill=1 query, got %q", gotBackfillQuery)
	}
	if res.Checked != 1 || res.Promoted != 1 || res.Errors != 0 {
		t.Fatalf("unexpected summary: %+v", res)
	}
	shippedObj := posted["shipped"].(map[string]any)
	commit0 := shippedObj["commits"].([]any)[0].(map[string]any)
	if commit0["at"] != "2026-12-01T10:00:00Z" {
		t.Fatalf("expected backfilled commit.at, got %+v", commit0["at"])
	}
	rel := commit0["release"].(map[string]any)
	if rel["published_at"] != "2026-12-01T12:30:00Z" {
		t.Fatalf("expected backfilled release.published_at from cross-repo acme/kit, got %+v", rel)
	}
	if posted["builder_agent"] != "claude" || posted["builder_model"] != "claude-sonnet-4-6" {
		t.Fatalf("expected builder attribution from run.json, got agent=%v model=%v", posted["builder_agent"], posted["builder_model"])
	}
	if entryPosted["source_repo"] != "acme/kit" || entryPosted["downstream_repo"] != "acme/pager" {
		t.Fatalf("expected two-hop source/downstream repo recorded, got %+v", entryPosted)
	}
}

func TestCommitAdoptsDependencyAndResolveDownstreamHop(t *testing.T) {
	oldGH := ghAPI
	defer func() { ghAPI = oldGH }()

	tokens := depTokensForCommit("acme/feedbackkit", "feat(sdk): align area pills")
	minVer, ok := parseSemver("v0.30.0")
	if !ok {
		t.Fatal("failed to parse semver")
	}
	if !commitAdoptsDependency("fix(ios): update feedbackkit app and lockfile to v0.30.0 (#125)", tokens, minVer) {
		t.Fatal("expected exact version Renovate bump to match")
	}
	if !commitAdoptsDependency("chore(ios): bump FeedbackKit from 0.29.0 to 0.30.1", tokens, minVer) {
		t.Fatal("expected newer target version bump to match")
	}
	if commitAdoptsDependency("chore(ios): bump FeedbackKit from 0.26.0 to 0.29.2", tokens, minVer) {
		t.Fatal("older target version should not match v0.30.0")
	}

	kitTokens := depTokensForCommit("acme/hub", "fix(hubkit): keep reviewer picker open")
	prVer, _ := parseSemver("v0.53.0")
	if !commitAdoptsDependency("fix(deps): update hubkit swift and xcodegen to v0.53.0 (#124)", kitTokens, prVer) {
		t.Fatal("expected hubkit scope token to match Renovate HubKit bump")
	}
	aliasTokens := depTokensForCommit("acme/hub", "feat(ask): improve sheet layout", "hubkit")
	if !commitAdoptsDependency("chore(deps): update dependency hubkit to v0.53.0", aliasTokens, prVer) {
		t.Fatal("expected configured dependency alias to match bump when commit scope omits *kit")
	}
	if !isDirectDeployTag("worker-v0.49.0") || !isDirectDeployTag("frontend-v0.89.1") || isDirectDeployTag("v0.53.0") {
		t.Fatal("unexpected isDirectDeployTag classification")
	}

	bumpSHA := strings.Repeat("d", 40)
	ghAPI = func(repo, path string) ([]byte, error) {
		switch path {
		case "repos/acme/pager/commits?per_page=100&page=1":
			return []byte(`[
				{"sha":"` + bumpSHA + `","html_url":"https://github.com/acme/pager/commit/` + bumpSHA + `","commit":{"message":"fix(ios): update feedbackkit app and lockfile to v0.30.0 (#125)","committer":{"date":"2026-12-04T20:00:00Z"}}}
			]`), nil
		case "repos/acme/pager/compare/" + bumpSHA + "...ios-v1.26.0":
			return []byte(`{"status":"ahead"}`), nil
		default:
			return []byte(`[]`), nil
		}
	}

	dstReleases := []ghRelease{
		{TagName: "worker-v2.40.0", Name: "Worker 2.40.0", HTMLURL: "https://github.com/acme/pager/releases/tag/worker-v2.40.0", PublishedAt: "2026-12-04T20:30:00Z"},
		{TagName: "ios-v1.26.0", Name: "iOS 1.26.0", HTMLURL: "https://github.com/acme/pager/releases/tag/ios-v1.26.0", PublishedAt: "2026-12-04T22:00:00Z"},
	}
	hop := resolveDownstreamHop(
		"acme/feedbackkit",
		"v0.30.0",
		"2026-12-04T18:00:00Z",
		"feat(sdk): align area pills",
		"acme/pager",
		nil,
		dstReleases,
		map[string][]ghCommitSummary{},
		map[string]bool{},
		map[string][]string{},
	)
	if hop == nil {
		t.Fatal("expected resolved downstream hop")
	}
	if hop.CommitSHA != bumpSHA || hop.MergedAt != "2026-12-04T20:00:00Z" {
		t.Fatalf("unexpected bump commit: %+v", hop)
	}
	if hop.ReleaseTag != "ios-v1.26.0" || hop.ReleasedAt != "2026-12-04T22:00:00Z" {
		t.Fatalf("expected ios-v1.26.0 downstream release (not worker), got %+v", hop)
	}
}

func TestIssue99SyncReleasesPromotesOnlyFollowupSHA(t *testing.T) {
	oldGH := ghAPI
	defer func() { ghAPI = oldGH }()
	const followup = "fb_0123456789abcdef_lint"
	sha := strings.Repeat("b", 40)
	ghAPI = func(repo, path string) ([]byte, error) {
		switch path {
		case "repos/acme/kit/commits/" + sha:
			return []byte(`{"commit":{"committer":{"date":"2026-12-03T10:00:00Z"}},"files":[{"filename":"worker/src/index.ts"}]}`), nil
		case "repos/acme/kit/releases?per_page=100":
			return []byte(`[
				{"tag_name":"ios-v1.0.0","published_at":"2026-12-03T11:00:00Z"},
				{"tag_name":"worker-v2.0.0","name":"Worker 2","html_url":"https://github.com/acme/kit/releases/tag/worker-v2.0.0","published_at":"2026-12-03T12:00:00Z"}
			]`), nil
		case "repos/acme/kit/compare/" + sha + "...worker-v2.0.0":
			return []byte(`{"status":"ahead"}`), nil
		default:
			t.Errorf("unexpected GitHub request: %s", path)
			return nil, nil
		}
	}
	var posted map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runner/changelog/unreleased":
			if r.URL.Query().Get("followup_after") == "" {
				_, _ = w.Write([]byte(`{"items":[],"followups":[],"followup_after":"fb_0123456789abcdef_a"}`))
				return
			}
			if r.URL.Query().Get("followup_after") != "fb_0123456789abcdef_a" {
				t.Errorf("unexpected cursor: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"items":[],"followups":[{"chat_id":"` + followup + `","repo":"acme/kit","verified_sha":"` + sha + `"}]}`))
		case "/runner/changelog/entry":
			_ = json.NewDecoder(r.Body).Decode(&posted)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected Worker write: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := config.Config{StateDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "tok"}
	res, err := syncReleases(context.Background(), cfg, false, false)
	if err != nil || res.Checked != 1 || res.Promoted != 1 || res.Errors != 0 {
		t.Fatalf("summary %+v, err %v", res, err)
	}
	if posted["chat_id"] != followup || posted["release_for_sha"] != sha ||
		posted["release_tag"] != "worker-v2.0.0" || posted["release_published_at"] != "2026-12-03T12:00:00Z" ||
		posted["merged_at"] != "2026-12-03T10:00:00Z" {
		t.Fatalf("unexpected follow-up promotion: %+v", posted)
	}
}
