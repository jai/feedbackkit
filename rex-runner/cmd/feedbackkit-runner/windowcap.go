package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const rexWindowCap = 64

func openBuilderWindow(ctx context.Context, cfg config.Config, rc *rex.Client, sessionID, label, dir string, cmd []string, opts reaper.Options) (created rex.CreatedWindow, err error) {
	err = state.WithChatLock(cfg.StateDir, "builder-window-spawn", func() error {
		windows, err := rc.ListWindows(ctx, sessionID)
		if err != nil {
			return err
		}
		if len(windows) >= rexWindowCap {
			if err := freeBuilderWindow(ctx, cfg, sessionID, windows, opts); err != nil {
				return err
			}
		}
		created, err = rc.NewWindow(ctx, sessionID, label, dir, false, cmd)
		return err
	})
	return created, err
}

// At capacity, use the same shipment and checkout checks as the regular sweep.
func freeBuilderWindow(ctx context.Context, cfg config.Config, sessionID string, windows []rex.Window, opts reaper.Options) error {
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
	var held []string
	// ListAll returns newest-updated first. Free only one window.
	for _, m := range runs {
		if m.RexSessionID != sessionID || !live[m.RexWindowID] {
			continue
		}
		if !finishedForWindowCap(m.Status) {
			held = append(held, fmt.Sprintf("%s: status %s", m.ChatID, m.Status))
			continue
		}
		candidate, cancel := context.WithTimeout(ctx, 10*time.Second)
		note, err := closeReportedWindow(candidate, cfg, opts, m)
		cancel()
		if err == nil {
			log.Printf("Rex at capacity: %s: %s", m.ChatID, note)
			return nil
		}
		held = append(held, fmt.Sprintf("%s: %v", m.ChatID, err))
	}
	if len(held) == 0 {
		held = append(held, "no builder windows in this session")
	}
	return fmt.Errorf("Rex session has reached its %d-window cap; held: %s", rexWindowCap, strings.Join(held, "; "))
}

func finishedForWindowCap(status state.RunStatus) bool {
	return status == state.StatusDone
}

func builderPaneIdle(ctx context.Context, rc *rex.Client, sessionID, blockID string, pid int) bool {
	proc, err := rc.BlockProcess(ctx, sessionID, blockID)
	if err != nil || proc == nil {
		return false
	}
	if proc.Foreground == nil || proc.Foreground.PID != pid || !proc.Foreground.Is("codex", "claude", "claude-switch") {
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
		case "idle", "done":
			idle = idle || record.ID == ""
		default:
			return false
		}
	}
	return idle
}
