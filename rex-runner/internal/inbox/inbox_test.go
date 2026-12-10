package inbox

import (
	"strings"
	"testing"
)

func TestInboxFIFOAppendPendingAckAndFormat(t *testing.T) {
	q := New(t.TempDir())
	if _, err := q.Append(Event{Kind: "spawned", ChatID: "fb-aaa", App: "prhub", Summary: "Started tab"}); err != nil {
		t.Fatalf("append 1: %v", err)
	}
	if _, err := q.Append(Event{Kind: "builder_update", ChatID: "fb-aaa", Status: "done", Summary: "CI green", PR: "#42"}); err != nil {
		t.Fatalf("append 2: %v", err)
	}

	pending, cursor, err := q.Pending()
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 2 || cursor != 2 {
		t.Fatalf("got %d pending, cursor=%d", len(pending), cursor)
	}
	formatted := FormatBatch(pending)
	if !strings.Contains(formatted, "[feedbackkit-runner inbox: 2 event(s)]") || !strings.Contains(formatted, "pr=#42") {
		t.Fatalf("unexpected formatted batch:\n%s", formatted)
	}

	if err := q.Ack(cursor); err != nil {
		t.Fatalf("ack: %v", err)
	}
	pending, _, err = q.Pending()
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending after ack, got %d (err=%v)", len(pending), err)
	}

	if _, err := q.Append(Event{Kind: "builder_blocked", ChatID: "fb-bbb", Summary: "Need approval"}); err != nil {
		t.Fatalf("append 3: %v", err)
	}
	pending, cursor, err = q.Pending()
	if err != nil || len(pending) != 1 || cursor != 3 || pending[0].ChatID != "fb-bbb" {
		t.Fatalf("unexpected post-ack pending: %+v cursor=%d err=%v", pending, cursor, err)
	}
}

func TestRouteAndDualTargetIsolation(t *testing.T) {
	// 2-layer mode routes every event kind to TargetMain.
	for _, kind := range []string{"new_chat", "user_reply", "orchestrator_report", "main_brief", "spawned", "builder_update", "builder_blocked", "reap_notice"} {
		if got := Route(false, kind); got != TargetMain {
			t.Fatalf("2-layer Route(%q) = %q, want %q", kind, got, TargetMain)
		}
	}
	// 3-layer mode isolates user/handback traffic on TargetMain and builder/delegation traffic on TargetOrchestrator.
	for _, kind := range []string{"new_chat", "user_reply", "orchestrator_report"} {
		if got := Route(true, kind); got != TargetMain {
			t.Fatalf("3-layer Route(%q) = %q, want %q", kind, got, TargetMain)
		}
	}
	for _, kind := range []string{"main_brief", "spawned", "builder_update", "builder_blocked", "reap_notice"} {
		if got := Route(true, kind); got != TargetOrchestrator {
			t.Fatalf("3-layer Route(%q) = %q, want %q", kind, got, TargetOrchestrator)
		}
	}

	dir := t.TempDir()
	mainQ := ForTarget(dir, TargetMain)
	orchQ := ForTarget(dir, TargetOrchestrator)

	if _, err := mainQ.Append(Event{Kind: "new_chat", ChatID: "fb-1", Summary: "Hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := orchQ.Append(Event{Kind: "main_brief", ChatID: "fb-1", Summary: "Build feature"}); err != nil {
		t.Fatal(err)
	}
	if _, err := orchQ.Append(Event{Kind: "builder_update", ChatID: "fb-1", Status: "done", Summary: "Tests green"}); err != nil {
		t.Fatal(err)
	}

	mainPending, mainCursor, err := mainQ.Pending()
	if err != nil || len(mainPending) != 1 || mainPending[0].Kind != "new_chat" {
		t.Fatalf("main pending = %+v err=%v", mainPending, err)
	}
	orchPending, orchCursor, err := orchQ.Pending()
	if err != nil || len(orchPending) != 2 || orchPending[0].Kind != "main_brief" || orchPending[1].Kind != "builder_update" {
		t.Fatalf("orch pending = %+v err=%v", orchPending, err)
	}

	orchFormatted := FormatBatchFor(TargetOrchestrator, orchPending)
	if !strings.Contains(orchFormatted, "[feedbackkit-runner orchestrator inbox: 2 event(s)]") {
		t.Fatalf("unexpected orchestrator header:\n%s", orchFormatted)
	}

	// Acking main does not affect orchestrator cursor.
	if err := mainQ.Ack(mainCursor); err != nil {
		t.Fatal(err)
	}
	if rem, _, _ := mainQ.Pending(); len(rem) != 0 {
		t.Fatalf("expected 0 main pending after ack, got %d", len(rem))
	}
	if rem, _, _ := orchQ.Pending(); len(rem) != 2 {
		t.Fatalf("expected orchestrator pending untouched after main ack, got %d", len(rem))
	}
	if err := orchQ.Ack(orchCursor); err != nil {
		t.Fatal(err)
	}
	if rem, _, _ := orchQ.Pending(); len(rem) != 0 {
		t.Fatalf("expected 0 orchestrator pending after ack, got %d", len(rem))
	}
}

// A batch is typed into a terminal, which acts on control characters.
func TestAMessagesControlCharactersAreNotTyped(t *testing.T) {
	batch := FormatBatch([]Event{{Kind: "user_reply", Summary: "start", Message: "one\x1b[201~\r\ntwo\x03\tthree\x15\u009bend"}})
	if want := "   | one[201~\n   | two    threeend"; !strings.HasSuffix(batch, want) {
		t.Fatalf("batch = %q, want it to end in %q", batch, want)
	}
}
