package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// Run on the checkout host. An SDK process can resume a transcript in a
// different pane or change directories. Never log the process arguments.
func builderGuard(rc *rex.Client) reaper.BuilderCheck {
	return func(ctx context.Context, m state.RunManifest) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := checkRexBuilder(ctx, rc, m); err != nil {
			return err
		}
		return checkLiveProcesses(ctx, m, 0)
	}
}

func checkLiveProcesses(ctx context.Context, m state.RunManifest, idlePID int) error {
	rows, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil || len(rows) == 0 {
		return errors.New("cannot inspect builder processes")
	}
	return checkOtherPIDs(m, string(rows), idlePID)
}

func checkBuilderPIDs(m state.RunManifest, rows string) error {
	return checkOtherPIDs(m, rows, 0)
}

func checkOtherPIDs(m state.RunManifest, rows string, idlePID int) error {
	physical, err := filepath.EvalSymlinks(m.Dir)
	if err != nil {
		return errors.New("cannot resolve run folder")
	}
	foundIdle := idlePID == 0
	for _, line := range strings.Split(rows, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, cmd, ok := strings.Cut(line, " ")
		pid, err := strconv.Atoi(id)
		if err != nil || pid < 0 || !ok {
			return errors.New("incomplete process listing")
		}
		if pid == idlePID && pid != 0 {
			foundIdle = true
		}
		if pid == idlePID && pid != 0 && m.SessionID != "" && !strings.Contains(cmd, m.SessionID) {
			return errors.New("foreground belongs to another session")
		}
		if pid == os.Getpid() || pid == 0 || pid == idlePID {
			continue
		}
		if (m.SessionID != "" && strings.Contains(cmd, m.SessionID)) ||
			(m.RexBlockID != "" && strings.Contains(cmd, m.RexBlockID)) ||
			strings.Contains(cmd, m.Dir) || strings.Contains(cmd, physical) {
			return fmt.Errorf("run or session held by PID %d", pid)
		}
	}
	if !foundIdle {
		return errors.New("foreground missing from process listing")
	}
	return nil
}

// A closed block alone is insufficient. The caller also checks live PIDs by
// agent session and path, including older Orca sessions without Rex metadata.
func checkRexBuilder(ctx context.Context, rc *rex.Client, m state.RunManifest) error {
	_, err := inspectBuilder(ctx, rc, m, false)
	return err
}

func inspectBuilder(ctx context.Context, rc *rex.Client, m state.RunManifest, allowIdle bool) (reaper.BuilderWindow, error) {
	var result reaper.BuilderWindow
	if m.RexSessionID == "" && m.RexWindowID == "" && m.RexBlockID == "" && m.SessionID != "" {
		return result, nil
	}
	if m.RexSessionID == "" || m.RexBlockID == "" {
		return result, errors.New("incomplete builder session identity")
	}
	sessions, err := rc.ListSessions(ctx)
	if err != nil || sessions == nil {
		return result, errors.New("cannot inspect Rex sessions")
	}
	found := false
	for _, s := range sessions {
		if s.SessionID == "" {
			return result, errors.New("unknown Rex session")
		}
		windows, err := rc.ListWindows(ctx, s.SessionID)
		if err != nil || windows == nil {
			return result, errors.New("cannot inspect Rex windows")
		}
		for _, w := range windows {
			if allowIdle && w.Label == m.ChatID && (s.SessionID != m.RexSessionID || w.WindowID != m.RexWindowID) {
				return result, errors.New("builder label duplicated or moved")
			}
			if s.SessionID == m.RexSessionID && w.WindowID == m.RexWindowID && (len(w.Layers) != 1 || len(w.Layers[0].Blocks) != 1 || w.Layers[0].Blocks[0].BlockID != m.RexBlockID) {
				return result, errors.New("builder window changed or shared")
			}
			for _, layer := range w.Layers {
				for _, b := range layer.Blocks {
					if b.BlockID != m.RexBlockID {
						continue
					}
					if found || m.RexSessionID != s.SessionID || (m.RexWindowID != "" && w.WindowID != m.RexWindowID) {
						return result, errors.New("builder block moved or duplicated")
					}
					if allowIdle && (w.Label != m.ChatID || m.RexWindowLabel != m.ChatID) {
						return result, errors.New("builder window label changed")
					}
					found = true
					result.Present = true
					proc, err := rc.BlockProcess(ctx, s.SessionID, b.BlockID)
					if err != nil || proc == nil {
						return result, errors.New("cannot inspect Rex block")
					}
					if proc.Foreground != nil {
						fg := proc.Foreground
						if allowIdle && !supportsAgentExit(m.Agent) {
							return result, errors.New("agent does not support verified /exit")
						}
						if allowIdle && m.ReportedPID != 0 && m.ReportedPID != fg.PID {
							return result, errors.New("builder foreground changed after report")
						}
						if allowIdle && fg.PID > 0 && matchesBuilderAgent(m.Agent, fg) && builderPaneIdle(ctx, rc, s.SessionID, b.BlockID, fg.PID) {
							result.IdlePID = fg.PID
							continue
						}
						return result, fmt.Errorf("Rex foreground PID %d", proc.Foreground.PID)
					}
					if proc.LastExit == nil {
						return result, errors.New("builder exit unconfirmed")
					}
				}
			}
		}
	}
	if !found && m.SessionID == "" {
		return result, errors.New("missing Rex block without agent session identity")
	}
	return result, nil
}
