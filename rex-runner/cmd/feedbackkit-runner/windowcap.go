package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const rexWindowCap = 64

func openBuilderWindow(ctx context.Context, cfg config.Config, rc *rex.Client, sessionID, label, dir string, cmd []string) (created rex.CreatedWindow, err error) {
	err = state.WithChatLock(cfg.StateDir, "builder-window-spawn", func() error {
		windows, err := rc.ListWindows(ctx, sessionID)
		if err != nil {
			return err
		}
		if len(windows) >= rexWindowCap {
			if err := freeBuilderWindow(ctx, cfg, rc, sessionID, windows); err != nil {
				return err
			}
		}
		created, err = rc.NewWindow(ctx, sessionID, label, dir, false, cmd)
		return err
	})
	return created, err
}

// At capacity, use the same shipment and checkout checks as the regular sweep.
func freeBuilderWindow(ctx context.Context, cfg config.Config, rc *rex.Client, sessionID string, windows []rex.Window) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	live := map[string]bool{}
	for _, win := range windows {
		live[win.WindowID] = true
	}
	runs, err := state.ListAll(cfg.RunsDir)
	if err != nil {
		return err
	}
	slices.SortStableFunc(runs, func(a, b state.RunManifest) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, m := range runs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !finishedForWindowCap(m.Status) || m.RexSessionID != sessionID || !live[m.RexWindowID] {
			continue
		}
		if closeReportedWindow(ctx, cfg, rc, m) {
			return nil
		}
	}
	return fmt.Errorf("Rex session has reached its %d-window cap; no verified builder tab to close", rexWindowCap)
}

func finishedForWindowCap(status state.RunStatus) bool {
	return status == state.StatusDone
}

func builderPaneIdle(ctx context.Context, rc *rex.Client, sessionID, blockID string) bool {
	proc, err := rc.BlockProcess(ctx, sessionID, blockID)
	if err != nil || proc == nil {
		return false
	}
	if proc.Foreground == nil {
		return proc.LastExit != nil
	}
	if !proc.Foreground.Is(agentProgramNames...) {
		return false
	}

	screen, err := rc.Capture(ctx, sessionID, blockID)
	if err != nil || rex.DialogMarker(screen) != "" || containsMarker(strings.Join(normalizedScreenTail(screen), "\n"), []string{"esc to interrupt", "ctrl+c to interrupt"}) {
		return false
	}
	records, err := rc.ProgramStatus(ctx, sessionID, blockID)
	if err != nil {
		return false
	}
	idle := false
	for _, record := range records {
		switch record.State {
		case "working", "blocked", "error":
			return false
		case "idle", "done":
			idle = idle || record.ID == ""
		}
	}
	return idle
}
