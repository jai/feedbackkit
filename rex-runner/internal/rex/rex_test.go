package rex

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParseProgramStatusEvent(t *testing.T) {
	line := []byte(`{"event":{"type":"block_event","payload":{"block_id":"block:123","name":"program_status_changed","payload":{"record":{"state":"blocked","kind":"question","app":"antigravity","title":"Deploy check","msg":"Approve deploy?","updated_at":"2026-12-05T01:30:00Z"}}}}}`)
	ev, ok := ParseProgramStatusEvent(line)
	if !ok {
		t.Fatalf("expected parse ok")
	}
	if ev.BlockID != "block:123" || ev.State != "blocked" || ev.Kind != "question" || ev.App != "antigravity" || ev.Title != "Deploy check" || ev.Msg != "Approve deploy?" || ev.UpdatedAt.IsZero() {
		t.Fatalf("unexpected parsed event: %+v", ev)
	}

	other := []byte(`{"event":{"type":"block_event","payload":{"block_id":"block:123","name":"bell","payload":{}}}}`)
	if _, ok := ParseProgramStatusEvent(other); ok {
		t.Fatalf("expected non-status event to be ignored")
	}
}

func TestBlockCallHelpersAndNotFound(t *testing.T) {
	c := &Client{
		Bin: "rex",
		Exec: func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
			method := args[len(args)-1]
			switch method {
			case "program_status":
				return []byte(`{"records":[{"state":"working","app":"demo","title":"Build","msg":"Running tests","updated_at":"2026-12-05T01:30:00Z"}]}`), nil
			case "title":
				return []byte(`{"title":"Fix login timeout"}`), nil
			case "process":
				return []byte(`{"last_exit":{"exit_code":1,"error":"exit status 1"}}`), nil
			default:
				return nil, errors.New("unexpected method")
			}
		},
	}

	recs, err := c.ProgramStatus(context.Background(), "s1", "b1")
	if err != nil || len(recs) != 1 || recs[0].State != "working" || recs[0].Title != "Build" || recs[0].Msg != "Running tests" {
		t.Fatalf("ProgramStatus: recs=%+v err=%v", recs, err)
	}
	title, err := c.BlockTitle(context.Background(), "s1", "b1")
	if err != nil || title != "Fix login timeout" {
		t.Fatalf("BlockTitle: title=%q err=%v", title, err)
	}
	proc, err := c.BlockProcess(context.Background(), "s1", "b1")
	if err != nil || proc.LastExit == nil || proc.LastExit.ExitCode != 1 {
		t.Fatalf("BlockProcess: proc=%+v err=%v", proc, err)
	}
	if !IsBlockNotFound(errors.New(`rex capture: exit status 1 (Error: block target "block:1" not found)`)) {
		t.Fatal("expected IsBlockNotFound=true")
	}
	if IsBlockNotFound(errors.New("connection refused")) {
		t.Fatal("expected IsBlockNotFound=false for transient error")
	}
}

func TestSendPromptCallsSendAndReturn(t *testing.T) {
	var calls [][]string
	c := &Client{
		Bin: "rex",
		Exec: func(_ context.Context, _ []byte, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			return nil, nil
		},
	}
	if err := c.SendPrompt(context.Background(), "session:1", "block:2", "hello"); err != nil {
		t.Fatalf("send prompt: %v", err)
	}
	want := [][]string{
		{"rex", "send", "-s", "session:1", "-b", "block:2"},
		{"rex", "send-key", "-s", "session:1", "-b", "block:2", "enter"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %#v, want %#v", calls, want)
	}
}

func TestDialogMarker(t *testing.T) {
	prompt := "some answer\n\n> \n  ? for shortcuts\n"
	if got := DialogMarker(prompt); got != "" {
		t.Fatalf("plain prompt: got %q", got)
	}
	dialog := "some answer\n\n Compact the conversation?\n > 1. Yes\n   2. No\n\n Enter to confirm · Esc not now\n"
	if got := DialogMarker(dialog); got == "" {
		t.Fatal("dialog footer not detected")
	}
	quoted := "the dialog said Esc not now\n" + strings.Repeat("more talk\n", 8) + "> \n"
	if got := DialogMarker(quoted); got != "" {
		t.Fatalf("words above the footer: got %q", got)
	}
}

// The agent's own status has an empty id; each background task's has its own.
func TestAStatusEventSaysWhoseItIs(t *testing.T) {
	line := `{"event":{"type":"block_event","payload":{"block_id":"block:1","name":"program_status_changed","payload":{"id":%q,"record":{"state":"working","msg":"1 shell still running"}}}}}`
	for _, id := range []string{"", "b4f43i2o6"} {
		ev, ok := ParseProgramStatusEvent(fmt.Appendf(nil, line, id))
		if !ok || ev.ID != id || ev.Msg != "1 shell still running" {
			t.Fatalf("id %q: %+v %v", id, ev, ok)
		}
	}
}
