package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestPickCodexAccountBalancesStartsAndSkipsQuota(t *testing.T) {
	candidates := []codexCandidate{{"one", 20}, {"two", 40}, {"three", 30}}
	starts := map[string]uint64{}
	for _, want := range []string{"one", "three", "two"} {
		if got := pickCodexAccount(candidates, starts); got != want {
			t.Fatalf("selected %q, want %q", got, want)
		}
		starts[want]++
	}
	candidates[0].Usage = 100
	if got := pickCodexAccount(candidates, nil); got != "three" {
		t.Fatalf("selected %q with one account exhausted", got)
	}
}

func TestCodexResumeUsesRecordedModelEffortAndAccount(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"codex_accounts":{"one":"/profiles/one"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := state.RunManifest{Agent: "codex", Model: codexFeatureModel, Effort: "high", CodexAccount: "one", BuilderKind: "feature"}
	for _, sid := range []string{"", "session-id"} {
		m.SessionID = sid
		args, err := resumeBuilderCommand(config.Config{StateDir: dir}, m)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, "CODEX_HOME=/profiles/one") {
			t.Fatalf("missing recorded account in %q", args)
		}
		last := sid
		if last == "" {
			last = "--last"
		}
		want := []string{"codex", "resume", "--yolo", "--model", codexFeatureModel, "-c", `service_tier="default"`, "-c", "model_reasoning_effort=high", last}
		if !slices.Equal(args[len(args)-len(want):], want) {
			t.Fatalf("resume command = %q, want suffix %q", args, want)
		}
	}
	m.CodexAccount = "missing"
	if _, err := resumeBuilderCommand(config.Config{StateDir: dir}, m); err == nil {
		t.Fatal("resume changed accounts")
	}
}

func TestCodexSpawnDefaultsByKind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.3-astra","visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, model, effort string }{
		{"feature", codexFeatureModel, "high"},
		{"fix", codexDefaultModel, ""},
		{"read-only", codexDefaultModel, ""},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer read.Close()
			saved := os.Stdout
			os.Stdout = write
			defer func() { os.Stdout = saved; _ = write.Close() }()
			{
				err := cmdSpawn(context.Background(), config.Config{StateDir: t.TempDir()}, []string{
					"--chat", "test", "--app", "demo", "--repo", "owner/repo", "--kind", tc.kind, "--dry-run",
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			_ = write.Close()
			output, err := io.ReadAll(read)
			if err != nil {
				t.Fatal(err)
			}
			if !containsRun(strings.Fields(string(output)), []string{"agent=codex", "model=" + tc.model, "effort=" + tc.effort}) {
				t.Fatalf("unexpected spawn plan: %s", output)
			}
		})
	}
}

func TestCodexSelectionFallsBackForNoUsableProfiles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := config.Config{StateDir: dir}
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("PATH", dir) // No account probe executable. A failed probe is an unavailable account.

	empty := selectCodexLaunch(ctx, cfg, codexFeatureModel, true, false)
	if empty.Account != codexDefaultAccount || empty.Home != "" || empty.Model != codexDefaultModel ||
		!strings.Contains(empty.Reason, "no Codex rotation accounts configured") {
		t.Fatalf("empty pool: %+v", empty)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"codex_accounts":{"one":"/profiles/one"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.3-astra","visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := selectCodexLaunch(ctx, cfg, codexFeatureModel, true, false)
	if failed.Account != codexDefaultAccount || failed.Home != "" || failed.Model != codexFeatureModel ||
		failed.Reason != errNoUsableCodexAccount.Error() {
		t.Fatalf("all probes unavailable: %+v", failed)
	}

	args, err := resumeBuilderCommand(cfg, state.RunManifest{
		Agent: "codex", Model: failed.Model, Effort: "high", CodexAccount: failed.Account, BuilderKind: "feature",
	})
	if err != nil || slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "CODEX_HOME=") }) {
		t.Fatalf("default resume must inherit its login: args=%q err=%v", args, err)
	}
}

func TestExplicitAstraSurvivesDefaultProfileWithoutAstra(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	cfg := config.Config{StateDir: dir}
	sel := resolveSpawnModelSelection("codex", codexFeatureModel, "codex", codexFeatureModel, true, true, "", "", "")
	got := selectCodexLaunch(context.Background(), cfg, sel.ActualModel, sel.ModelFromDefault, true)
	if got.Account != codexDefaultAccount || got.Model != codexFeatureModel {
		t.Fatalf("explicit model changed: %+v", got)
	}
}

func TestCodexQuotaProbeStopsChildHoldingStderr(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	fake := `#!/bin/sh
/bin/sleep 600 >&2 &
echo "$!" > "$CODEX_HOME/child.pid"
read -r line
printf '%s\n' '{"id":1,"result":{}}'
read -r line
read -r line
printf '%s\n' '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
read -r line
printf '%s\n' '{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":23}}}}'
wait
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	type result struct {
		usage int
		err   error
	}
	done := make(chan result, 1)
	go func() {
		usage, err := codexAccountUsage(ctx, dir, codexFeatureModel)
		done <- result{usage, err}
	}()
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		raw, _ := os.ReadFile(filepath.Join(dir, "child.pid"))
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	select {
	case got := <-done:
		if got.err != nil || got.usage != 23 {
			t.Fatalf("usage probe = %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("quota probe hung waiting for the child's stderr")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(raw))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		state, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
		if err != nil || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("quota probe left its child running")
}
