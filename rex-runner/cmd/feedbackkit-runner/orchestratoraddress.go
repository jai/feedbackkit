package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
)

var sessionUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var addressHost = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Use the live pane's SessionStart resume record. The configured or pinned ID can be stale
// when Rex restarts a process or an operator starts a fresh session in the existing tab.
func orchestratorThread(records []rex.ProgramResumeRecord) string {
	for _, record := range records {
		if !record.Chosen || !record.Trusted {
			continue
		}
		var runtime, option string
		switch record.Program {
		case "claude", "claude-switch":
			runtime, option = "claude-code", "--resume"
		case "agy", "antigravity":
			runtime, option = "antigravity", "--conversation"
		default:
			continue
		}
		for i, arg := range record.Command {
			id := ""
			if arg == option || (record.Program == "claude-switch" && i == 1 && arg == "resume") {
				if i+1 < len(record.Command) {
					id = record.Command[i+1]
				}
			} else if value, ok := strings.CutPrefix(arg, option+"="); ok {
				id = value
			}
			if sessionUUID.MatchString(id) {
				return runtime + ":" + strings.ToLower(id)
			}
		}
	}
	return ""
}

type orchestratorAddressSync struct {
	mu   sync.Mutex
	last string
}

// sync runs off the watchdog tick so the publisher cannot delay inbox routing.
// A failed publication is retried on the next tick.
func (s *orchestratorAddressSync) sync(ctx context.Context, cfg config.Config, rc *rex.Client, tab rex.CreatedWindow) error {
	if len(cfg.OrchestratorAddressCommand) == 0 || cfg.OrchestratorAddressHost == "" || tab.BlockID == "" || !s.mu.TryLock() {
		return nil
	}
	defer s.mu.Unlock()
	if !addressHost.MatchString(cfg.OrchestratorAddressHost) {
		return errors.New("orchestrator_address_host is not a valid host ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	records, err := rc.ProgramResumeRecords(ctx, tab.SessionID, tab.BlockID)
	if err != nil {
		return err
	}
	thread := orchestratorThread(records)
	if thread == "" {
		return nil // The app has not reported SessionStart yet.
	}
	address := "thread:" + cfg.OrchestratorAddressHost + "/" + thread
	command := cfg.OrchestratorAddressCommand
	args := append(slices.Clone(command[1:]), address)
	identity := command[0] + "\x00" + strings.Join(args, "\x00")
	if identity == s.last {
		return nil
	}
	cmd := exec.CommandContext(ctx, command[0], args...)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("address publisher command: %w", err)
	}
	s.last = identity
	return nil
}
