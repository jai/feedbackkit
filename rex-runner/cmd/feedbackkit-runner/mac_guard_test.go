package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestFeedbackKit106GuardOptIn(t *testing.T) {
	repos, err := macGuardRepos("")
	if err != nil || len(repos) != 0 {
		t.Fatalf("default guard must be off: %v %v", repos, err)
	}
	repos, err = macGuardRepos("org/one, org/two,org/one")
	if err != nil || !slices.Equal(repos, []string{"org/one", "org/two"}) {
		t.Fatalf("unexpected guard scope: %v %v", repos, err)
	}
	if _, err := macGuardRepos("org/one,*"); err == nil {
		t.Fatal("wildcard must not enable cancellation")
	}
}

func TestFeedbackKit106NoticeWaitsForTheRightBuilder(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir()}
	m := state.RunManifest{Dir: t.TempDir(), ChatID: "builder", Repo: "org/app", Branch: "builder", Status: state.StatusActive, RexSessionID: "sess-1", RexBlockID: "blk-main"}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	other := m
	other.Dir = t.TempDir()
	other.Repo = "org/other"
	c := lanes.Cancellation{ID: 42, Branch: "ci/builder-head", Reason: "release run 17 is queued"}
	if err := queueMacNotice(cfg, []state.RunManifest{other, m}, m.Repo, c); err != nil {
		t.Fatal(err)
	}
	if pendingCount(t, macNoticeQueue(other)) != 0 || pendingCount(t, macNoticeQueue(m)) != 1 {
		t.Fatal("notice must go to the matching builder only")
	}
	pane := &deliveryRex{foreground: claudeFG, lastExit: "null", status: []rex.ProgramStatusRecord{{ID: "agent", State: "working"}}}
	ctx := context.Background()
	if err := drainMacNotices(ctx, cfg, pane.client(), m); err != nil {
		t.Fatal(err)
	}
	if pane.enters != 0 || pendingCount(t, macNoticeQueue(m)) != 1 {
		t.Fatal("busy builder must keep the notice queued")
	}
	pane.status = nil
	pane.onSend = func() {
		pane.status = []rex.ProgramStatusRecord{{ID: "agent", State: "working", UpdatedAt: deliveryNow().Add(time.Second)}}
	}
	if err := drainMacNotices(ctx, cfg, pane.client(), m); err != nil {
		t.Fatal(err)
	}
	if pane.enters != 1 || len(pane.sends) != 1 || !strings.Contains(pane.sends[0], "run 42") || !strings.Contains(pane.sends[0], c.Reason) {
		t.Fatalf("missing builder notice: %v", pane.sends)
	}
}
