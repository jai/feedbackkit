package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestAdmissionBoundariesAndMissingData(t *testing.T) {
	now := time.Now().UTC()
	sample := `{"cpu_busy_30m":90,"swap_gb":4,"mem_pressure":60,"sampled_at":"` + now.Format(time.RFC3339) + `"}`
	active := state.RunManifest{Status: state.StatusActive}
	if err := admit([]byte(sample), []state.RunManifest{active, {Status: state.StatusDone}}, now); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "{}", strings.Replace(sample, ":90", ":90.1", 1), strings.Replace(sample, ":4,", ":4.1,", 1), strings.Replace(sample, ":60,", ":60.1,", 1), strings.Replace(sample, ":90", ":null", 1), strings.Replace(sample, ":4,", ":-1,", 1)} {
		if admit([]byte(bad), nil, now) == nil {
			t.Fatal("admitted", bad)
		}
	}
	if admit([]byte(sample), []state.RunManifest{active, active}, now) == nil || admit([]byte(sample), nil, now.Add(16*time.Minute)) == nil {
		t.Fatal("two active or stale metrics")
	}
}

func TestPlacementAndRexRouting(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	r := remoteConfig{SSH: "worker", Rex: "endpoint", LoadAbove: 80, LoadCommand: []string{"echo", "81"}}
	save := func() {
		t.Helper()
		if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), placement{Remote: &r}); err != nil {
			t.Fatal(err)
		}
	}
	save()
	ctx := context.Background()
	j := spawnJob{ChatID: "fb_demo", Selection: spawnModelSelection{ActualAgent: "codex"}}
	if selected, err := chooseHost(ctx, cfg, "auto", j); err != nil || selected != nil {
		t.Fatal(selected, err)
	}
	if _, err := chooseHost(ctx, cfg, "worker", j); err == nil {
		t.Fatal("implicit eligibility")
	}
	j.BatchC = true
	for _, host := range []string{"auto", "worker", "local", "other"} {
		remote, err := chooseHost(ctx, cfg, host, j)
		if (host == "other") != (err != nil) || (remote != nil) != (host == "auto" || host == "worker") {
			t.Fatal(host, remote, err)
		}
	}
	r.LoadCommand[1] = "80"
	save()
	if selected, err := chooseHost(ctx, cfg, "auto", j); err != nil || selected != nil {
		t.Fatal(selected, err)
	}
	j.Dir = "outside"
	if j.eligible() {
		t.Fatal("accepted custom dir")
	}
	j.Dir = ""
	j.ChatID = "fb_../outside"
	if j.eligible() {
		t.Fatal("accepted traversal")
	}
	rc := &rex.Client{Bin: "rex", Exec: func(_ context.Context, _ []byte, name string, args ...string) ([]byte, error) {
		if name != "rex" || strings.Join(args[:3], " ") != "-S endpoint capture" {
			t.Fatal(name, args)
		}
		return []byte("remote screen"), nil
	}}
	builder, err := builderClient(cfg, rc, state.RunManifest{Host: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if screen, err := builder.Capture(ctx, "session", "block"); err != nil || screen != "remote screen" {
		t.Fatal(screen, err)
	}
	if _, err := builderClient(cfg, rc, state.RunManifest{Host: "gone"}); err == nil {
		t.Fatal("fell back to local Rex")
	}
}

func TestRemoteReapNeverTouchesControllerFiles(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "fb_demo")
	m := state.RunManifest{Dir: dir, ChatID: "fb_demo", Host: "worker", Status: state.StatusDone}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "keep")
	if err := os.WriteFile(keep, nil, 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	opts := reaper.Options{RunsDir: root, Now: time.Now().Add(48 * time.Hour), CheckGit: func(context.Context, string) (bool, string) { t.Fatal("local inspection"); return false, "" },
		Remote: func(_ context.Context, run state.RunManifest, ttl time.Duration, dry bool) (reaper.Decision, error) {
			called = true
			if run.Host != m.Host || dry || ttl != 24*time.Hour {
				t.Fatal(run, dry, ttl)
			}
			return reaper.Decision{ChatID: m.ChatID, Action: "reaped"}, nil
		}}
	if _, err := reaper.Sweep(context.Background(), opts); err != nil || !called {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerGateAndBoundReport(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	if _, err := gateDigest(cfg); err == nil {
		t.Fatal("missing gate")
	}
	template := t.TempDir()
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), map[string]string{"git_template_dir": template}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(template, "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(template, "hooks", "pre-push")
	if err := os.WriteFile(hook, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := gateDigest(cfg); err == nil {
		t.Fatal("non-executable gate")
	}
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	digest, err := gateDigest(cfg)
	if err != nil || len(digest) != 64 {
		t.Fatal(digest, err)
	}
	if err := os.WriteFile(hook, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if changed, err := gateDigest(cfg); err != nil || changed == digest {
		t.Fatal(changed, err)
	}
	m := state.RunManifest{ChatID: "fb_probe", Dir: filepath.Join(cfg.RunsDir, "fb_probe"), RemoteDir: "remote", Host: "worker", RexBlockID: "block", Status: state.StatusActive}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	args := []string{"--chat", m.ChatID, "--status", "done", "--summary", "result"}
	for _, extra := range [][]string{{"--media", "file"}, {"--to", "main"}} {
		if err := receiveReport(context.Background(), cfg, append(args, extra...), "block"); err == nil {
			t.Fatal(extra)
		}
	}
	if err := receiveReport(context.Background(), cfg, args, "wrong"); err == nil {
		t.Fatal("accepted unrelated block")
	}
	if err := receiveReport(context.Background(), cfg, args, "block"); err != nil {
		t.Fatal(err)
	}
	if got, err := state.Load(m.Dir); err != nil || got.Status != state.StatusDone {
		t.Fatal(got, err)
	}
}
