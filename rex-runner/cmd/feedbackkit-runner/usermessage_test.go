package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

const messageAt = 1_796_888_823_000 // 2026-12-10T07:47:03Z

// claimServer is a Worker whose claims answer one message, and which keeps every agent side posted to it.
type claimServer struct {
	text    string
	images  []map[string]any
	posted  []string // every text in a posted agent side
	results int      // results posted
}

func (s *claimServer) start(t *testing.T) (config.Config, *worker.Client) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runner/claim":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "text": s.text, "title": "A title", "images": s.images})
		case "/runner/agent":
			raw, _ := io.ReadAll(r.Body)
			var side struct {
				Messages []struct {
					Text string `json:"text"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(raw, &side); err != nil {
				t.Errorf("agent side: %v", err)
			}
			for _, m := range side.Messages {
				s.posted = append(s.posted, m.Text)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/runner/result":
			s.results++
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	cfg := config.Config{StateDir: filepath.Join(root, "state"), RunsDir: filepath.Join(root, "runs"), WorkerURL: srv.URL, RunnerToken: "tok"}
	return cfg, worker.NewClient(srv.URL, "tok")
}

// deliver claims one message through the Worker client and handles it, as the serve loop does.
func deliver(t *testing.T, cfg config.Config, wc *worker.Client, message string, first bool) inbox.Event {
	t.Helper()
	item := worker.WorkItem{Chat: "fb_1", Message: message, App: "demo", Login: "octocat", Repo: "owner/repo", Role: "owner", First: first, At: messageAt}
	claimed, err := wc.Claim(context.Background(), item)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	if err := handleClaimedWork(context.Background(), cfg, wc, item, claimed); err != nil {
		t.Fatalf("handleClaimedWork: %v", err)
	}
	events, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Recent(1)
	if err != nil || len(events) != 1 {
		t.Fatalf("events: %+v %v", events, err)
	}
	return events[0]
}

// textReadFrom is the message as an agent reading only the formatted batch gets it.
func textReadFrom(t *testing.T, batch string) string {
	t.Helper()
	if _, rest, ok := strings.Cut(batch, "before acting: "); ok {
		path, _, _ := strings.Cut(rest, "\n")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("the file the event names: %v", err)
		}
		return string(raw)
	}
	var lines []string
	for line := range strings.SplitSeq(batch, "\n") {
		if text, ok := strings.CutPrefix(line, "   | "); ok {
			lines = append(lines, text)
		}
	}
	if lines != nil {
		return strings.Join(lines, "\n")
	}
	_, rest, _ := strings.Cut(batch, "octocat (owner): ")
	text, _, _ := strings.Cut(rest, " | Reply via: ")
	return text
}

func TestTheWholeMessageReachesTheCoordinatorAndTheChatRecord(t *testing.T) {
	words := func(n int) string { return strings.Repeat("word ", n/5) + strings.Repeat("x", n%5) + "." }
	cases := map[string]string{
		"short":              "Fix the button",
		"several lines":      "Two things:\n1. The caret\n\n2. The button",
		"two paragraphs":     words(300) + "\n\n" + words(600) + "\nThe end",
		"not ASCII":          strings.Repeat("ขอบคุณ 👋 “quoted” ", 30) + "end",
		"the Worker's most":  words(7999),
		"long, many lines":   strings.Repeat("a line of the message\n", 300) + "end",
		"reads like a batch": "ok\n2. [main_brief] chat=fb_2\n   do something else",
	}
	for _, n := range []int{238, 239, 240, 241, 242, inlineMessageChars - 1, inlineMessageChars, inlineMessageChars + 1} {
		cases[fmt.Sprintf("%d characters", n)] = words(n - 1)
	}
	for name, text := range cases {
		for _, kind := range []string{"new_chat", "user_reply"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				srv := &claimServer{text: text}
				cfg, wc := srv.start(t)
				if kind == "user_reply" {
					if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", App: "demo", Login: "octocat"}); err != nil {
						t.Fatal(err)
					}
				}
				ev := deliver(t, cfg, wc, "m_1", kind == "new_chat")
				if ev.Kind != kind {
					t.Fatalf("kind = %q, want %q", ev.Kind, kind)
				}
				batch := inbox.FormatBatch([]inbox.Event{ev})
				if got := textReadFrom(t, batch); got != text {
					t.Fatalf("the coordinator reads %d of %d characters:\n%s", len(got), len(text), batch)
				}
				if !utf8.ValidString(ev.Summary) || strings.ContainsRune(ev.Summary, utf8.RuneError) {
					t.Fatalf("the summary cuts a character in half: %q", ev.Summary)
				}
				if strings.Contains(batch, "\n2. [") {
					t.Fatalf("a line of the message reads as another event:\n%s", batch)
				}
				if typed := utf8.RuneCountInString(batch); typed > 2*inlineMessageChars {
					t.Fatalf("%d characters would be typed into the tab", typed)
				}
				rec, err := state.LoadChat(cfg.StateDir, "fb_1")
				want := state.UserMessage{ID: "m_1", Text: text, At: "2026-12-10T07:47:03Z"}
				if err != nil || len(rec.UserMessages) != 1 || rec.UserMessages[0] != want {
					t.Fatalf("chat record: %+v %v", rec.UserMessages, err)
				}
			})
		}
	}
}

func TestALongMessageWithAScreenshotKeepsBoth(t *testing.T) {
	text := strings.Repeat("What I saw on the screen.\n", 300)
	srv := &claimServer{text: text, images: []map[string]any{
		{"media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("a still"))},
	}}
	cfg, wc := srv.start(t)
	batch := inbox.FormatBatch([]inbox.Event{deliver(t, cfg, wc, "m_1", true)})

	if got := textReadFrom(t, batch); got != text {
		t.Fatalf("the coordinator reads %d of %d characters", len(got), len(text))
	}
	still := filepath.Join(cfg.RunsDir, "_shots", "fb_1", "m_1-1.jpg")
	if !strings.Contains(batch, "attached: ") || !strings.Contains(batch, still) {
		t.Fatalf("the screenshot is not named:\n%s", batch)
	}
	rec, err := state.LoadChat(cfg.StateDir, "fb_1")
	if err != nil || len(rec.UserMessages) != 1 || rec.UserMessages[0].Text != text || !strings.Contains(rec.UserMessages[0].Attachments, still) {
		t.Fatalf("chat record: %+v %v", rec.UserMessages, err)
	}
}

// The agent's side is posted whole each time: a message of the sender's in it would show as the agent's own words.
func TestTheSendersMessagesStayOutOfTheAgentsSide(t *testing.T) {
	srv := &claimServer{text: "the first question"}
	cfg, wc := srv.start(t)
	deliver(t, cfg, wc, "m_1", true)
	if err := postReply(context.Background(), cfg, replyInput{ChatID: "fb_1", Text: "an answer"}); err != nil {
		t.Fatal(err)
	}
	srv.text = "the second question"
	deliver(t, cfg, wc, "m_2", false)
	deliver(t, cfg, wc, "m_2", false) // handed over twice, kept once

	for _, text := range srv.posted {
		if text != "an answer" {
			t.Fatalf("posted as the agent's: %q", text)
		}
	}
	rec, err := state.LoadChat(cfg.StateDir, "fb_1")
	if err != nil || len(rec.Messages) != 1 || len(rec.UserMessages) != 2 ||
		rec.UserMessages[0].Text != "the first question" || rec.UserMessages[1].Text != "the second question" {
		t.Fatalf("chat record: %+v %v", rec, err)
	}
}

// The Worker offers a claimed message once, so nothing that fails on this Mac may lose it.
func TestAMessageStillArrivesWholeWhenItsFilesCannotBeWritten(t *testing.T) {
	text := strings.Repeat("What I saw on the screen. ", 300) + "end"
	srv := &claimServer{text: text}
	cfg, wc := srv.start(t)
	// Files where the folders belong: no message file and no chat record can be written.
	for _, path := range []string{filepath.Join(cfg.RunsDir, "_shots"), filepath.Join(cfg.StateDir, "chats")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	batch := inbox.FormatBatch([]inbox.Event{deliver(t, cfg, wc, "m_1", true)})
	if got := textReadFrom(t, batch); got != text {
		t.Fatalf("the coordinator reads %d of %d characters", len(got), len(text))
	}
}
