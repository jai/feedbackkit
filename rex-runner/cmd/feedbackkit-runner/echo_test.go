package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func TestEchoNeverSpawnsOrOpensAnIssue(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{StateDir: filepath.Join(root, "state"), RunsDir: filepath.Join(root, "runs")}
	gh := issuestest.NewGitHub(map[string]bool{"example/kit": false})
	judge := &issuestest.Judge{Answers: []issuestest.Answer{
		issuestest.Bug("Save does nothing", "The form stays open", "Settings"), issuestest.MatchAnswer(0, 0),
	}}
	withIssueTracking(t, cfg, gh, judge, time.Now())

	first := worker.WorkItem{App: "e2e", Login: "tester", Chat: "fb_1", Message: "m_1", Repo: "example/kit", First: true, Echo: true}
	followup := first
	followup.First, followup.Message = false, "m_2"
	existing := followup
	existing.Chat, existing.Message = "fb_2", "m_3"
	optOut := first
	optOut.App = "unclaimed"
	ordinaryFollowup := followup
	ordinaryFollowup.Echo, ordinaryFollowup.Message = false, "m_4"
	work := []worker.WorkItem{optOut, first, followup, existing, ordinaryFollowup}
	var sequence []string
	var replies []worker.AgentSidePayload
	texts := map[string]string{"m_1": "Save does nothing", "m_2": "Thanks\n✓", "m_3": ""}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/poll" {
			_ = json.NewEncoder(w).Encode(map[string]any{"work": work})
			return
		}
		var body struct {
			worker.AgentSidePayload
			worker.DeliveryResult
			Message string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode %s: %v", r.URL.Path, err)
		}
		if body.App != "e2e" || body.Login != "tester" {
			t.Errorf("sent work to %s/%s", body.App, body.Login)
		}
		switch r.URL.Path {
		case "/runner/claim":
			sequence = append(sequence, "claim "+body.Message)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": texts[body.Message], "videos": []worker.ClaimVideo{{Index: 0}},
			})
		case "/runner/agent":
			sequence = append(sequence, "reply "+body.Chat)
			replies = append(replies, body.AgentSidePayload)
		case "/runner/result":
			sequence = append(sequence, "result "+body.Message)
			if body.Status != "delivered" || body.How != "echo" || body.Detail != nil {
				t.Errorf("result for %s: %+v", body.Message, body.DeliveryResult)
			}
		default:
			t.Errorf("unexpected Worker request %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	wc := worker.NewClient(srv.URL, "")
	polled, err := wc.Poll(t.Context(), true, "")
	if err != nil {
		t.Fatal(err)
	}
	handlePolledWork(t.Context(), cfg, wc, map[string]bool{"e2e": true}, polled, func() {
		t.Error("echo triggered a coordinator drain")
	})
	srv.Close()
	wantSequence := []string{
		"claim m_1", "reply fb_1", "result m_1",
		"claim m_2", "reply fb_1", "result m_2",
		"claim m_3", "reply fb_2", "result m_3",
	}
	if !slices.Equal(sequence, wantSequence) {
		t.Fatalf("requests = %v, want %v", sequence, wantSequence)
	}

	wantReplies := [][]string{
		{"echo-m_1", "echo: Save does nothing"},
		{"echo-m_1", "echo: Save does nothing", "echo-m_2", "echo: Thanks\n✓"},
		{"echo-m_3", "echo: "},
	}
	for i, side := range replies {
		if side.IsWorking || side.Activity != nil || side.Thread != nil {
			t.Errorf("echo reply announced agent work: %+v", side)
		}
		var actual []string
		for _, message := range side.Messages {
			actual = append(actual, message.ID, message.Text)
			if _, err := time.Parse(time.RFC3339Nano, message.At); err != nil {
				t.Errorf("echo reply has invalid time: %v", err)
			}
		}
		if !slices.Equal(actual, wantReplies[i]) {
			t.Errorf("reply %d = %q, want %q", i, actual, wantReplies[i])
		}
	}

	for _, target := range []inbox.Target{inbox.TargetMain, inbox.TargetOrchestrator} {
		events, _, err := inbox.ForTarget(cfg.StateDir, target).Pending()
		if err != nil || len(events) != 0 {
			t.Errorf("echo touched %s inbox: %+v, %v", target, events, err)
		}
	}
	if _, err := os.Stat(cfg.RunsDir); !os.IsNotExist(err) {
		t.Errorf("echo touched the runs directory: %v", err)
	}
	if len(judge.Prompts) != 0 || len(gh.Issues) != 0 {
		t.Error("echo entered issue tracking")
	}
}

func TestEchoDeliveryRetry(t *testing.T) {
	for _, scenario := range []struct {
		name             string
		firstAgentStatus int
		resultCount      int
	}{
		{"agent reply failed", http.StatusBadGateway, 1},
		{"result failed", http.StatusOK, 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			stateDir := t.TempDir()
			item := worker.WorkItem{App: "e2e", Login: "tester", Chat: "fb_1", Message: "m_1", Echo: true, First: true}
			var attempts []worker.AgentMessage
			results := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runner/agent":
					var side worker.AgentSidePayload
					if err := json.NewDecoder(r.Body).Decode(&side); err != nil || len(side.Messages) != 1 {
						t.Errorf("expected one echo reply, got %+v, %v", side, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					attempts = append(attempts, side.Messages[0])
					if len(attempts) == 1 {
						w.WriteHeader(scenario.firstAgentStatus)
					}
				case "/runner/result":
					results++
					if len(attempts) == 1 {
						w.WriteHeader(http.StatusBadGateway)
					}
				default:
					t.Errorf("unexpected Worker request %s", r.URL.Path)
				}
			}))
			defer srv.Close()

			wc := worker.NewClient(srv.URL, "")
			if err := deliverEcho(t.Context(), stateDir, wc, item, "ping"); err == nil {
				t.Fatal("first delivery should fail")
			}
			if err := deliverEcho(t.Context(), stateDir, wc, item, "ping"); err != nil {
				t.Fatalf("retry delivery: %v", err)
			}
			srv.Close()
			if len(attempts) != 2 || attempts[0] != attempts[1] {
				t.Errorf("retry should carry the same reply: %+v", attempts)
			}
			if results != scenario.resultCount {
				t.Errorf("results = %d, want %d", results, scenario.resultCount)
			}
		})
	}
}

func TestEchoPostsFailedResultWhenWorkerRefusesReply(t *testing.T) {
	for _, scenario := range []struct {
		status int
		detail string
	}{
		{http.StatusBadRequest, "The Worker rejected the echo reply."},
		{http.StatusNotFound, "The chat is gone."},
	} {
		t.Run(http.StatusText(scenario.status), func(t *testing.T) {
			var result worker.DeliveryResult
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runner/agent":
					w.WriteHeader(scenario.status)
				case "/runner/result":
					if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
						t.Errorf("decode result: %v", err)
					}
				default:
					t.Errorf("unexpected Worker request %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			wc := worker.NewClient(srv.URL, "")
			item := worker.WorkItem{App: "e2e", Login: "tester", Chat: "fb_1", Message: "m_1"}
			_ = deliverEcho(t.Context(), t.TempDir(), wc, item, "ping")
			srv.Close()
			if result.Status != "failed" || result.How != "echo" || result.Detail == nil || *result.Detail != scenario.detail {
				t.Errorf("result = %+v, want failed echo with detail %q", result, scenario.detail)
			}
		})
	}
}
