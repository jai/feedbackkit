package inbox

import (
	"fmt"
	"os"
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

// Power lost mid-append leaves a partial last line. The next append starts on a line of its own, so only the partial
// event is lost; once everything is acked, the file keeps only the last events Recent shows.
func TestATruncatedLineCostsOnlyItselfAndAFullAckCompacts(t *testing.T) {
	q := New(t.TempDir())
	for i := range 30 {
		if _, err := q.Append(Event{Kind: "builder_update", ChatID: fmt.Sprintf("fb-%02d", i), Summary: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(q.logPath(), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":"ev-cut","kind":"user_re`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := q.Append(Event{Kind: "user_reply", ChatID: "fb-new", Summary: "after the cut"}); err != nil {
		t.Fatal(err)
	}

	pending, next, err := q.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 31 || pending[0].ChatID != "fb-00" || pending[29].ChatID != "fb-29" || pending[30].ChatID != "fb-new" {
		t.Fatalf("pending = %d events, want the 30 old ones and the new one", len(pending))
	}

	if err := q.Ack(next); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(q.logPath())
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(raw), "\n"); lines != 20 {
		t.Fatalf("after a full ack the log holds %d lines, want the last 20", lines)
	}
	if rem, _, _ := q.Pending(); len(rem) != 0 {
		t.Fatalf("pending after a full ack and compaction = %d, want 0", len(rem))
	}
	recent, err := q.Recent(20)
	if err != nil || len(recent) != 20 || recent[19].ChatID != "fb-new" {
		t.Fatalf("recent after compaction = %d events (err=%v), want the last 20", len(recent), err)
	}

	// An ack of a line count from before the compaction changes nothing: a new event stays pending.
	if _, err := q.Append(Event{Kind: "user_reply", ChatID: "fb-later", Summary: "later"}); err != nil {
		t.Fatal(err)
	}
	if err := q.Ack(next); err != nil {
		t.Fatal(err)
	}
	if rem, after, _ := q.Pending(); len(rem) != 1 || rem[0].ChatID != "fb-later" || after != next+1 {
		t.Fatalf("pending after a stale ack = %+v (next %d), want fb-later at %d", rem, after, next+1)
	}
}

// A compaction writes the cursor first, then the log. A crash between the two leaves the old log: the cursor names the
// first event the compaction kept, so the events before it count as compacted and none is delivered again.
func TestACrashBeforeTheCompactedLogIsWrittenRepeatsNothing(t *testing.T) {
	q := New(t.TempDir())
	for i := range 30 {
		if _, err := q.Append(Event{ID: fmt.Sprintf("ev-%02d", i), Kind: "builder_update", Summary: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.ReadFile(q.logPath())
	if err != nil {
		t.Fatal(err)
	}
	_, next, _ := q.Pending()
	if err := q.Ack(next); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(q.logPath(), old, 0o600); err != nil { // the rewrite never happened
		t.Fatal(err)
	}
	if rem, after, _ := q.Pending(); len(rem) != 0 || after != next {
		t.Fatalf("pending after the crash = %d events (next %d), want none at %d", len(rem), after, next)
	}
	if _, err := q.Append(Event{ID: "ev-new", Kind: "user_reply", Summary: "after"}); err != nil {
		t.Fatal(err)
	}
	if rem, _, _ := q.Pending(); len(rem) != 1 || rem[0].ID != "ev-new" {
		t.Fatalf("pending = %+v, want only ev-new", rem)
	}
	if recent, _ := q.Recent(50); len(recent) != 21 || recent[0].ID != "ev-10" {
		t.Fatalf("recent = %d events from %v, want the 21 from ev-10", len(recent), recent)
	}
}

// A compaction keeps each kept line as it was written, with fields this version does not know.
func TestACompactionKeepsLinesAsWritten(t *testing.T) {
	q := New(t.TempDir())
	line := `{"id":"ev-future","kind":"user_reply","summary":"x","created_at":"2026-12-11T00:00:00Z","from_later":true}`
	for i := range 25 {
		if _, err := q.Append(Event{ID: fmt.Sprintf("ev-%02d", i), Kind: "builder_update"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(q.logPath(), append(must(os.ReadFile(q.logPath())), line+"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	_, next, _ := q.Pending()
	if err := q.Ack(next); err != nil {
		t.Fatal(err)
	}
	if raw := string(must(os.ReadFile(q.logPath()))); !strings.HasSuffix(raw, line+"\n") {
		t.Fatalf("compacted log does not end in the line as written:\n%s", raw)
	}
}

func must(raw []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return raw
}
