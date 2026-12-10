package rex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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

// The lines `rex events -s <session> --json` writes, read through the stream itself.
func TestTheStreamReadsRexsEvents(t *testing.T) {
	wrap := func(event string) string {
		return `{"type":"session_event","payload":{"session_id":"session:1","event":` + event + `}}`
	}
	status := func(name, payload string) string {
		return `{"type":"block_event","payload":{"block_id":"block:1","creator_name":"terminal","name":"` + name + `","payload":` + payload + `}}`
	}
	lines := []string{
		wrap(`{"type":"client_connected","payload":{"client_id":"client:1","connected_at":"2026-12-10T15:50:01.701802+07:00"}}`),
		wrap(status("program_status_changed", `{"id":"","record":{"state":"working","app":"claude-code","msg":"Running tests","updated_at":"2026-12-10T15:43:38.371859+07:00","owner":{"pid":1,"name":"2.1.341"}},"reason":"report"}`)),
		wrap(status("program_status_changed", `{"id":"b1","record":{"state":"working","title":"Wait 25 minutes"},"reason":"report"}`)),
		wrap(status("program_status_removed", `{"ids":["b1"],"reason":"clear"}`)),
		wrap(status("program_resume_changed", `{"id":"","reason":"report"}`)),
		"not json",
		`{"type":"session_event","payload":null}`,
		`{"event":` + status("program_status_changed", `{"record":{"state":"blocked","kind":"question"}}`) + `}`,
		wrap(status("program_status_removed", `{"ids":["b1",""],"reason":"exit"}`)),
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "events"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "rex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat \"$(dirname \"$0\")/events\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var got []ProgramStatusEvent
	if err := NewClient(bin).StreamProgramStatus(context.Background(), "session:1", func(ev ProgramStatusEvent) { got = append(got, ev) }); err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 && !got[0].UpdatedAt.Equal(time.Date(2026, 12, 10, 8, 43, 38, 371859000, time.UTC)) {
		t.Fatalf("updated at %v", got[0].UpdatedAt)
	}
	for i := range got {
		got[i].UpdatedAt = time.Time{}
	}
	want := []ProgramStatusEvent{
		{BlockID: "block:1", State: "working", App: "claude-code", Msg: "Running tests"},
		{BlockID: "block:1", ID: "b1", State: "working", Title: "Wait 25 minutes"},
		{BlockID: "block:1", State: "blocked", Kind: "question"},
		{BlockID: "block:1", State: "clear"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}
