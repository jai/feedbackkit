package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestCordonEnforcesPlacement(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	r := remoteConfig{SSH: "worker", Rex: "endpoint", LoadAbove: 80, LoadCommand: []string{"echo", "1"}}
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), placement{Remote: &r}); err != nil {
		t.Fatal(err)
	}
	j := spawnJob{BatchC: true, ChatID: "fb_demo", Selection: spawnModelSelection{ActualAgent: "codex"}}
	change := func(command, host string) {
		t.Helper()
		if err := cmdCordon(cfg, command, []string{"--host", host}); err != nil {
			t.Fatal(err)
		}
	}
	change("cordon", "local")
	if got, err := chooseHost(t.Context(), cfg, "auto", j); err != nil || got == nil || got.SSH != r.SSH {
		t.Fatalf("want remote, got %+v, %v", got, err)
	}
	if _, err := chooseHost(t.Context(), cfg, "auto", spawnJob{}); err == nil {
		t.Fatal("sent ineligible job to a cordoned host")
	}
	refused := func(host string) {
		t.Helper()
		err := cmdSpawn(t.Context(), cfg, []string{"--host", host, "--chat", j.ChatID, "--app", "sample", "--repo", "owner/project", "--batch-c", "--dry-run", "--agent", "codex"})
		if err == nil || !strings.Contains(err.Error(), "cordoned") {
			t.Fatalf("host %s: %v", host, err)
		}
	}
	refused("local")
	r.LoadAbove = 0
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), placement{Remote: &r}); err != nil {
		t.Fatal(err)
	}
	refused("auto")
	r.LoadAbove = 80
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), placement{Remote: &r}); err != nil {
		t.Fatal(err)
	}
	change("cordon", r.SSH)
	refused(r.SSH)
	refused("auto")
	change("uncordon", "local")
	r.LoadCommand[1] = "99"
	if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), placement{Remote: &r}); err != nil {
		t.Fatal(err)
	}
	if got, err := chooseHost(t.Context(), cfg, "auto", j); err != nil || got != nil {
		t.Fatalf("want local, got %+v, %v", got, err)
	}
}

func TestCordonLiftsOnlyBelow15MinuteThreshold(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir()}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, host := range []string{"local", "worker"} {
		t.Run(host, func(t *testing.T) {
			r := remoteConfig{SSH: "worker", Rex: "endpoint"}
			if err := state.WriteAtomic(filepath.Join(cfg.StateDir, "config.json"), placement{Remote: &r}); err != nil {
				t.Fatal(err)
			}
			if err := cmdCordon(cfg, "cordon", []string{"--host", host, "--until-load", "60"}); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				load    string
				blocked bool
			}{{"bad", true}, {"60", true}, {"59.9", false}, {"70", false}} {
				if host == "worker" {
					if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho '"+tc.load+"'\n"), 0700); err != nil {
						t.Fatal(err)
					}
				}
				cs, err := refreshCordons(t.Context(), cfg.StateDir, &r, func(context.Context) (float64, error) {
					return parseLoad15([]byte("{ 1 2 " + tc.load + " }"))
				})
				if _, blocked := cs[host]; err != nil || blocked != tc.blocked {
					t.Fatalf("load %s: got %v, %v", tc.load, cs, err)
				}
			}
		})
	}
}
