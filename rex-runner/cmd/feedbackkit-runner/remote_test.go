package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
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
	for _, tc := range []struct {
		process string
		refuse  bool
	}{
		{`{"foreground":{"name":"codex","pid":22}}`, true},
		{`{"last_exit":{"exit_code":0}}`, false},
		{`{}`, true},
	} {
		rc := &rex.Client{Exec: func(context.Context, []byte, string, ...string) ([]byte, error) { return []byte(tc.process), nil }}
		runs := []state.RunManifest{active, {Status: state.StatusRelinquished, Worker: true}}
		err := admit([]byte(sample), runs, 0, now, func(m state.RunManifest) bool { return stillRunning(context.Background(), rc, m) })
		if (err != nil) != tc.refuse {
			t.Fatal(tc, err)
		}
	}
	if err := admit([]byte(sample), []state.RunManifest{active, {Status: state.StatusDone}}, 0, now, nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "{}", strings.Replace(sample, ":90", ":90.1", 1), strings.Replace(sample, ":4,", ":4.1,", 1), strings.Replace(sample, ":60,", ":60.1,", 1), strings.Replace(sample, ":90", ":null", 1), strings.Replace(sample, ":4,", ":-1,", 1)} {
		if admit([]byte(bad), nil, 0, now, nil) == nil {
			t.Fatal("admitted", bad)
		}
	}
	if admit([]byte(sample), []state.RunManifest{active, active}, 0, now, nil) == nil || admit([]byte(sample), nil, 0, now.Add(16*time.Minute), nil) == nil {
		t.Fatal("two active or stale metrics")
	}
	four := []state.RunManifest{active, active, active, active}
	if admit([]byte(sample), four[:3], 4, now, nil) != nil || admit([]byte(sample), four, 4, now, nil) == nil {
		t.Fatal("max_builders 4 must admit a fourth builder and refuse a fifth")
	}
}

func TestWorkerLoad15RequiresFreshSample(t *testing.T) {
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339)
	sample := `{"cpu_busy_30m":45,"swap_gb":1,"mem_pressure":20,"sampled_at":"` + stamp + `"`
	legacy := sample + "}"
	fresh := sample + `,"load_15m":3.75}`
	for _, tc := range []struct {
		raw  string
		want float64
	}{
		{fresh, 3.75},
		{legacy, 8},
		{sample + `,"load_15m":0}`, 0},
		{sample + `,"load_15m":null}`, -1},
		{sample + `,"load_15m":-1}`, -1},
		{sample + `,"stale":true}`, -1},
		{strings.Replace(fresh, stamp, now.Add(-16*time.Minute).Format(time.RFC3339), 1), -1},
		{strings.Replace(legacy, stamp, now.Add(2*time.Minute).Format(time.RFC3339), 1), -1},
		{`{}`, -1},
	} {
		got, err := workerLoad15(context.Background(), []string{"echo", tc.raw}, func(context.Context) (float64, error) {
			if tc.raw != legacy {
				t.Fatalf("unexpected fallback for %s", tc.raw)
			}
			return 8, nil
		})
		if (err != nil) != (tc.want < 0) || err == nil && got != tc.want {
			t.Fatalf("sample %s: load %v, error %v", tc.raw, got, err)
		}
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
		Remote: func(_ context.Context, run state.RunManifest, opts reaper.Options) (reaper.Decision, error) {
			called = true
			if run.Host != m.Host || opts.DryRun || opts.TTL != 24*time.Hour || opts.StopHeld || opts.IncludeActive {
				t.Fatal(run, opts)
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

func TestRemoteReapPreservesExplicitFlags(t *testing.T) {
	m := state.RunManifest{ChatID: "fb_demo", RexBlockID: "block", StuckReason: "idle"}
	for _, opts := range []reaper.Options{
		{TTL: 24 * time.Hour},
		{TTL: 6 * time.Hour, DryRun: true, IncludeActive: true},
		{TTL: time.Hour, StopHeld: true},
	} {
		raw, err := json.Marshal(remoteReapRequest(m, opts))
		if err != nil {
			t.Fatal(err)
		}
		var legacy struct{ Reap, ReapV2 *reapRequest }
		if err := json.Unmarshal(raw, &legacy); err != nil || legacy.Reap != nil || legacy.ReapV2 != nil {
			t.Fatalf("unsafe request for a legacy worker: %s (%v)", raw, err)
		}
		var req workerRequest
		if err := json.Unmarshal(raw, &req); err != nil || req.ReapV3 == nil {
			t.Fatalf("missing worker request: %s (%v)", raw, err)
		}
		got := req.ReapV3.options(config.Config{}, &workerConfig{})
		if got.WorkerChat != m.ChatID || got.WorkerBlock != m.RexBlockID || got.TTL != opts.TTL ||
			got.DryRun != opts.DryRun || got.IncludeActive != opts.IncludeActive || got.StopHeld != opts.StopHeld {
			t.Fatalf("worker options %+v for %+v", got, opts)
		}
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
	if _, err := gateDigest(cfg); err == nil {
		t.Fatal("accepted missing policy")
	}
	policy := filepath.Join(template, "feedbackkit-public-policy.json")
	if err := os.WriteFile(policy, []byte(`{"repos":[],"allowed_emails":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	digest, err := gateDigest(cfg)
	if err != nil || len(digest) != 64 {
		t.Fatal(digest, err)
	}
	if err := os.WriteFile(policy, []byte(`{"repos":["example/project"],"allowed_emails":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	changedPolicy, err := gateDigest(cfg)
	if err != nil || changedPolicy == digest {
		t.Fatal("ignored policy change", err)
	}
	digest = changedPolicy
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

func TestMissingPolicyBlocksPublicPush(t *testing.T) {
	template, _, _ := setupPublicGit(t)
	if err := os.Remove(filepath.Join(template, "feedbackkit-public-policy.json")); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(filepath.Join(template, "hooks", "pre-push"), "origin", publicCloneURL).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "policy could not be read") {
		t.Fatal(err, string(out))
	}
}

func TestLostSSHResponse(t *testing.T) {
	// Run the worker lookup through a test SSH shim. Simulate losing the reply
	// after saving a live block, then a second outage during reconciliation.
	if root := os.Getenv("TEST_DISPATCH_WORKER"); root != "" {
		var req workerRequest
		if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
			t.Fatal(err)
		}
		worker := config.Config{StateDir: root, RunsDir: root}
		if req.Lookup != nil {
			if os.Getenv("TEST_DISPATCH_OFFLINE") != "" {
				os.Exit(255)
			}
			if err := lookupDispatch(worker, *req.Lookup); err != nil {
				t.Fatal(err)
			}
			os.Exit(0)
		}
		j := req.Spawn
		if j.ChatID == "fb_lost" {
			m := state.RunManifest{Worker: true, DispatchID: j.DispatchID, ChatID: j.ChatID, Dir: filepath.Join(root, j.ChatID), Status: state.StatusActive, RexSessionID: "session", RexBlockID: "block"}
			if err := state.Save(m); err != nil {
				t.Fatal(err)
			}
		}
		os.Exit(255)
	}
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	remote := remoteConfig{SSH: "worker", Rex: "server"}
	template, _, _ := setupPublicGit(t)
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), map[string]any{"git_template_dir": template, "remote_builder": remote}); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("TEST_DISPATCH_BIN", bin)
	t.Setenv("TEST_DISPATCH_WORKER", root)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(root, "ssh"), []byte("#!/bin/sh\nexec \"$TEST_DISPATCH_BIN\" -test.run '^TestLostSSHResponse$'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, id := range []string{"fb_lost", "fb_refused"} {
		if err := spawnRemote(ctx, cfg, remote, spawnJob{ChatID: id}); err == nil {
			t.Fatal("expected SSH failure")
		}
		dir := filepath.Join(cfg.RunsDir, id)
		t.Setenv("TEST_DISPATCH_OFFLINE", "1")
		reconcilePending(ctx, cfg, t.Logf)
		if _, err := os.Stat(filepath.Join(dir, pendingFile)); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TEST_DISPATCH_OFFLINE", "")
		reconcilePending(ctx, cfg, t.Logf)
		if id == "fb_refused" {
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("stale reservation", err)
			}
			continue
		}
		m, err := state.Load(dir)
		if err != nil || m.Host != remote.SSH || m.Worker || m.RexBlockID != "block" || m.RemoteDir == "" || m.DispatchID == "" {
			t.Fatal(m, err)
		}
		if _, err := os.Stat(filepath.Join(dir, pendingFile)); !os.IsNotExist(err) {
			t.Fatal("pending after adoption", err)
		}
	}
}

func TestRemoteWindowOnlyCannotPruneOnOldWorker(t *testing.T) {
	m := state.RunManifest{ChatID: "fb_demo", RexBlockID: "block"}
	req := remoteReapRequest(m, reaper.Options{WindowOnly: true})
	if req.ReapV3 != nil || req.CloseShipped == nil || !req.CloseShipped.options(config.Config{}, &workerConfig{}).WindowOnly {
		t.Fatal("window-only request could prune checkout")
	}
}
