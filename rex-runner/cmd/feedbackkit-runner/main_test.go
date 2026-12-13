package main

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestServeReapPassWritesOneLineWithDiagnostics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "worker unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	cfg := config.Config{RunsDir: t.TempDir(), WorkerURL: srv.URL, RunnerToken: "fixture"}
	m := state.RunManifest{ChatID: "fixture-active", Status: state.StatusActive}
	m.Dir = filepath.Join(cfg.RunsDir, m.ChatID)
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	serveReapPass(t.Context(), cfg, reaper.Options{RunsDir: cfg.RunsDir}, new(string), log.New(&out, "", 0).Printf)
	got := out.String()
	if strings.Count(got, "\n") != 1 ||
		!strings.HasPrefix(got, "reap pass done: 1 evaluated, 1 skipped (\"status is active\"=1), 0 kept, 0 cleaned, 0 bytes") ||
		!strings.Contains(got, "cleanup pending") {
		t.Fatalf("expected one completion line with the skipped decision and pending error, got %q", got)
	}
}

func TestLogReapPass(t *testing.T) {
	for _, tc := range []struct {
		name      string
		decisions []reaper.Decision
		err       error
		notes     []string
		want      string
	}{
		{
			name: "skip-only",
			decisions: []reaper.Decision{
				{Action: "skipped", Reason: "status is active"},
				{Action: "skipped", Reason: "folder held\nby builder"},
				{Action: "skipped", Reason: "status is active"},
			},
			want: "reap pass done: 3 evaluated, 3 skipped (\"folder held\\nby builder\"=1, \"status is active\"=2), 0 kept, 0 cleaned, 0 bytes\n",
		},
		{
			name: "empty sweep",
			want: "reap pass done: 0 evaluated, 0 skipped, 0 kept, 0 cleaned, 0 bytes\n",
		},
		{
			name: "mixed",
			decisions: []reaper.Decision{
				{ChatID: "fixture-kept", Action: "kept", Reason: "uncommitted\nchanges"},
				{ChatID: "fixture-reaped", Action: "reaped", Reason: "git clean", BytesFreed: 100},
				{ChatID: "fixture-wiped", Action: "wiped", Reason: "removed leftovers", BytesFreed: 25},
				{Action: "empty"},
			},
			notes: []string{"cleanup acknowledged"},
			want: "reap pass done: 4 evaluated, 0 skipped, 1 kept, 2 cleaned, 125 bytes, 1 already empty" +
				", outcomes=[\"fixture-kept: kept (uncommitted\\nchanges)\" \"fixture-reaped: reaped (git clean)\" \"fixture-wiped: wiped (removed leftovers)\"]" +
				", notes=[\"cleanup acknowledged\"]\n",
		},
		{
			name: "failed sweep",
			err:  errors.New("cannot read inventory\nretry later"),
			want: "reap pass done: 0 evaluated, 0 skipped, 0 kept, 0 cleaned, 0 bytes, error=\"cannot read inventory\\nretry later\"\n",
		},
		{
			name:  "busy tick",
			notes: []string{"previous pass still running"},
			want:  "reap pass done: 0 evaluated, 0 skipped, 0 kept, 0 cleaned, 0 bytes, notes=[\"previous pass still running\"]\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			logReapPass(log.New(&out, "", 0).Printf, tc.decisions, tc.err, tc.notes...)
			if got := out.String(); got != tc.want {
				t.Fatalf("log = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuilderCommandPassesClaudeConfigDir(t *testing.T) {
	got, err := builderCommand("claude", "", "", "sid", "do it", claudeLaunch{ConfigDir: "/tmp/claude-two"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"env", "REX_SESSION_NAMING=false", "CLAUDE_CONFIG_DIR=/tmp/claude-two", "claude", "--dangerously-skip-permissions",
		"--session-id", "sid", "do it",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuilderCommandWithoutConfigDirIsPlainClaude(t *testing.T) {
	got, err := builderCommand("claude", "", "", "sid", "", claudeLaunch{}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"env", "REX_SESSION_NAMING=false", "claude", "--dangerously-skip-permissions", "--resume", "sid"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuilderCommandConfigDirLeavesCodexAlone(t *testing.T) {
	got, err := builderCommand("codex", "", "", "", "do it", claudeLaunch{ConfigDir: "/tmp/claude-two"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"codex", "--yolo", "do it"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuilderCommandAgySpawnAndResume(t *testing.T) {
	orig := resolveAgyBin
	resolveAgyBin = func() string { return "/opt/homebrew/bin/agy" }
	defer func() { resolveAgyBin = orig }()

	got, err := builderCommand("agy", "gemini-4-neon-high", "", "", "fix bug", claudeLaunch{ConfigDir: "/tmp/ignored"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"env", "REX_SESSION_NAMING=false", "/opt/homebrew/bin/agy",
		"--dangerously-skip-permissions", "--model", "gemini-4-neon-high", "-i", "fix bug",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("spawn got %q, want %q", got, want)
	}

	gotResume, err := builderCommand("agy", "gemini-4-neon-high", "", "", "", claudeLaunch{}, true)
	if err != nil {
		t.Fatal(err)
	}
	wantResume := []string{
		"env", "REX_SESSION_NAMING=false", "/opt/homebrew/bin/agy",
		"--dangerously-skip-permissions", "--model", "gemini-4-neon-high", "--continue",
	}
	if !reflect.DeepEqual(gotResume, wantResume) {
		t.Fatalf("resume got %q, want %q", gotResume, wantResume)
	}
}

func TestReapRejectsMisplacedBooleanBeforeCleanup(t *testing.T) {
	cfg := config.Config{RunsDir: t.TempDir(), StateDir: t.TempDir()}
	if err := cmdReap(t.Context(), cfg, []string{"--stop-held", "false", "--dry-run"}); err == nil {
		t.Fatal("ignored trailing preview flag")
	}
}
