package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/rex"
)

func TestOrchestratorThreadFromRexResume(t *testing.T) {
	const id = "d9c1739a-bc46-4d45-a01e-bed51ab5b33f"
	for _, tc := range []struct {
		program string
		args    []string
		thread  string
	}{
		{"claude-switch", []string{"claude-switch", "resume", id, "--next"}, "claude-code:" + id},
		{"claude", []string{"claude", "--resume", id}, "claude-code:" + id},
		{"antigravity", []string{"antigravity", "--conversation=" + id}, "antigravity:" + id},
		{"claude", []string{"claude", "--session-id", id}, ""},
	} {
		records := []rex.ProgramResumeRecord{
			{Program: "claude", Command: []string{"claude", "--resume", "fbf8bbb7-e73b-4f21-882d-32925dfdb705"}, Chosen: false, Trusted: true},
			{Program: tc.program, Command: tc.args, Chosen: true, Trusted: true},
		}
		if got := orchestratorThread(records); got != tc.thread {
			t.Errorf("%q: got %q, want %q", tc.args, got, tc.thread)
		}
	}
}

func TestOrchestratorPublishesAddressOnceAndSkipsAbsentHost(t *testing.T) {
	const id = "d9c1739a-bc46-4d45-a01e-bed51ab5b33f"
	var reads int
	rc := &rex.Client{
		Bin: "rex",
		Exec: func(context.Context, []byte, string, ...string) ([]byte, error) {
			reads++
			return []byte(`{"records":[{"program":"claude","command":["claude","--resume","` + id + `"],"chosen":true,"trusted":true}]}`), nil
		},
	}
	logPath := filepath.Join(t.TempDir(), "published")
	cfg := config.Config{OrchestratorAddressCommand: []string{
		"/bin/sh", "-c", `printf '%s\n' "$2" >> "$1"`, "publisher", logPath,
	}}
	var sync orchestratorAddressSync
	tab := rex.CreatedWindow{BlockID: "block:test"}
	if err := sync.sync(context.Background(), cfg, rc, tab); err != nil || reads != 0 {
		t.Fatalf("absent host: reads=%d err=%v", reads, err)
	}

	cfg.OrchestratorAddressHost = "example-host"
	for range 2 {
		if err := sync.sync(context.Background(), cfg, rc, tab); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(logPath)
	want := "thread:example-host/claude-code:" + id + "\n"
	if err != nil || string(raw) != want {
		t.Fatalf("published %q, want %q, err=%v", raw, want, err)
	}
}
