package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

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
			if err := freeBuilderWindow(ctx, cfg.RunsDir, rc, sessionID, windows); err != nil {
				return err
			}
		}
		created, err = rc.NewWindow(ctx, sessionID, label, dir, false, cmd)
		return err
	})
	return created, err
}

// freeBuilderWindow closes one old idle tab at capacity. Run files and unpushed work stay on disk.
func freeBuilderWindow(ctx context.Context, runsDir string, rc *rex.Client, sessionID string, windows []rex.Window) error {
	runs, err := state.ListAll(runsDir)
	if err != nil {
		return err
	}
	live := make(map[string]rex.Window, len(windows))
	for _, win := range windows {
		live[win.WindowID] = win
	}
	protected := map[string]bool{}
	for _, run := range runs {
		if run.RexSessionID == sessionID && !finishedForWindowCap(run.Status) {
			protected[run.RexWindowID] = true
		}
	}
	slices.SortStableFunc(runs, func(a, b state.RunManifest) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, run := range runs {
		win, exists := live[run.RexWindowID]
		if !exists || protected[run.RexWindowID] || run.RexSessionID != sessionID || !finishedForWindowCap(run.Status) {
			continue
		}
		// A split tab may contain another task. Require the original, sole builder pane.
		if run.RexBlockID == "" || len(win.Layers) != 1 || len(win.Layers[0].Blocks) != 1 ||
			win.Layers[0].Blocks[0].BlockID != run.RexBlockID {
			continue
		}
		current, err := state.Load(run.Dir)
		if err != nil || !finishedForWindowCap(current.Status) || current.RexSessionID != sessionID ||
			current.RexWindowID != run.RexWindowID || current.RexBlockID != run.RexBlockID {
			continue
		}
		if !builderPaneIdle(ctx, rc, sessionID, run.RexBlockID) {
			continue
		}
		if err := rc.CloseWindow(ctx, sessionID, run.RexWindowID); err != nil {
			return fmt.Errorf("free a Rex window for the build: %w", err)
		}
		log.Printf("Rex session at capacity: closed idle builder tab for %s", run.ChatID)
		return nil
	}
	return fmt.Errorf("Rex session has reached its %d-window cap; no idle finished builder tab to close", rexWindowCap)
}

func finishedForWindowCap(status state.RunStatus) bool {
	return status == state.StatusDone || status == state.StatusStopped || status == state.StatusFailed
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
		case "working", "blocked":
			return false
		case "idle", "done":
			idle = idle || record.ID == ""
		}
	}
	return idle
}
