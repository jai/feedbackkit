package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestParseMediaSpecAndTypeInference(t *testing.T) {
	p, capStr := parseMediaSpec("/tmp/after.png::Fixed dark mode header")
	if p != "/tmp/after.png" || capStr != "Fixed dark mode header" {
		t.Fatalf("got path=%q cap=%q", p, capStr)
	}
	p2, cap2 := parseMediaSpec("/tmp/clip.mp4")
	if p2 != "/tmp/clip.mp4" || cap2 != "" {
		t.Fatalf("got path=%q cap=%q", p2, cap2)
	}

	ct, kind, err := inferMediaTypeAndKind("shot.png", "")
	if err != nil || ct != "image/png" || kind != "image" {
		t.Fatalf("png: ct=%q kind=%q err=%v", ct, kind, err)
	}
	ct, kind, err = inferMediaTypeAndKind("strip.png", "contact_sheet")
	if err != nil || ct != "image/png" || kind != "contact_sheet" {
		t.Fatalf("sheet: ct=%q kind=%q err=%v", ct, kind, err)
	}
	ct, kind, err = inferMediaTypeAndKind("scroll.mp4", "")
	if err != nil || ct != "video/mp4" || kind != "video" {
		t.Fatalf("mp4: ct=%q kind=%q err=%v", ct, kind, err)
	}
	if _, _, err := inferMediaTypeAndKind("notes.txt", ""); err == nil {
		t.Fatal("expected unsupported extension error")
	}
}

func TestReportUploadsMediaUpsertsEntryAndQueuesChangelogLink(t *testing.T) {
	oldProbe := probeMediaDimensions
	defer func() { probeMediaDimensions = oldProbe }()
	probeMediaDimensions = func(path, kind string) (int, int, int64) {
		if kind == "video" {
			return 1179, 2556, 8400
		}
		return 1179, 2556, 0
	}

	var mediaHeaders []http.Header
	var entryBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/runner/changelog/media":
			mediaHeaders = append(mediaHeaders, r.Header.Clone())
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"ok":true,"id":"cm_0123456789abcdef"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/runner/changelog/entry":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &entryBody)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	pngPath := filepath.Join(dir, "after.png")
	if err := os.WriteFile(pngPath, []byte{0x89, 0x50, 0x4e, 0x47, 1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		StateDir:    filepath.Join(dir, "state"),
		RunsDir:     filepath.Join(dir, "runs"),
		WorkerURL:   srv.URL,
		RunnerToken: "tok",
	}
	chatID := "fb_0123456789abcdef"
	sha := strings.Repeat("a", 40)
	err := cmdReport(context.Background(), cfg, []string{
		"--chat", chatID,
		"--status", "done",
		"--summary", "Fixed banner spacing",
		"--pr", "https://github.com/acme/notes/commit/" + sha,
		"--media", pngPath + "::After on simulator",
		"--category", "design",
		"--area", "Alerts",
		"--changelog-title", "Align reminder banner cleanly",
		"--changelog-summary", "Moved banner above tab stack.",
		"--grade", "verified",
		"--platform", "iOS",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(mediaHeaders) != 1 {
		t.Fatalf("expected 1 media upload, got %d", len(mediaHeaders))
	}
	if mediaHeaders[0].Get("X-Chat-Id") != chatID || mediaHeaders[0].Get("X-Side") != "after" || mediaHeaders[0].Get("X-Width") != "1179" {
		t.Fatalf("unexpected media headers: %+v", mediaHeaders[0])
	}
	if entryBody["headline"] != "Align reminder banner cleanly" || entryBody["area"] != "Alerts" || entryBody["grade"] != "verified" || entryBody["verified_sha"] != sha {
		t.Fatalf("unexpected entry body: %+v", entryBody)
	}
	pending, _, err := inbox.New(cfg.StateDir).Pending()
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%d err=%v", len(pending), err)
	}
	if !strings.Contains(pending[0].Attachments, "/changelog#"+chatID) {
		t.Fatalf("expected changelog link in inbox attachments, got %q", pending[0].Attachments)
	}
}

func TestReplySupportsAreaAndAfterMedia(t *testing.T) {
	oldProbe := probeMediaDimensions
	defer func() { probeMediaDimensions = oldProbe }()
	probeMediaDimensions = func(path, kind string) (int, int, int64) { return 800, 600, 0 }

	var agentPost map[string]any
	var mediaUploads int
	var entryPost map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/runner/agent":
			_ = json.Unmarshal(raw, &agentPost)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/runner/changelog/media":
			mediaUploads++
			_, _ = w.Write([]byte(`{"ok":true,"id":"cm_abcdef0123456789"}`))
		case "/runner/changelog/entry":
			_ = json.Unmarshal(raw, &entryPost)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "proof.jpg")
	_ = os.WriteFile(imgPath, []byte{0xff, 0xd8, 0xff, 0xe0}, 0o600)
	cfg := config.Config{StateDir: filepath.Join(dir, "state"), WorkerURL: srv.URL, RunnerToken: "tok"}

	err := cmdReply(context.Background(), cfg, []string{
		"--chat", "fb_1122334455667788",
		"--app", "notes",
		"--login", "octocat",
		"--title", "Enlarge sync button",
		"--area", "Sync",
		"--category", "design",
		"--after", imgPath + "::44pt button",
		"--text", "Shipped!",
	})
	if err != nil {
		t.Fatal(err)
	}
	if agentPost["area"] != "Sync" || agentPost["title"] != "Enlarge sync button" {
		t.Fatalf("agentPost = %+v", agentPost)
	}
	if mediaUploads != 1 {
		t.Fatalf("expected 1 after-media upload, got %d", mediaUploads)
	}
	if entryPost["category"] != "design" || entryPost["area"] != "Sync" {
		t.Fatalf("entryPost = %+v", entryPost)
	}
	rec, err := state.LoadChat(cfg.StateDir, "fb_1122334455667788")
	if err != nil || rec.Area != "Sync" {
		t.Fatalf("saved chat record area = %q err=%v", rec.Area, err)
	}
}

func TestBuilderRulesIncludeEndOfBuildChangelogAndVisualProofHandback(t *testing.T) {
	for _, want := range []string{
		"--changelog-title",
		"--changelog-summary",
		"--area",
		"--category",
		"--media",
		"Visual proof",
		"run.json",
		"Do not call `feedbackkit-runner reply`",
	} {
		if !strings.Contains(builderRules, want) {
			t.Fatalf("builderRules missing %q: %q", want, builderRules)
		}
	}
}

func TestIssue99FollowupReportPreservesReleasedEntry(t *testing.T) {
	if got := baseFeedbackChatID("fb_0123456789abcdef"); got != "fb_0123456789abcdef" {
		t.Fatalf("exact id: got %q", got)
	}
	if got := baseFeedbackChatID("fb_0123456789abcdef_metrics"); got != "fb_0123456789abcdef" {
		t.Fatalf("suffixed id: got %q", got)
	}
	if got := baseFeedbackChatID("not-a-chat"); got != "" {
		t.Fatalf("invalid id: got %q", got)
	}

	const base = "fb_0123456789abcdef"
	entries := map[string]string{base: "iOS"}
	var entryBody map[string]any
	var mediaChat string
	var activities []map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/agent" {
			var activity map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&activity)
			activities = append(activities, activity)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == "/runner/changelog/media" {
			mediaChat = r.Header.Get("X-Chat-Id")
			_, _ = w.Write([]byte(`{"ok":true,"id":"cm_0123456789abcdef"}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/runner/changelog/entry" {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &entryBody)
			entries[entryBody["chat_id"].(string)] = entryBody["platform"].(string)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	runID := base + "_metrics"
	proof := filepath.Join(dir, "proof.png")
	if err := os.WriteFile(proof, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(dir, "runs", runID)
	if err := state.Save(state.RunManifest{
		ChatID: runID,
		App:    "notes",
		Repo:   "acme/notes",
		Dir:    runDir,
		Agent:  "codex",
		Model:  "gpt-5-codex",
		Status: state.StatusActive,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		StateDir:    filepath.Join(dir, "state"),
		RunsDir:     filepath.Join(dir, "runs"),
		WorkerURL:   srv.URL,
		RunnerToken: "tok",
	}
	if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
		ChatID: base, App: "notes", Login: "octocat", Shipped: json.RawMessage(`{"commits":[],"prs":[]}`),
	}); err != nil {
		t.Fatal(err)
	}
	err := cmdReport(context.Background(), cfg, []string{
		"--chat", runID,
		"--status", "done",
		"--summary", "Added pipeline metrics dashboard",
		"--pr", "owner/repo@abc1234",
		"--platform", "CLI",
		"--media", proof,
		"--category", "feature",
		"--area", "Metrics",
		"--changelog-title", "Add Lead Time for Changes metrics view",
		"--changelog-summary", "Tracks merged-to-released lead time per app and release train.",
		"--grade", "verified",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(activities) != 1 || string(activities[0]["chat"]) != `"`+base+`"` ||
		string(activities[0]["followup_activity"]) != "true" || len(activities[0]["shipped"]) == 0 {
		t.Fatalf("expected one activity-only update for parent %s, got %+v", base, activities)
	}
	if entries[base] != "iOS" {
		t.Fatalf("follow-up changed released platform from iOS to %s", entries[base])
	}
	if entries[runID] != "CLI" || mediaChat != runID {
		t.Fatalf("expected follow-up entry and media for %s, got entries %v and media %q", runID, entries, mediaChat)
	}
	if entryBody["source_repo"] != "owner/repo" || entryBody["verified_sha"] != "abc1234" {
		t.Fatalf("expected the follow-up commit's repository and SHA, got %+v", entryBody)
	}
	if entryBody["builder_agent"] != "codex" || entryBody["builder_model"] != "gpt-5-codex" {
		t.Fatalf("expected builder attribution from run.json, got %+v", entryBody)
	}
}

func TestIssue99OldWorkerKeepsShippedAndDeliversHandback(t *testing.T) {
	const base = "fb_0123456789abcdef"
	const shipped = `{"commits":[{"sha":"abcdef0123456789","release":{"tag":"v1.0.0"}}],"prs":[]}`
	for _, withMedia := range []bool{false, true} {
		name := "metadata"
		if withMedia {
			name = "media"
		}
		t.Run(name, func(t *testing.T) {
			// The old Worker replaces the agent snapshot, ignoring unknown fields.
			parent := json.RawMessage(shipped)
			var attemptedEntry bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runner/agent":
					var body struct {
						Chat    string          `json:"chat"`
						Shipped json.RawMessage `json:"shipped"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body.Chat != base {
						http.NotFound(w, r)
						return
					}
					parent = body.Shipped
					_, _ = w.Write([]byte(`{"ok":true}`))
				case "/runner/changelog/media":
					http.Error(w, "Invalid or missing X-Chat-Id.", http.StatusBadRequest)
				case "/runner/changelog/entry":
					attemptedEntry = true
					http.Error(w, "Invalid or missing chat_id.", http.StatusBadRequest)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "tok"}
			if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
				ChatID: base, App: "notes", Login: "octocat", Shipped: json.RawMessage(shipped),
			}); err != nil {
				t.Fatal(err)
			}
			args := []string{"--chat", base + "_lint", "--status", "done", "--summary", "Done", "--platform", "CLI"}
			if withMedia {
				proof := filepath.Join(t.TempDir(), "proof.png")
				if err := os.WriteFile(proof, []byte("fixture"), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--media", proof)
			}
			if err := cmdReport(context.Background(), cfg, args); err != nil {
				t.Fatal(err)
			}
			if string(parent) != shipped || !attemptedEntry {
				t.Fatalf("parent shipped %s, attempted entry %v", parent, attemptedEntry)
			}
			pending, _, err := inbox.New(cfg.StateDir).Pending()
			if err != nil || len(pending) != 1 || pending[0].ChatID != base+"_lint" || pending[0].Summary != "Done" {
				t.Fatalf("missing handback: %+v, %v", pending, err)
			}
		})
	}
}

func TestIssue99ExtractCommitSHA(t *testing.T) {
	for _, tc := range []struct{ ref, want string }{
		{"owner/repo@abc1234", "abc1234"},
		{" org-name/tool.v2@ABCDEF0123456789 ", "abcdef0123456789"},
		{"https://github.com/owner/repo/commit/abc1234", "abc1234"},
		{"abc1234", "abc1234"},
		{"owner/repo@123456", ""},
		{"owner/repo@main", ""},
		{"owner/repo@abc1234@v1", ""},
		{"repo@abc1234", ""},
	} {
		if got := extractCommitSHA(tc.ref); got != tc.want {
			t.Errorf("extractCommitSHA(%q) = %q, want %q", tc.ref, got, tc.want)
		}
	}
}

func TestIssue99ChangelogRunIDs(t *testing.T) {
	const base = "fb_0123456789abcdef"
	for _, id := range []string{base, base + "_lint", base + "-fix_2", base + "_" + strings.Repeat("x", 60)} {
		if !changelogChatIDRe.MatchString(id) {
			t.Errorf("rejected %q", id)
		}
	}
	for _, id := range []string{base + "_", base + "_../bad", base + "_" + strings.Repeat("x", 61)} {
		if changelogChatIDRe.MatchString(id) {
			t.Errorf("accepted %q", id)
		}
	}
}

func TestIssue99InvalidSuffixStillDeliversHandback(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	err := cmdReport(context.Background(), cfg, []string{
		"--chat", "fb_0123456789abcdef_", "--status", "done", "--summary", "Done", "--platform", "CLI",
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, _, err := inbox.New(cfg.StateDir).Pending()
	if err != nil || len(pending) != 1 || pending[0].Attachments != "changelog skipped: invalid run ID" {
		t.Fatalf("expected handback with skipped changelog, got %+v, err %v", pending, err)
	}
}

func TestReportChangelogLinkUsesPublicBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := config.Config{
		StateDir:      filepath.Join(dir, "state"),
		RunsDir:       filepath.Join(dir, "runs"),
		WorkerURL:     srv.URL,
		RunnerToken:   "tok",
		PublicBaseURL: "https://feedback.example.com/",
	}
	chatID := "fb_0123456789abcdef"
	if err := cmdReport(context.Background(), cfg, []string{
		"--chat", chatID + "_followup",
		"--status", "done",
		"--summary", "done",
		"--category", "fix",
		"--changelog-title", "Fix it",
	}); err != nil {
		t.Fatal(err)
	}
	pending, _, err := inbox.New(cfg.StateDir).Pending()
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%d err=%v", len(pending), err)
	}
	want := "changelog updated -> https://feedback.example.com/changelog#" + chatID + "_followup"
	if pending[0].Attachments != want {
		t.Fatalf("attachments = %q, want %q", pending[0].Attachments, want)
	}
	if strings.Contains(pending[0].Attachments, srv.URL) {
		t.Fatalf("link must not use the API host: %q", pending[0].Attachments)
	}
}

func TestChangelogEntryURLFallsBackToWorkerURL(t *testing.T) {
	cases := []struct {
		name   string
		cfg    config.Config
		expect string
	}{
		{"public wins", config.Config{WorkerURL: "https://api.example.com", PublicBaseURL: "https://feedback.example.com"}, "https://feedback.example.com/changelog#fb_0123456789abcdef"},
		{"no public", config.Config{WorkerURL: "https://api.example.com/"}, "https://api.example.com/changelog#fb_0123456789abcdef"},
		{"invalid public ignored", config.Config{WorkerURL: "https://api.example.com", PublicBaseURL: "feedback.example.com"}, "https://api.example.com/changelog#fb_0123456789abcdef"},
	}
	for _, tc := range cases {
		if got := changelogEntryURL(tc.cfg, "fb_0123456789abcdef"); got != tc.expect {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.expect)
		}
	}
}
