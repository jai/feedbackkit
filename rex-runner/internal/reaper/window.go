package reaper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	Live         func(context.Context, state.RunManifest) bool
	Inspect      func(context.Context, state.RunManifest) (BuilderWindow, error)
	VerifyCommit func(context.Context, state.RunManifest, string) error
	SubmitExit   func(context.Context, state.RunManifest, int) error
	WaitForExit  func(context.Context, state.RunManifest, int) error
}

func (opts Options) closeShippedWindow(ctx context.Context, run *state.RunManifest, checkGit GitCheck) (string, error) {
	m := *run
	checks := opts.Windows
	window, err := checks.Inspect(ctx, m)
	if err != nil || !window.Present {
		return "", err
	}
	if _, err := resolveRunDir(opts.RunsDir, m.Dir); err != nil {
		return "", err
	}
	head, err := opts.windowHead(ctx, m, checkGit)
	if err != nil {
		return "", err
	}
	if err := checks.VerifyCommit(ctx, m, head); err != nil {
		return "", err
	}
	if window.IdlePID != 0 && m.ExitRequestedBlock == m.RexBlockID {
		return "", errors.New("exit already requested, awaiting confirmation")
	}
	if opts.DryRun {
		if err := opts.confirmWindow(ctx, m, window); err != nil {
			return "", err
		}
		if window.IdlePID != 0 {
			return fmt.Sprintf("shipped, git clean/pushed; would send /exit then close window %s", m.RexWindowID), nil
		}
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
	if err := opts.confirmWindow(ctx, m, window); err != nil {
		return "", err
	}
	if window.IdlePID != 0 {
		if err := checks.SubmitExit(ctx, m, window.IdlePID); err != nil {
			return "", err
		}
		// The directory lock is already held. Keep the report timestamp intact.
		m.ExitRequestedBlock = m.RexBlockID
		if err := state.WriteAtomic(state.ManifestPath(m.Dir), m); err != nil {
			return "", err
		}
		*run = m
		if err := checks.WaitForExit(ctx, m, window.IdlePID); err != nil {
			return "", err
		}
		// An agent may write files on exit. Check again before closing.
		after, err := opts.windowHead(ctx, m, checkGit)
		if err != nil {
			return "", err
		}
		if after != head {
			return "", errors.New("checkout changed during exit")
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

// Bind the report to the checkout inspected by the managed Git guard.
// A custom Git checker supplies its own verification through VerifyCommit.
func (opts Options) windowHead(ctx context.Context, m state.RunManifest, checkGit GitCheck) (string, error) {
	if clean, why := checkGit(ctx, m.Dir); !clean {
		return "", fmt.Errorf("window protected: %s", why)
	}
	if opts.verified == nil {
		return "", nil
	}
	dir, err := filepath.EvalSymlinks(m.Dir)
	if err != nil {
		return "", err
	}
	var head string
	for repo := range opts.verified {
		if !strings.HasPrefix(repo, dir+string(filepath.Separator)) {
			continue
		}
		if head != "" {
			return "", errors.New("multiple checkouts in run")
		}
		raw, err := runGit(ctx, repo, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return "", err
		}
		head = strings.TrimSpace(raw)
	}
	if head == "" {
		return "", errors.New("no checkout to verify")
	}
	return head, nil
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
