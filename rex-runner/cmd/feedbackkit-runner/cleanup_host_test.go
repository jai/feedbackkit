package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func TestCheckoutHostGuardChecksTheRunAndItsChat(t *testing.T) {
	const chat, run = "fb_0123456789abcdef", "fb_0123456789abcdef_x"
	active := worker.CleanupState{State: "active"}
	for _, tc := range []struct {
		name       string
		chat, dir  string
		states     map[string]worker.CleanupState
		shipped    int64
		wantReason string
	}{
		{"both active", chat, run, map[string]worker.CleanupState{run: {State: "active", Shipped: 7}, chat: active}, 7, ""},
		{"run held", chat, run, map[string]worker.CleanupState{run: {State: "hold"}, chat: active}, 0, "protected: hold"},
		{"chat held", chat, run, map[string]worker.CleanupState{run: active, chat: {State: "hold"}}, 0, "protected: hold"},
		{"chat purged", chat, chat, map[string]worker.CleanupState{chat: {State: "purged"}}, 0, "protected: purged"},
		{"lookup fails", chat, chat, nil, 0, "offline"},
		{"another chat's folder", chat, "fb_fedcba9876543210", map[string]worker.CleanupState{chat: active}, 0, "cannot verify"},
		{"another follow-up's ID", chat + "_y", run, map[string]worker.CleanupState{run: active}, 0, "cannot verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guard := checkoutHostGuard(func(_ context.Context, app, gotChat, id string) (worker.CleanupState, error) {
				if s, ok := tc.states[id]; ok && app == "app" && gotChat == chat {
					return s, nil
				}
				return worker.CleanupState{}, errors.New("offline")
			})
			got, err := guard(t.Context(), state.RunManifest{App: "app", ChatID: tc.chat, Dir: filepath.Join("/runs", tc.dir)})
			if got != tc.shipped || (err == nil) != (tc.wantReason == "") || (err != nil && !strings.Contains(err.Error(), tc.wantReason)) {
				t.Fatalf("shipped=%d err=%v", got, err)
			}
		})
	}
}

func TestReapCheckoutHostRefusesUnsafeFlagsAndMissingCredentials(t *testing.T) {
	cfg := config.Config{RunsDir: t.TempDir()}
	for _, args := range [][]string{
		{"--checkout-host"},
		{"--checkout-host", "--include-active"},
		{"--checkout-host", "--stop-held"},
		{"--lock-dir", "/tmp/x"},
	} {
		if err := cmdReap(t.Context(), cfg, args); err == nil {
			t.Errorf("reap %v succeeded", args)
		}
	}
}

func TestWriteUnsavedRecordsNamesAndSizesOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cleanup-unsaved")
	if err := writeUnsaved(dir, "fb_x", []reaper.UnsavedFile{{Path: "a\tb.md", Bytes: 3}}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "fb_x.tsv"))
	if err != nil || string(got) != "3\t\"a\\tb.md\"\n" {
		t.Fatalf("got %q err=%v", got, err)
	}
}
