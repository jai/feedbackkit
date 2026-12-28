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

// replyServer answers `/runner/agent` and keeps each side it was sent.
func replyServer(t *testing.T) (config.Config, *[]map[string]any) {
	t.Helper()
	posts := &[]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runner/agent" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("agent side is not JSON: %v", err)
		}
		*posts = append(*posts, body)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return config.Config{StateDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "tok"}, posts
}

func TestReplyAskMarksAnOpenQuestionUntilTheNextReply(t *testing.T) {
	cfg, posts := replyServer(t)
	ctx := context.Background()
	asks := func(chat string) bool {
		t.Helper()
		rec, err := state.LoadChat(cfg.StateDir, chat)
		if err != nil {
			t.Fatal(err)
		}
		return rec.Asks
	}

	args := []string{"--chat", "fb_1", "--app", "prhub", "--login", "jai"}
	if err := cmdReply(ctx, cfg, append(args, "--text", "Which screen?", "--ask")); err != nil {
		t.Fatal(err)
	}
	if got := (*posts)[0]; got["asks"] != true || got["isWorking"] != false {
		t.Fatalf("a question: %v", got)
	}
	if !asks("fb_1") {
		t.Fatal("the chat record keeps the open question")
	}

	// A builder keeps working while its question is open.
	if err := cmdReply(ctx, cfg, []string{"--chat", "fb_1", "--text", "And which colour?", "--ask", "--working", "--activity", "Building"}); err != nil {
		t.Fatal(err)
	}
	if got := (*posts)[1]; got["asks"] != true || got["isWorking"] != true || got["activity"] != "Building" {
		t.Fatalf("a question while working: %v", got)
	}

	// The latest reply decides: one without --ask takes the question back.
	if err := cmdReply(ctx, cfg, []string{"--chat", "fb_1", "--text", "Never mind, done."}); err != nil {
		t.Fatal(err)
	}
	got := (*posts)[2]
	if _, sent := got["asks"]; sent {
		t.Fatalf("a reply without --ask sends no asks: %v", got)
	}
	if len(got["messages"].([]any)) != 3 {
		t.Fatalf("every message so far is resent: %v", got)
	}
	if asks("fb_1") {
		t.Fatal("the chat record no longer asks")
	}
}

func TestReplyTitleSetsNormalizedTitleWithoutResendingWhenOmitted(t *testing.T) {
	cfg, posts := replyServer(t)
	ctx := context.Background()

	args := []string{"--chat", "fb_2", "--app", "notes", "--login", "octocat", "--title", "  Increase sync\n  button tap target  ", "--working", "--activity", "Building"}
	if err := cmdReply(ctx, cfg, args); err != nil {
		t.Fatal(err)
	}
	if got := (*posts)[0]; got["title"] != "Increase sync button tap target" {
		t.Fatalf("expected normalized title, got: %v", got)
	}
	rec, err := state.LoadChat(cfg.StateDir, "fb_2")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Title != "Increase sync button tap target" {
		t.Fatalf("chat record did not store title: %q", rec.Title)
	}

	// Follow-up reply without --title omits title so Worker keeps the stored title.
	if err := cmdReply(ctx, cfg, []string{"--chat", "fb_2", "--text", "Done."}); err != nil {
		t.Fatal(err)
	}
	if _, sent := (*posts)[1]["title"]; sent {
		t.Fatalf("follow-up without --title should omit title: %v", (*posts)[1])
	}
}

// titleServer answers `/runner/agent` as the Worker does since titles are set once: with the name as it stands.
func titleServer(t *testing.T, answer func(body map[string]any) (title, setBy string)) (config.Config, *[]map[string]any) {
	t.Helper()
	posts := &[]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("agent side is not JSON: %v", err)
		}
		*posts = append(*posts, body)
		title, setBy := answer(body)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "title": title, "title_set_by": setBy})
	}))
	t.Cleanup(srv.Close)
	return config.Config{StateDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "tok"}, posts
}

func TestReplyRenameFlagsSendTheirIntentAndTheRecordKeepsTheWorkersName(t *testing.T) {
	cfg, posts := titleServer(t, func(map[string]any) (string, string) { return "First name", "agent" })
	ctx := context.Background()
	base := []string{"--chat", "fb_3", "--app", "notes", "--login", "octocat"}

	cases := []struct {
		flags  []string
		intent any
	}{
		{[]string{"--title", "First name"}, nil},
		{[]string{"--title", "Second name"}, nil},
		{[]string{"--title", "Renamed", "--rename"}, "rename"},
		{[]string{"--title", "Asked for", "--rename-by-user-request"}, "rename_by_user_request"},
	}
	for i, c := range cases {
		if err := cmdReply(ctx, cfg, append(append([]string{}, base...), c.flags...)); err != nil {
			t.Fatal(err)
		}
		if got := (*posts)[i]["title_intent"]; got != c.intent {
			t.Fatalf("%v: title_intent %v, want %v", c.flags, got, c.intent)
		}
		rec, err := state.LoadChat(cfg.StateDir, "fb_3")
		if err != nil {
			t.Fatal(err)
		}
		if rec.Title != "First name" {
			t.Fatalf("%v: the record keeps the Worker's name, got %q", c.flags, rec.Title)
		}
	}
}

func TestTitleIntentOfIsDecidedForEveryFlagCombination(t *testing.T) {
	for _, title := range []string{"", "  ", "A name"} {
		for _, rename := range []bool{false, true} {
			for _, byUser := range []bool{false, true} {
				intent, err := titleIntentOf(title, rename, byUser)
				hasTitle := title != "" && title != "  "
				switch {
				case rename && byUser:
					if err == nil {
						t.Fatalf("%q rename+byUser: want an error", title)
					}
				case (rename || byUser) && !hasTitle:
					if err == nil {
						t.Fatalf("%q rename=%v byUser=%v: a rename needs a title", title, rename, byUser)
					}
				case byUser:
					if err != nil || intent != "rename_by_user_request" {
						t.Fatalf("%q byUser: %q %v", title, intent, err)
					}
				case rename:
					if err != nil || intent != "rename" {
						t.Fatalf("%q rename: %q %v", title, intent, err)
					}
				default:
					if err != nil || intent != "" {
						t.Fatalf("%q plain: %q %v", title, intent, err)
					}
				}
			}
		}
	}
}

func TestIssue99ReplyRejectsFollowupCommitWithoutChangingLocalParent(t *testing.T) {
	const parent = "fb_0123456789abcdef"
	sha := strings.Repeat("b", 40)
	oldGH := ghAPI
	defer func() { ghAPI = oldGH }()
	ghAPI = func(repo, path string) ([]byte, error) {
		return []byte(`{"sha":"` + sha + `","html_url":"https://github.com/acme/notes/commit/` + sha + `","commit":{"message":"Lint"}}`), nil
	}
	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runner/agent" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var payload struct {
			Chat    string  `json:"chat"`
			Shipped shipped `json:"shipped"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Chat != parent ||
			len(payload.Shipped.Commits) != 1 || payload.Shipped.Commits[0].SHA != sha {
			t.Errorf("expected the full SHA for the parent reply: %+v, %v", payload, err)
		}
		attempts++
		if attempts == 1 {
			http.Error(w, "temporary failure", http.StatusBadGateway)
			return
		}
		http.Error(w, `{"error":"Commit belongs to a follow-up."}`, http.StatusConflict)
	}))
	defer srv.Close()
	cfg := config.Config{StateDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "tok"}
	original := state.ChatRecord{
		ChatID: parent, App: "notes", Login: "test", Shipped: json.RawMessage(`{"commits":[],"prs":[]}`),
	}
	if err := state.SaveChat(cfg.StateDir, original); err != nil {
		t.Fatal(err)
	}
	before, err := state.LoadChat(cfg.StateDir, parent)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--chat", parent, "--ships", "acme/notes@" + sha[:8], "--text", "Shipped"}
	if err := cmdReply(context.Background(), cfg, args); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("expected temporary error, got %v", err)
	}
	err = cmdReply(context.Background(), cfg, args)
	if err == nil || !strings.Contains(err.Error(), "follow-up") {
		t.Fatalf("expected follow-up conflict, got %v", err)
	}
	stored, err := state.LoadChat(cfg.StateDir, parent)
	if err != nil || string(stored.Shipped) != string(before.Shipped) || len(stored.Messages) != 0 {
		t.Fatalf("rejected reply modified local parent: %+v, %v", stored, err)
	}
}
