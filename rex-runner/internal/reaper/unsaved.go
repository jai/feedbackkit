package reaper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// UnsavedFile is a file in a run folder that Git does not hold and no build recreates.
type UnsavedFile struct {
	Path  string // relative to the run folder
	Bytes int64
}

// rebuiltDirs are folders that package managers and compilers recreate.
var rebuiltDirs = map[string]bool{
	"node_modules": true, ".build": true, "DerivedData": true, ".pnpm-store": true, ".venv": true, "Pods": true,
	"__pycache__": true, ".pytest_cache": true, ".ruff_cache": true, ".mypy_cache": true,
}

func isRebuilt(rel string) bool {
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		if rebuiltDirs[part] {
			return true
		}
	}
	return filepath.Base(rel) == ".DS_Store"
}

// unsavedFiles lists what removing target would lose for good: files outside every
// checkout, and files a checkout ignores. The strict Git check covers the rest.
func unsavedFiles(ctx context.Context, runDir, target string) ([]UnsavedFile, error) {
	var found []UnsavedFile
	add := func(path string) error {
		rel, err := filepath.Rel(runDir, path)
		if err != nil {
			return err
		}
		if isRebuilt(rel) {
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		found = append(found, UnsavedFile{Path: rel, Bytes: info.Size()})
		return nil
	}
	err := filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return add(path)
		}
		if rebuiltDirs[d.Name()] {
			return fs.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		// Without exclude rules this lists untracked and ignored files alike.
		others, err := runGit(ctx, path, "ls-files", "--others", "-z")
		if err != nil {
			return fmt.Errorf("cannot list files outside Git: %w", err)
		}
		for _, name := range strings.Split(others, "\x00") {
			if name == "" {
				continue
			}
			if err := add(filepath.Join(path, name)); err != nil {
				return err
			}
		}
		return fs.SkipDir
	})
	return found, err
}

// keepUnsaved narrows plan to the entries that hold no unsaved file. Everything else
// stays where it is. Only a sweep on the checkout host narrows its plan.
func (opts Options) keepUnsaved(ctx context.Context, m state.RunManifest, plan cleanupPlan) (cleanupPlan, string, error) {
	if !opts.CheckoutHost {
		return plan, "", nil
	}
	saved := cleanupPlan{resolvedRunDir: plan.resolvedRunDir}
	var unsaved []UnsavedFile
	for i, target := range plan.targets {
		files, err := unsavedFiles(ctx, plan.resolvedRunDir, target)
		if err != nil {
			return cleanupPlan{}, "", fmt.Errorf("cannot list unsaved files: %w", err)
		}
		if len(files) != 0 {
			unsaved = append(unsaved, files...)
			continue
		}
		saved.targets = append(saved.targets, target)
		saved.relPaths = append(saved.relPaths, plan.relPaths[i])
		saved.bytes += entryDiskBytes(target)
	}
	if len(unsaved) == 0 {
		return saved, "", nil
	}
	if opts.RecordUnsaved != nil {
		if err := opts.RecordUnsaved(filepath.Base(m.Dir), unsaved); err != nil {
			return cleanupPlan{}, "", fmt.Errorf("cannot record unsaved files: %w", err)
		}
	}
	return saved, fmt.Sprintf("%d file(s) not in Git stay, first: %s", len(unsaved), unsaved[0].Path), nil
}

// removeSaved applies a narrowed plan under the host's delete lock. It lists unsaved
// files again first, because a run can gain one after its inspection.
func (opts Options) removeSaved(ctx context.Context, m state.RunManifest, plan cleanupPlan) error {
	for _, target := range plan.targets {
		files, err := unsavedFiles(ctx, plan.resolvedRunDir, target)
		if err != nil {
			return fmt.Errorf("cannot list unsaved files: %w", err)
		}
		if len(files) != 0 {
			return fmt.Errorf("unsaved file appeared during inspection: %s", files[0].Path)
		}
	}
	if err := applyCleanupPlan(opts, plan); err != nil {
		return err
	}
	for _, target := range plan.targets {
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			return errors.New("cleanup incomplete")
		}
	}
	return nil
}

// checkoutHostKept reports a run that an earlier cleaner kept because of its Git state.
// That state can have changed since, so the checkout host inspects it again.
func (opts Options) checkoutHostKept(m state.RunManifest) bool {
	return opts.CheckoutHost && m.Status == state.StatusKept && m.KeptReason != ""
}

// followUpOf reports whether folder belongs to a follow-up run of chat, such as
// fb_0123456789abcdef_metrics. Older manifests stored only the chat ID.
func followUpOf(folder, chat string) bool {
	return len(chat) == 19 && strings.HasPrefix(chat, "fb_") &&
		(strings.HasPrefix(folder, chat+"_") || strings.HasPrefix(folder, chat+"-"))
}

// lockRemoval takes the host's delete lock, so two cleaners never remove files at once.
func (opts Options) lockRemoval() (func(), error) {
	if opts.LockDir == "" {
		return func() {}, nil
	}
	if err := os.Mkdir(opts.LockDir, 0o700); err != nil {
		if os.IsExist(err) {
			return nil, errors.New("another cleanup holds the delete lock")
		}
		return nil, err
	}
	return func() { _ = os.Remove(opts.LockDir) }, nil
}

// nameRun labels the newest decision with its folder. Follow-up runs of one chat can
// share the stored chat ID, and a checkout host reports each of them.
func nameRun(decisions []Decision, folder string) {
	if n := len(decisions); n != 0 && folder != "" && decisions[n-1].RunID == "" {
		decisions[n-1].RunID = folder
	}
}
