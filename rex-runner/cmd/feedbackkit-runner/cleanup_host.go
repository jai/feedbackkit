package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

type cleanupLookup func(ctx context.Context, app, chat, run string) (worker.CleanupState, error)

// reapCheckoutHost cleans finished runs on the machine that holds their files. The
// controller cannot inspect them there, so its inventory of them stays without
// authority. Purge requests, dispatches and inbox events remain the controller's.
func reapCheckoutHost(ctx context.Context, cfg config.Config, opts reaper.Options) error {
	if cfg.RunnerToken == "" || cfg.WorkerURL == "" {
		return errors.New("--checkout-host needs the Worker URL and runner token to check each chat")
	}
	opts.CheckoutHost = true
	opts.CheckBuilder = builderGuard(rex.NewClient(cfg.RexBinary))
	opts.Check = checkoutHostGuard(worker.NewClient(cfg.WorkerURL, cfg.RunnerToken).Cleanup)
	if !opts.DryRun {
		opts.RecordUnsaved = func(runID string, files []reaper.UnsavedFile) error {
			return writeUnsaved(filepath.Join(cfg.StateDir, "cleanup-unsaved"), runID, files)
		}
	}
	decisions, err := reaper.Sweep(ctx, opts)
	if err != nil {
		return err
	}
	printDecisions(decisions, opts.DryRun)
	return nil
}

// checkoutHostGuard asks about the physical run and about the ID in its manifest.
// Older follow-up manifests stored only the chat ID, so either can hold the run.
func checkoutHostGuard(lookup cleanupLookup) func(context.Context, state.RunManifest) (int64, error) {
	return func(ctx context.Context, m state.RunManifest) (int64, error) {
		run := filepath.Base(m.Dir)
		chat := baseFeedbackChatID(m.ChatID)
		if chat == "" || m.App == "" || baseFeedbackChatID(run) != chat || (m.ChatID != run && m.ChatID != chat) {
			return 0, errors.New("cannot verify chat")
		}
		s, err := lookup(ctx, m.App, chat, run)
		if err != nil {
			return 0, err
		}
		if s.State != "active" {
			return 0, fmt.Errorf("checkout protected: %s", s.State)
		}
		if m.ChatID != run {
			parent, err := lookup(ctx, m.App, chat, m.ChatID)
			if err != nil {
				return 0, err
			}
			if parent.State != "active" {
				return 0, fmt.Errorf("checkout protected: %s", parent.State)
			}
		}
		return s.Shipped, nil
	}
}

func writeUnsaved(dir, runID string, files []reaper.UnsavedFile) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "%d\t%q\n", f.Bytes, f.Path)
	}
	return os.WriteFile(filepath.Join(dir, runID+".tsv"), []byte(b.String()), 0o600)
}
