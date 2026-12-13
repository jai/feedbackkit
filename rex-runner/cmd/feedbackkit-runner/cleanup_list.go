package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func cmdCleanupList(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("cleanup-list", flag.ContinueOnError)
	var roots []string
	fs.Func("root", "parent of run folders on this host (repeatable)", func(s string) error {
		if s == "" {
			return errors.New("root is empty")
		}
		path, err := filepath.Abs(s)
		if err == nil && !slices.Contains(roots, path) {
			roots = append(roots, path)
		}
		return err
	})
	metadataOnly := fs.Bool("metadata-only", false, "read manifests without walking checkouts")
	workerEvidence := fs.Bool("worker-evidence", false, "query app-scoped Worker cleanup state (read-only)")
	scanTimeout := fs.Duration("scan-timeout", 2*time.Minute, "maximum time for checkout inspection")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(roots) == 0 || fs.NArg() != 0 || *scanTimeout <= 0 {
		return errors.New("supply one or more --root paths and a positive --scan-timeout")
	}
	var imported []reaper.ListedRun
	seen := map[[2]string]bool{}
	for _, root := range roots {
		inventory, err := reaper.ReadRemoteInventory(root)
		if err != nil {
			return err
		}
		for _, run := range inventory.Listing() {
			key := [2]string{run.CheckoutHost, run.Dir}
			if seen[key] {
				return errors.New("duplicate remote checkout in supplied inventories")
			}
			seen[key] = true
			imported = append(imported, run)
		}
	}
	scanCtx, cancel := context.WithTimeout(ctx, *scanTimeout)
	defer cancel()
	list := reaper.ListPaused(scanCtx, roots, *metadataOnly)
	list.Runs = append(list.Runs, imported...)
	result := struct {
		reaper.PausedListing
		WorkerEvidence      []cleanupListAppEvidence `json:"worker_evidence,omitempty"`
		WorkerEvidenceError string                   `json:"worker_evidence_error,omitempty"`
	}{PausedListing: list}
	if *workerEvidence {
		cfg := config.Default()
		if err := cfg.LoadCredentials(); err != nil || cfg.RunnerToken == "" || cfg.WorkerURL == "" {
			result.WorkerEvidenceError = "Worker credentials unavailable"
		} else {
			api := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
			evidenceCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			result.WorkerEvidence = cleanupListWorkerEvidence(evidenceCtx, list, api.Cleanup)
		}
	}
	return json.NewEncoder(out).Encode(result)
}

type cleanupListAppEvidence struct {
	App     string `json:"app"`
	Chat    string `json:"chat_id"`
	Run     string `json:"run_id"`
	State   string `json:"state"`
	Deleted int64  `json:"deleted,omitempty"`
	Shipped int64  `json:"shipped,omitempty"`
}

func cleanupListWorkerEvidence(ctx context.Context, list reaper.PausedListing, lookup func(context.Context, string, string, string) (worker.CleanupState, error)) []cleanupListAppEvidence {
	var out []cleanupListAppEvidence
	seen := map[[3]string]bool{}
	for _, run := range list.Runs {
		if run.CheckoutHost != "" {
			continue
		}
		for _, m := range run.Sources {
			chat := baseFeedbackChatID(m.Chat)
			if chat == "" || m.App == "" || m.Error != "" {
				continue
			}
			dir := m.Dir
			if m.Role == "remote-index" {
				dir = m.RemoteDir
			}
			runID := filepath.Base(dir)
			key := [3]string{m.App, chat, runID}
			if seen[key] {
				continue
			}
			e := cleanupListAppEvidence{App: m.App, Chat: chat, Run: runID, State: "unknown"}
			if m.Role == "unverified" || baseFeedbackChatID(runID) != chat || (m.Chat != chat && m.Chat != runID) {
				e.State = "run_identity_unverified"
				out = append(out, e)
				continue
			}
			seen[key] = true
			s, err := lookup(ctx, m.App, chat, runID)
			if err != nil {
				e.State = "lookup_failed"
			} else if s.State != "" {
				e.State, e.Deleted, e.Shipped = s.State, s.Deleted, s.Shipped
			}
			out = append(out, e)
		}
	}
	return out
}

func exitCleanupList(ctx context.Context, args []string, out, stderr io.Writer) int {
	if err := cmdCleanupList(ctx, args, out); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "feedbackkit-runner cleanup-list: %v\n", err)
		return 1
	}
	return 0
}
