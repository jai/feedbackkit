package reaper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// A missing window needs no action. A live window can only be an idle
// foreground agent or a pane with a confirmed exit.
type BuilderWindow struct {
	Present bool
	IdlePID int
}

type WindowChecks struct {
	Inspect      func(context.Context, state.RunManifest) (BuilderWindow, error)
	VerifyCommit BuilderCheck
	Exit         func(context.Context, state.RunManifest, int) error
}

func (opts Options) closeShippedWindow(ctx context.Context, m state.RunManifest, checkGit GitCheck) (string, error) {
	checks := opts.Windows
	window, err := checks.Inspect(ctx, m)
	if err != nil || !window.Present {
		return "", err
	}
	if err := checks.VerifyCommit(ctx, m); err != nil {
		return "", err
	}
	if clean, why := checkGit(ctx, m.Dir); !clean {
		return "", fmt.Errorf("window protected: %s", why)
	}
	if opts.verified != nil && len(opts.verified) == 0 {
		return "", errors.New("no checkout to verify")
	}
	if err := opts.confirmWindow(ctx, m, window); err != nil {
		return "", err
	}
	if opts.DryRun {
		return fmt.Sprintf("shipped, git clean/pushed; would close window %s", m.RexWindowID), nil
	}
	// Serialize competing reports and sweeps against manifest writes.
	dir, err := os.Open(m.Dir)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", errors.New("run busy")
	}
	if latest, err := state.Load(m.Dir); err != nil || latest != m {
		return "", errors.New("run changed during inspection")
	}
	if window.IdlePID != 0 {
		if err := checks.Exit(ctx, m, window.IdlePID); err != nil {
			return "", err
		}
		// An agent may write files on exit. Check again before closing.
		if clean, why := checkGit(ctx, m.Dir); !clean {
			return "", fmt.Errorf("window protected after exit: %s", why)
		}
		window.IdlePID = 0
		if err := opts.confirmWindow(ctx, m, window); err != nil {
			return "", err
		}
	}
	if err := opts.CloseWindow(ctx, m.RexSessionID, m.RexWindowID); err != nil {
		return "", fmt.Errorf("cannot close builder window: %w", err)
	}
	return "closed window " + m.RexWindowID, nil
}

func (opts Options) confirmWindow(ctx context.Context, m state.RunManifest, expected BuilderWindow) error {
	shipped, err := opts.Check(ctx, m)
	if err != nil || shipped != opts.Shipped {
		return errors.New("shipment changed during inspection")
	}
	pids, err := opts.CheckProcesses(ctx, m.Dir)
	if err != nil {
		return err
	}
	for _, pid := range pids {
		if pid <= 0 || pid != expected.IdlePID {
			return fmt.Errorf("folder held by process %d", pid)
		}
	}
	actual, err := opts.Windows.Inspect(ctx, m)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("builder window changed during inspection")
	}
	if latest, err := state.Load(m.Dir); err != nil || latest != m {
		return errors.New("run changed during inspection")
	}
	return nil
}
