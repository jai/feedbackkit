package main

import (
	"context"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// The Worker offers a claimed message again when the claim's lease runs out with no result: the claim's answer was
// lost, or the result was. A message the runner already queued is not queued again; its result is sent again.
func TestAMessageOfferedTwiceIsHandledOnce(t *testing.T) {
	server := &claimServer{text: "Bigger clock"}
	cfg, wc := server.start(t)
	item := worker.WorkItem{Chat: "fb_1", Message: "m_1", App: "demo", Login: "octocat", Repo: "owner/repo", Role: "owner", First: true, At: messageAt}
	for range 2 {
		claimed, err := wc.Claim(context.Background(), item)
		if err != nil || claimed == nil {
			t.Fatalf("claim: %+v %v", claimed, err)
		}
		if err := handleClaimedWork(context.Background(), cfg, wc, item, claimed); err != nil {
			t.Fatalf("handleClaimedWork: %v", err)
		}
	}
	events, _, err := inbox.ForTarget(cfg.StateDir, inbox.TargetMain).Pending()
	if err != nil || len(events) != 1 {
		t.Fatalf("inbox events = %d (err=%v), want the message once", len(events), err)
	}
	if events[0].Kind != "new_chat" {
		t.Fatalf("event kind = %q, want new_chat", events[0].Kind)
	}
	if server.results != 2 {
		t.Fatalf("results sent = %d, want one for each offer", server.results)
	}
}
