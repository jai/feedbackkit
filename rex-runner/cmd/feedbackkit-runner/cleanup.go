package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// Ordinary TTL cleanup and purge share a guard. A failed lookup never
// authorizes deletion. A shipment must belong to this exact builder run.
func cleanupGuard(wc *worker.Client, req worker.CleanupRequest) func(context.Context, state.RunManifest) (int64, error) {
	return func(ctx context.Context, m state.RunManifest) (int64, error) {
		chat := baseFeedbackChatID(m.ChatID)
		if chat == "" && req.Deleted == 0 && !strings.HasPrefix(m.ChatID, "fb_") {
			return 0, nil
		}
		if wc == nil || chat == "" || m.App == "" || filepath.Base(m.Dir) != m.ChatID {
			return 0, errors.New("cannot verify chat")
		}
		s, err := wc.Cleanup(ctx, m.App, chat, m.ChatID)
		if err != nil {
			return 0, err
		}
		if req.Deleted == 0 && s.State == "active" {
			return s.Shipped, nil
		}
		if req.Deleted > 0 && s.State == "purged" && s.Deleted == req.Deleted && m.App == req.App && chat == req.Chat && !m.CreatedAt.IsZero() && m.CreatedAt.UnixMilli() <= s.Deleted {
			return 0, nil
		}
		return 0, fmt.Errorf("checkout protected: %s", s.State)
	}
}

func sweepRuns(ctx context.Context, cfg config.Config, opts reaper.Options, after *string) ([]reaper.Decision, error) {
	return sweepRunsWithLog(ctx, cfg, opts, after, log.Printf)
}

func serveReapPass(ctx context.Context, cfg config.Config, opts reaper.Options, after *string, logf func(string, ...any)) {
	var notes []string
	note := func(format string, args ...any) {
		notes = append(notes, fmt.Sprintf(format, args...))
	}
	reconcilePending(ctx, cfg, note)
	decisions, err := sweepRunsWithLog(ctx, cfg, opts, after, note)
	logReapPass(logf, decisions, err, notes...)
}

func logReapPass(logf func(string, ...any), decisions []reaper.Decision, err error, notes ...string) {
	var bytesFreed int64
	var skipped, kept, cleaned, empty int
	skipReasons := map[string]int{}
	var outcomes []string
	for _, d := range decisions {
		switch d.Action {
		case "skipped":
			skipped++
			skipReasons[d.Reason]++
			if strings.HasPrefix(d.Reason, "closed window ") {
				outcomes = append(outcomes, fmt.Sprintf("%s: %s", d.ChatID, d.Reason))
			}
		case "kept", "reaped", "wiped":
			if d.Action == "kept" {
				kept++
			} else {
				cleaned++
				bytesFreed += d.BytesFreed
			}
			outcomes = append(outcomes, fmt.Sprintf("%s: %s (%s)", d.ChatID, d.Action, d.Reason))
		case "window":
			outcomes = append(outcomes, fmt.Sprintf("%s: %s", d.ChatID, d.Reason))
		case "empty":
			empty++
		}
	}
	var reasonCounts []string
	for reason, count := range skipReasons {
		reasonCounts = append(reasonCounts, fmt.Sprintf("%q=%d", reason, count))
	}
	sort.Strings(reasonCounts)
	var reasons, detail string
	if len(reasonCounts) > 0 {
		reasons = " (" + strings.Join(reasonCounts, ", ") + ")"
	}
	if empty > 0 {
		detail += fmt.Sprintf(", %d already empty", empty)
	}
	if len(outcomes) > 0 {
		detail += fmt.Sprintf(", outcomes=%q", outcomes)
	}
	if err != nil {
		detail += fmt.Sprintf(", error=%q", err.Error())
	}
	if len(notes) > 0 {
		detail += fmt.Sprintf(", notes=%q", notes)
	}
	logf("reap pass done: %d evaluated, %d skipped%s, %d kept, %d cleaned, %d bytes%s",
		len(decisions), skipped, reasons, kept, cleaned, bytesFreed, detail)
}

func sweepRunsWithLog(ctx context.Context, cfg config.Config, opts reaper.Options, after *string, logf func(string, ...any)) ([]reaper.Decision, error) {
	inventory, err := reaper.ReadRemoteInventory(opts.RunsDir)
	if err != nil {
		return nil, err
	}
	if opts.CheckBuilder == nil {
		rc := rex.NewClient(cfg.RexBinary)
		opts.CheckBuilder = builderGuard(rc)
		if opts.CloseWindow != nil {
			opts.Windows = windowChecks(cfg, rc, checkLiveProcesses)
		}
	}
	var wc *worker.Client
	if cfg.RunnerToken != "" && cfg.WorkerURL != "" {
		wc = worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	}

	var purged []reaper.Decision
	if wc != nil {
		var err error
		purged, err = sweepPending(ctx, wc, opts, after, inventory, logf)
		if err != nil {
			if opts.DryRun {
				return nil, fmt.Errorf("cleanup preview incomplete: %w", err)
			}
			logf("cleanup pending: %v", err)
		}
	}
	handled := map[string]bool{}
	for _, d := range purged {
		handled[d.ChatID] = true
	}
	opts.Match = func(m state.RunManifest) bool { return !handled[m.ChatID] }
	guard := cleanupGuard(wc, worker.CleanupRequest{})
	opts.Check = func(ctx context.Context, m state.RunManifest) (int64, error) {
		if remoteInventoryOverlaps(inventory, m.App, m.ChatID, false) {
			return 0, errors.New("overlapping remote inventory run is protected")
		}
		return guard(ctx, m)
	}
	decisions, err := reaper.Sweep(ctx, opts)
	return append(append(inventory.Decisions(), purged...), decisions...), err
}

func remoteInventoryOverlaps(inventory reaper.RemoteInventory, app, id string, wholeChat bool) bool {
	base := baseFeedbackChatID(id)
	for _, entry := range inventory.Entries {
		m := entry.Source
		runID := filepath.Base(filepath.Dir(m.Path))
		if m.App == app && (m.Chat == id || runID == id ||
			(wholeChat && base != "" && (baseFeedbackChatID(m.Chat) == base || baseFeedbackChatID(runID) == base))) {
			return true
		}
	}
	return false
}

// Process one owned chat per tick. Rotate past held runs and other controllers'
// requests. A missing manifest is never evidence that a checkout is gone.
func sweepPending(ctx context.Context, wc *worker.Client, opts reaper.Options, after *string, inventory reaper.RemoteInventory, logf func(string, ...any)) ([]reaper.Decision, error) {
	// The manual preview covers every page, while an actual sweep retains
	// the per-tick budget. Never present a partial listing as complete.
	cursor := *after
	var requests []worker.CleanupRequest
	for {
		page, err := wc.PendingCleanup(ctx, cursor)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		requests = append(requests, page...)
		if !opts.DryRun {
			break
		}
		next := page[len(page)-1].Chat
		if next <= cursor {
			return nil, errors.New("cleanup cursor did not advance")
		}
		cursor = next
	}
	if len(requests) == 0 {
		if !opts.DryRun {
			*after = ""
		}
		return nil, nil
	}
	var preview []reaper.Decision
	runs, err := state.ListAll(opts.RunsDir)
	if err != nil {
		return nil, err
	}
	for _, req := range requests {
		if !opts.DryRun {
			*after = req.Chat
		}
		// The Worker queues this only after a purge commits. cleanupGuard rechecks
		// that exact deletion, regardless of how long the chat was in undo.
		if !feedbackChatIDRe.MatchString(req.Chat) || req.App == "" || req.Deleted <= 0 {
			continue
		}
		if remoteInventoryOverlaps(inventory, req.App, req.Chat, true) {
			continue
		}
		matches := func(m state.RunManifest) bool { return baseFeedbackChatID(m.ChatID) == req.Chat && m.App == req.App }
		group := map[string]state.RunManifest{}
		for _, m := range runs {
			if matches(m) && !m.Worker {
				group[m.ChatID] = m
			}
		}
		if len(group) == 0 {
			continue
		}
		if err := checkGroup(opts.RunsDir, req, group, false); err != nil {
			return nil, err
		}
		opts.Match = func(m state.RunManifest) bool { original, ok := group[m.ChatID]; return ok && original == m }
		opts.PurgeAt = req.Deleted
		opts.Check = cleanupGuard(wc, req)
		opts.Cursor = nil
		opts.MaxRuns = 0
		opts.IncludeActive = false
		opts.StopHeld = false
		decisions, err := reaper.Sweep(ctx, opts)
		if err != nil {
			return decisions, err
		}
		if opts.DryRun {
			for i := range decisions {
				decisions[i].Reason = "chat purged, " + decisions[i].Reason
			}
			preview = append(preview, decisions...)
			continue
		}
		done := map[string]bool{}
		for _, d := range decisions {
			if d.Complete {
				done[d.ChatID] = true
			}
		}
		for id := range group {
			if !done[id] {
				return decisions, nil
			}
		}
		if err := checkGroup(opts.RunsDir, req, group, true); err != nil {
			return decisions, err
		}
		if err := wc.AckCleanup(ctx, req); err != nil {
			return decisions, err
		}
		logf("cleanup acknowledged chat=%s runs=%d", req.Chat, len(group))
		return decisions, nil
	}
	return preview, nil
}

// A partially dispatched builder can have only a pending file. ListAll skips
// such directories, so compare the actual entries before cleanup and ack.
func checkGroup(root string, req worker.CleanupRequest, group map[string]state.RunManifest, complete bool) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	seen := 0
	for _, entry := range entries {
		id := entry.Name()
		if baseFeedbackChatID(id) != req.Chat {
			continue
		}
		dir := filepath.Join(root, id)
		before, ok := group[id]
		if !entry.IsDir() || !ok || before.Dir != dir || before.CreatedAt.IsZero() || before.CreatedAt.UnixMilli() > req.Deleted {
			return errors.New("unverified builder in purge group")
		}
		if _, err := os.Lstat(filepath.Join(dir, pendingFile)); !os.IsNotExist(err) {
			return errors.New("remote dispatch pending")
		}
		m, err := state.Load(dir)
		if err != nil {
			return err
		}
		if complete {
			if m.Status != state.StatusReaped {
				return errors.New("run no longer reaped")
			}
			before.Status, before.UpdatedAt, before.KeptReason, before.StuckReason = m.Status, m.UpdatedAt, m.KeptReason, m.StuckReason
		}
		if before != m {
			return errors.New("builder changed during cleanup")
		}
		seen++
	}
	if seen != len(group) {
		return errors.New("builder missing during cleanup")
	}
	return nil
}

// Workers have no bearer token. Recheck through the controller after Git
// inspection using the same bound SSH channel as remote reports.
func confirmReap(ctx context.Context, cfg config.Config) error {
	var r reapRequest
	if err := json.NewDecoder(os.Stdin).Decode(&r); err != nil {
		return err
	}
	if !runID.MatchString(r.ChatID) || r.Block == "" || cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return errors.New("invalid cleanup check")
	}
	if err := authorizeRemote(ctx, cfg, r); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(true)
}

func authorizeRemote(ctx context.Context, cfg config.Config, r reapRequest) error {
	inventory, err := reaper.ReadRemoteInventory(cfg.RunsDir)
	if err != nil {
		return err
	}
	if remoteInventoryOverlaps(inventory, r.App, r.ChatID, r.PurgeAt != 0) {
		return errors.New("overlapping remote inventory run is protected")
	}
	m, err := state.Load(filepath.Join(cfg.RunsDir, r.ChatID))
	if err != nil || m.Host == "" || m.ChatID != r.ChatID || m.RexBlockID != r.Block || m.App != r.App || !m.UpdatedAt.Equal(r.ControllerUpdated) || m.Status == state.StatusRelinquished {
		return errors.New("remote run changed")
	}
	req := worker.CleanupRequest{App: r.App, Chat: baseFeedbackChatID(r.ChatID), Deleted: r.PurgeAt}
	shipped, err := cleanupGuard(worker.NewClient(cfg.WorkerURL, cfg.RunnerToken), req)(ctx, m)
	if err != nil || shipped != r.Shipped {
		return errors.New("cleanup no longer authorized")
	}
	return nil
}
