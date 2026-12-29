package reaper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// Decision records what the reaper did (or would do under dry-run) for one run.
type Decision struct {
	Complete     bool // only after verifying that no cleanup targets remain
	ChatID       string
	CheckoutHost string // present for an imported remote inventory decision
	RunID        string // physical folder ID when it differs from the stored chat ID
	Action       string // skipped | kept | reaped | wiped
	Reason       string
	RemovedPaths []string // relative paths removed (or that would be removed under dry-run)
	BytesFreed   int64    // bytes freed (or that would be freed under dry-run)
}

// GitCheck inspects a run folder for uncommitted changes, stashes or unpushed commits
// in any git checkout inside it.
type GitCheck func(ctx context.Context, dir string) (clean bool, reason string)

// WindowCloser closes an open Rex window by ID.
type WindowCloser func(ctx context.Context, sessionID, windowID string) error

// ProcessStopper ends processes still working in a run folder after its window closed,
// and reports an error when one survives.
type ProcessStopper func(ctx context.Context, dir string) error

// ProcessChecker reports PIDs currently working inside a run folder without killing them.
type ProcessChecker func(ctx context.Context, dir string) ([]int, error)

// RemoteSweep evaluates one remote run on the machine that owns its files.
type RemoteSweep func(context.Context, state.RunManifest, Options) (Decision, error)

// BuilderCheck checks session and process identity on the checkout host.
type BuilderCheck func(context.Context, state.RunManifest) error

// Options controls a reaper sweep.
type Options struct {
	CheckBuilder BuilderCheck
	verified     verifiedOrigins
	Match        func(state.RunManifest) bool
	// Check returns a verified shipment time, or an error when a run is protected.
	Check                   func(context.Context, state.RunManifest) (int64, error)
	Shipped                 int64
	PurgeAt                 int64
	Remote                  RemoteSweep
	WorkerChat, WorkerBlock string
	IncludeActive           bool
	StopHeld                bool
	RunsDir                 string
	TTL                     time.Duration
	DryRun                  bool
	Now                     time.Time
	// MaxRuns caps how many eligible runs are evaluated per sweep (0 means unlimited).
	MaxRuns int
	// Cursor lets consecutive bounded sweeps advance past persistent skips.
	Cursor      *string
	CheckGit    GitCheck
	CloseWindow WindowCloser
	// Windows enables managed closure independently of folder cleanup.
	Windows    *WindowChecks
	WindowOnly bool
	// StopProcesses defaults to DefaultStopProcesses.
	StopProcesses ProcessStopper
	// CheckProcesses defaults to DefaultCheckProcesses.
	CheckProcesses ProcessChecker
}

// Sweep reaps idle finished runs and cleans leftovers from earlier reaps.
// Both modes check eligibility before changing a manifest, window or process.
// Relinquished runs belong to their new owner regardless of the options.
func Sweep(ctx context.Context, opts Options) ([]Decision, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if opts.TTL <= 0 {
		opts.TTL = 24 * time.Hour
	}
	if opts.Check != nil {
		// The managed runner never takes over a live or unreported builder.
		opts.IncludeActive = false
		opts.StopHeld = false
		if opts.Windows == nil || opts.PurgeAt != 0 {
			opts.CloseWindow = nil
		}
	}
	checkGit := opts.CheckGit
	if checkGit == nil {
		checkGit = DefaultGitCheck
		if opts.Check != nil {
			opts.verified = make(verifiedOrigins)
			checkGit = func(ctx context.Context, dir string) (bool, string) { return opts.verified.inspect(ctx, dir, false) }
		}
	}
	if opts.StopProcesses == nil {
		opts.StopProcesses = DefaultStopProcesses
	}
	if opts.CheckProcesses == nil {
		opts.CheckProcesses = DefaultCheckProcesses
	}

	runs, err := state.ListAll(opts.RunsDir)
	if err != nil {
		return nil, err
	}
	if opts.Cursor != nil && *opts.Cursor != "" {
		for i, m := range runs {
			if m.Dir == *opts.Cursor {
				runs = append(runs[i+1:], runs[:i+1]...)
				break
			}
		}
	}
	var decisions []Decision
	processed := 0
	take := func(dir string) bool {
		if opts.MaxRuns > 0 && processed >= opts.MaxRuns {
			return false
		}
		processed++
		if opts.Cursor != nil {
			*opts.Cursor = dir
		}
		return true
	}
	for _, m := range runs {
		if opts.Match != nil && !opts.Match(m) {
			continue
		}
		current := opts
		if opts.Check != nil {
			root, err := managedRunRoot(opts.RunsDir, m.Dir, m.ChatID)
			if err != nil {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: err.Error()})
				continue
			}
			if m.Host == "" {
				// Use the verified parent's spelling for the existing cleanup path checks.
				current.RunsDir = root
			}
		}
		if m.Status == state.StatusRelinquished {
			continue
		}
		if m.Worker || opts.WorkerChat != "" {
			if !m.Worker || m.ChatID != opts.WorkerChat || m.RexBlockID != opts.WorkerBlock || m.Dir != filepath.Join(opts.RunsDir, m.ChatID) {
				continue
			}
		}
		if !m.IsTerminal() && (m.Status != state.StatusActive || !opts.IncludeActive) {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: "status is " + string(m.Status)})
			continue
		}
		if opts.Check != nil && (strings.TrimSpace(m.Summary) == "" || m.ReportPending) {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: "no completed builder report"})
			continue
		}
		var leftover cleanupPlan
		if m.Status == state.StatusReaped && m.Host == "" {
			var err error
			leftover, err = planRunCleanup(current.RunsDir, m.Dir)
			if err != nil {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder refused: " + err.Error()})
				continue
			}
			if len(leftover.targets) == 0 {
				if opts.PurgeAt != 0 || opts.WorkerChat != "" {
					if reason := opts.inUse(ctx, m); reason != "" {
						decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: reason})
						continue
					}
					decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "empty", Complete: true})
				}
				continue
			}
		}
		if m.Host != "" && (opts.Remote == nil || (m.Status == state.StatusReaped && opts.PurgeAt == 0)) {
			continue
		}
		age := opts.Now.Sub(m.UpdatedAt)
		young := m.Status != state.StatusReaped && age < opts.TTL
		if young && (m.Status != state.StatusDone || (opts.Check == nil && opts.Shipped == 0)) {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: fmt.Sprintf("idle %s < ttl %s", age.Truncate(time.Second), opts.TTL)})
			continue
		}
		window := opts.Check != nil && opts.CloseWindow != nil && m.Status == state.StatusDone &&
			strings.HasPrefix(m.ChatID, "fb_") && m.RexWindowID != "" && m.RexBlockID != "" && m.RexSessionID != ""
		if opts.WindowOnly && !window {
			continue
		}
		// The checkout budget must not postpone closing a verified window.
		if !opts.WindowOnly && !take(m.Dir) {
			if !window || (opts.Windows.Live != nil && !opts.Windows.Live(ctx, m)) {
				continue
			}
			current.WindowOnly = true
		}
		if opts.Check != nil {
			shipped, err := opts.Check(ctx, m)
			if err != nil {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: err.Error()})
				continue
			}
			current.Shipped = shipped
		}
		shipped := current.Shipped > 0 && current.Shipped >= m.UpdatedAt.UnixMilli()
		// A report may follow the evaluation. The window path verifies the
		// exact reported commit separately, even when cleanup must wait.
		windowShipped := window && (shipped || (current.Shipped > 0 && !m.CreatedAt.IsZero() && current.Shipped >= m.CreatedAt.UnixMilli()))
		if young && !shipped && !windowShipped {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: "awaiting shipment or idle TTL"})
			continue
		}
		if young && !shipped {
			current.WindowOnly = true
		}
		if current.WindowOnly && !windowShipped {
			continue
		}
		if m.Host != "" {
			// Only the remote worker can inspect the actual checkout.
			d, err := opts.Remote(ctx, m, current)
			if err != nil {
				d = Decision{ChatID: m.ChatID, Action: "skipped", Reason: "remote reap failed: " + err.Error()}
			}
			decisions = append(decisions, d)
			continue
		}
		var windowNote string
		if windowShipped {
			note, err := current.closeShippedWindow(ctx, &m, checkGit)
			if err != nil {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: err.Error()})
				continue
			}
			windowNote = note
			if current.WindowOnly || (opts.DryRun && note != "") {
				if note != "" {
					d := Decision{ChatID: m.ChatID, Action: "window", Reason: note}
					if !current.WindowOnly {
						plan, err := planRunCleanup(current.RunsDir, m.Dir)
						if err == nil && len(plan.relPaths) > 0 {
							d.Action = "reaped"
							d.RemovedPaths = plan.relPaths
							d.BytesFreed = plan.bytes
							d.Reason += fmt.Sprintf("; would remove %s (%s)", strings.Join(plan.relPaths, ", "), FormatBytes(plan.bytes))
						}
					}
					decisions = append(decisions, d)
				}
				continue
			}
		}
		withWindow := func(reason string) string {
			if windowNote != "" {
				return windowNote + "; " + reason
			}
			return reason
		}
		if reason := opts.inUse(ctx, m); reason != "" {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: withWindow(reason)})
			continue
		}
		if m.Status == state.StatusReaped {
			if d, ok := wipeReaped(ctx, current, checkGit, m, leftover); ok {
				decisions = append(decisions, d)
			}
			continue
		}
		if reason := opts.processSkipReason(ctx, m.Dir); reason != "" {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: withWindow(reason)})
			continue
		}
		clean, reason := checkGit(ctx, m.Dir)
		var plan cleanupPlan
		if clean {
			var planErr error
			plan, planErr = planRunCleanup(current.RunsDir, m.Dir)
			if planErr != nil {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: withWindow("folder refused: " + planErr.Error())})
				continue
			}
		}
		// Git inspection and walking a large checkout can take minutes.
		if skip := opts.processSkipReason(ctx, m.Dir); skip != "" {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: withWindow(skip)})
			continue
		}
		before := m
		if opts.DryRun {
			if current, err := state.Load(m.Dir); err != nil || current != m {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: "run changed during inspection"})
				continue
			}
		}
		if !clean {
			if !opts.DryRun && opts.Check == nil {
				m.Status, m.KeptReason = state.StatusKept, reason
				if err := state.SaveIfUnchanged(before, m); err != nil {
					decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: err.Error()})
					continue
				}
			}
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "kept", Reason: withWindow(reason)})
			continue
		}

		if reason := current.recheck(ctx, m); reason != "" {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: withWindow(reason)})
			continue
		}
		why := fmt.Sprintf("%s, idle past TTL, git clean/pushed", m.Status)
		if young {
			why = "shipped, git clean/pushed"
		}
		if windowNote != "" {
			why += "; " + windowNote
		}
		if opts.DryRun {
			if len(plan.relPaths) > 0 {
				why += fmt.Sprintf("; would remove %s (%s)", strings.Join(plan.relPaths, ", "), FormatBytes(plan.bytes))
			} else {
				why += "; already clean"
			}
			decisions = append(decisions, Decision{
				ChatID:       m.ChatID,
				Action:       "reaped",
				Reason:       why,
				RemovedPaths: plan.relPaths,
				BytesFreed:   plan.bytes,
			})
			continue
		}

		m.Status = state.StatusReaped
		m.KeptReason = ""
		m.StuckReason = ""
		if err := state.SaveIfUnchanged(before, m); err != nil {
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: withWindow(err.Error())})
			continue
		}

		if opts.Check == nil && opts.CloseWindow != nil && m.RexSessionID != "" && m.RexWindowID != "" {
			_ = opts.CloseWindow(ctx, m.RexSessionID, m.RexWindowID)
		}
		if err := opts.releaseFolder(ctx, m.Dir); err != nil {
			decisions = append(decisions, Decision{
				ChatID: m.ChatID,
				Action: "skipped",
				Reason: why + "; folder kept: " + err.Error(),
			})
			continue
		}
		if err := applyAndVerify(ctx, current, m, plan); err != nil {
			why += "; folder not emptied: " + err.Error()
			decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "skipped", Reason: why})
			continue
		}
		if len(plan.relPaths) > 0 {
			why += fmt.Sprintf("; removed %s (%s)", strings.Join(plan.relPaths, ", "), FormatBytes(plan.bytes))
		} else {
			why += "; folder emptied"
		}
		decisions = append(decisions, Decision{
			ChatID:       m.ChatID,
			Action:       "reaped",
			Complete:     true,
			Reason:       why,
			RemovedPaths: plan.relPaths,
			BytesFreed:   plan.bytes,
		})
	}
	return decisions, nil
}

// managedRunRoot verifies the direct parent and returns its resolved spelling.
func managedRunRoot(runsDir, dir, chatID string) (string, error) {
	if filepath.Base(dir) != chatID {
		return "", errors.New("run folder name does not match the chat ID")
	}
	if filepath.Clean(dir) != dir {
		return "", errors.New("run folder path is not clean")
	}
	root, err := os.Stat(runsDir)
	if err != nil {
		return "", fmt.Errorf("cannot inspect configured runs root: %w", err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return "", fmt.Errorf("cannot inspect run parent: %w", err)
	}
	info, err := os.Stat(parent)
	if err != nil {
		return "", fmt.Errorf("cannot inspect run parent: %w", err)
	}
	if !root.IsDir() || !os.SameFile(root, info) {
		return "", errors.New("run folder is outside the configured runs root")
	}
	return parent, nil
}

func (opts Options) processSkipReason(ctx context.Context, dir string) string {
	pids, err := opts.CheckProcesses(ctx, dir)
	if err != nil {
		return "process check failed: " + err.Error()
	}
	if len(pids) > 0 && !opts.StopHeld {
		return fmt.Sprintf("folder held by processes %v", pids)
	}
	return ""
}

// Recheck just before deletion. A process may have entered after the preview
// check, and only an explicit override permits sending it a signal.
func (opts Options) releaseFolder(ctx context.Context, dir string) error {
	if opts.StopHeld {
		return opts.StopProcesses(ctx, dir)
	}
	if reason := opts.processSkipReason(ctx, dir); reason != "" {
		return errors.New(reason)
	}
	return nil
}

// wipeReaped cleans heavy checkouts/build dirs from a run reaped earlier once its checkouts
// are clean and pushed, while preserving run.json and proof media.
func wipeReaped(ctx context.Context, opts Options, checkGit GitCheck, m state.RunManifest, plan cleanupPlan) (Decision, bool) {
	if len(plan.targets) == 0 {
		return Decision{}, false
	}
	if reason := opts.processSkipReason(ctx, m.Dir); reason != "" {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, " + reason}, true
	}
	clean, reason := checkGit(ctx, m.Dir)
	if reason := opts.processSkipReason(ctx, m.Dir); reason != "" {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, " + reason}, true
	}
	if !clean {
		if !opts.DryRun && opts.Check == nil && m.KeptReason != reason {
			m.KeptReason = reason
			_ = state.WriteAtomic(state.ManifestPath(m.Dir), m)
		}
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder kept: " + reason}, true
	}
	if opts.DryRun {
		return Decision{
			ChatID:       m.ChatID,
			Action:       "wiped",
			Reason:       fmt.Sprintf("reaped earlier, git clean/pushed; would remove %s (%s)", strings.Join(plan.relPaths, ", "), FormatBytes(plan.bytes)),
			RemovedPaths: plan.relPaths,
			BytesFreed:   plan.bytes,
		}, true
	}
	if reason := opts.recheck(ctx, m); reason != "" {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: reason}, true
	}
	if err := opts.releaseFolder(ctx, m.Dir); err != nil {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder kept: " + err.Error()}, true
	}
	if err := applyAndVerify(ctx, opts, m, plan); err != nil {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder not emptied: " + err.Error()}, true
	}
	if m.KeptReason != "" {
		m.KeptReason = ""
		_ = state.WriteAtomic(state.ManifestPath(m.Dir), m)
	}
	return Decision{
		ChatID:       m.ChatID,
		Action:       "wiped",
		Complete:     true,
		Reason:       fmt.Sprintf("reaped earlier, git clean/pushed; removed %s (%s)", strings.Join(plan.relPaths, ", "), FormatBytes(plan.bytes)),
		RemovedPaths: plan.relPaths,
		BytesFreed:   plan.bytes,
	}, true
}

// proofMediaExts are media file extensions preserved during checkout reaping.
var proofMediaExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true, ".heic": true,
	".mp4": true, ".mov": true, ".webm": true, ".m4v": true,
}

// proofDirNames are top-level folder names scanned for proof media files to preserve.
var proofDirNames = map[string]bool{
	"proofs": true, "shots": true, "screenshots": true, "captures": true, "pictures": true, "media": true,
}

func isProofMediaFile(name string) bool {
	return proofMediaExts[strings.ToLower(filepath.Ext(name))]
}

func isProofDirName(name string) bool {
	return proofDirNames[strings.ToLower(name)]
}

type cleanupPlan struct {
	resolvedRunDir string
	targets        []string
	relPaths       []string
	bytes          int64
}

// resolveRunDir verifies that dir is a real (non-symlink) direct child of RunsDir after
// resolving symlinks on both paths, refusing anything that escapes RunsDir.
func resolveRunDir(runsDir, dir string) (string, error) {
	if strings.TrimSpace(runsDir) == "" {
		return "", fmt.Errorf("runs dir is empty")
	}
	absRuns, err := filepath.Abs(runsDir)
	if err != nil {
		return "", err
	}
	resolvedRuns, err := filepath.EvalSymlinks(absRuns)
	if err != nil {
		return "", err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			parentResolved, pErr := filepath.EvalSymlinks(filepath.Dir(absDir))
			if pErr != nil || parentResolved != resolvedRuns {
				return "", fmt.Errorf("%s is not a run folder in %s", absDir, resolvedRuns)
			}
			return filepath.Join(resolvedRuns, filepath.Base(absDir)), nil
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing symlink run folder %s", absDir)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", absDir)
	}
	resolvedDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return "", err
	}
	if resolvedDir == resolvedRuns || filepath.Dir(resolvedDir) != resolvedRuns {
		return "", fmt.Errorf("%s escapes runs dir %s", resolvedDir, resolvedRuns)
	}
	return resolvedDir, nil
}

// planRunCleanup builds the deterministic list of paths to remove inside dir while preserving
// run.json and proof media (images/videos at root or inside proof folders).
func planRunCleanup(runsDir, dir string) (cleanupPlan, error) {
	resolvedDir, err := resolveRunDir(runsDir, dir)
	if err != nil {
		return cleanupPlan{}, err
	}
	entries, err := os.ReadDir(resolvedDir)
	if err != nil {
		if os.IsNotExist(err) {
			return cleanupPlan{resolvedRunDir: resolvedDir}, nil
		}
		return cleanupPlan{}, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	plan := cleanupPlan{resolvedRunDir: resolvedDir}
	for _, e := range entries {
		name := e.Name()
		if name == state.ManifestName {
			continue
		}
		full := filepath.Join(resolvedDir, name)
		isSymlink := e.Type()&os.ModeSymlink != 0
		if !isSymlink && !e.IsDir() && isProofMediaFile(name) {
			continue
		}
		if !isSymlink && e.IsDir() && isProofDirName(name) {
			subTargets, hasMedia := planProofSubtree(full)
			if !hasMedia {
				plan.targets = append(plan.targets, full)
				plan.relPaths = append(plan.relPaths, name)
				plan.bytes += entryDiskBytes(full)
				continue
			}
			for _, sub := range subTargets {
				rel, relErr := filepath.Rel(resolvedDir, sub)
				if relErr != nil {
					rel = filepath.Base(sub)
				}
				plan.targets = append(plan.targets, sub)
				plan.relPaths = append(plan.relPaths, rel)
				plan.bytes += entryDiskBytes(sub)
			}
			continue
		}
		plan.targets = append(plan.targets, full)
		plan.relPaths = append(plan.relPaths, name)
		plan.bytes += entryDiskBytes(full)
	}
	return plan, nil
}

// planProofSubtree inspects a proof directory without following symlinks. It keeps every
// proof media file and marks non-media entries (such as .xcresult bundles or build logs)
// for removal. It returns the targets to delete and whether any proof media exists inside.
func planProofSubtree(dir string) ([]string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var targets []string
	hasMedia := false
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		isSymlink := e.Type()&os.ModeSymlink != 0
		if !isSymlink && !e.IsDir() && isProofMediaFile(e.Name()) {
			hasMedia = true
			continue
		}
		if !isSymlink && e.IsDir() && !strings.HasSuffix(strings.ToLower(e.Name()), ".xcresult") {
			subTargets, subHasMedia := planProofSubtree(full)
			if subHasMedia {
				hasMedia = true
				targets = append(targets, subTargets...)
				continue
			}
		}
		targets = append(targets, full)
	}
	return targets, hasMedia
}

// entryDiskBytes sums regular file sizes under path without following symlinks.
func entryDiskBytes(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return info.Size()
	}
	var total int64
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if fi, statErr := d.Info(); statErr == nil {
				total += fi.Size()
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if fi, statErr := d.Info(); statErr == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

// emptyRunDir removes removable entries inside dir while keeping run.json and proof media.
// It resolves symlinks and refuses any folder outside RunsDir. Dry-run changes nothing.
func emptyRunDir(opts Options, dir string) error {
	plan, err := planRunCleanup(opts.RunsDir, dir)
	if err != nil {
		return err
	}
	return applyCleanupPlan(opts, plan)
}

func applyCleanupPlan(opts Options, plan cleanupPlan) error {
	if opts.DryRun || len(plan.targets) == 0 {
		return nil
	}
	prefix := plan.resolvedRunDir + string(filepath.Separator)
	for _, target := range plan.targets {
		cleanTarget := filepath.Clean(target)
		if !strings.HasPrefix(cleanTarget, prefix) {
			return fmt.Errorf("refusing path %s outside %s", cleanTarget, plan.resolvedRunDir)
		}
		if err := os.RemoveAll(cleanTarget); err != nil {
			return err
		}
	}
	return nil
}

// FormatBytes formats a byte count in concise human-readable IEC units.
func FormatBytes(n int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n >= gib:
		return fmt.Sprintf("%.2f GiB", float64(n)/float64(gib))
	case n >= mib:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(mib))
	case n >= kib:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(kib))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// DefaultCheckProcesses returns PIDs currently holding dir without sending any signal.
func DefaultCheckProcesses(ctx context.Context, dir string) ([]int, error) {
	return processesIn(ctx, dir)
}

// lsofPath is absolute because launchd starts the runner with a PATH that lacks /usr/sbin.
const lsofPath = "/usr/sbin/lsof"

// processesIn returns the ids of processes whose working folder is dir or inside it.
func processesIn(ctx context.Context, dir string) ([]int, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	// lsof reports resolved paths (/private/var, not /var).
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		abs = resolved
	}
	out, err := exec.CommandContext(ctx, lsofPath, "-w", "-d", "cwd", "-Fpn").Output()
	if err != nil {
		return nil, fmt.Errorf("lsof: %w", err)
	}
	var pids []int
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n"):
			cwd := line[1:]
			if pid > 0 && pid != os.Getpid() && (cwd == abs || strings.HasPrefix(cwd, abs+string(filepath.Separator))) {
				pids = append(pids, pid)
			}
		}
	}
	return pids, nil
}

// DefaultStopProcesses sends TERM to every process still working in dir, waits up to
// 10 s, then sends KILL to the rest. It fails when a process survives.
func DefaultStopProcesses(ctx context.Context, dir string) error {
	pids, err := processesIn(ctx, dir)
	if err != nil || len(pids) == 0 {
		return err
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	for wait := 0; wait < 20; wait++ {
		if pids, err = processesIn(ctx, dir); err != nil || len(pids) == 0 {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	time.Sleep(time.Second)
	if pids, err = processesIn(ctx, dir); err == nil && len(pids) > 0 {
		return fmt.Errorf("processes %v still running in it", pids)
	}
	return err
}

// skipDirs are rebuildable folders the checkout search does not descend into.
var skipDirs = map[string]bool{
	"node_modules": true, ".build": true, "build": true, "DerivedData": true,
	"derived": true, ".pnpm-store": true, ".venv": true, "Pods": true,
}

// maxRepoDepth bounds how deep the checkout search looks below the run folder.
const maxRepoDepth = 4

// FindCheckouts returns every git checkout (a folder holding a .git directory or file)
// at most maxRepoDepth levels below dir, dir itself included.
func FindCheckouts(dir string) ([]string, error) {
	var repos []string
	root := filepath.Clean(dir)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && skipDirs[d.Name()] {
			return fs.SkipDir
		}
		if d.Name() == ".git" {
			return fs.SkipDir
		}
		if _, statErr := os.Lstat(filepath.Join(path, ".git")); statErr == nil {
			repos = append(repos, path)
		}
		rel, _ := filepath.Rel(root, path)
		if rel != "." && strings.Count(rel, string(filepath.Separator))+1 >= maxRepoDepth {
			return fs.SkipDir
		}
		return nil
	})
	return repos, err
}

// DefaultGitCheck verifies that every git checkout inside a run folder holds none of the
// run's own work outside origin: no uncommitted edits, no stash made since the run started,
// and no commit on HEAD or on a branch named for the run that origin lacks. Run checkouts are
// often copied from a local repository, so other branches and older stashes are not the run's.
// A commit counts as pushed when origin has it, or a patch-identical commit on its default branch.
func DefaultGitCheck(ctx context.Context, dir string) (bool, string) {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return true, "folder already gone"
	}
	repos, err := FindCheckouts(dir)
	if err != nil {
		return false, fmt.Sprintf("searching for checkouts failed: %v", err)
	}
	if len(repos) == 0 {
		return true, "no git checkouts"
	}
	run := runScope{chatID: chatIDOf(filepath.Base(dir))}
	if m, err := state.Load(dir); err == nil {
		run.since = m.CreatedAt
		if m.ChatID != "" {
			run.chatID = chatIDOf(m.ChatID)
		}
	}
	for _, repo := range repos {
		if clean, reason := checkRepo(ctx, dir, repo, run); !clean {
			return false, reason
		}
	}
	return true, "clean"
}

// runScope says which branches and stashes in a checkout belong to the run.
type runScope struct {
	chatID string    // fb_<16 hex>; branches whose name contains it are the run's
	since  time.Time // stashes made before the run started came with the copied repository
}

// chatIDOf trims a run folder or chat name such as fb_8e85fbbe0a10cb36_idle to fb_8e85fbbe0a10cb36.
func chatIDOf(name string) string {
	if strings.HasPrefix(name, "fb_") && len(name) >= 19 {
		return name[:19]
	}
	return name
}

func checkRepo(ctx context.Context, runDir, repo string, run runScope) (bool, string) {
	name, _ := filepath.Rel(runDir, repo)
	if name == "." {
		name = filepath.Base(repo)
	}
	statusOut, err := runGit(ctx, repo, "status", "--porcelain")
	if err != nil {
		return false, fmt.Sprintf("%s: git status failed: %v", name, err)
	}
	for _, line := range strings.Split(statusOut, "\n") {
		trimmed := strings.TrimSpace(line)
		// Ignore our own run.json manifest when judging repo cleanliness.
		if trimmed == "" || strings.HasSuffix(trimmed, state.ManifestName) {
			continue
		}
		return false, fmt.Sprintf("%s: uncommitted changes", name)
	}
	stashes, err := runGit(ctx, repo, "stash", "list", "--format=%ct")
	if err != nil {
		return false, fmt.Sprintf("%s: git stash list failed: %v", name, err)
	}
	for _, line := range strings.Fields(stashes) {
		var at int64
		if _, scanErr := fmt.Sscan(line, &at); scanErr != nil || run.since.IsZero() || !time.Unix(at, 0).Before(run.since) {
			return false, fmt.Sprintf("%s: stashed changes", name)
		}
	}
	refs := []string{"HEAD"}
	if run.chatID != "" {
		branches, err := runGit(ctx, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads")
		if err != nil {
			return false, fmt.Sprintf("%s: listing branches failed: %v", name, err)
		}
		for _, b := range strings.Fields(branches) {
			if strings.Contains(b, run.chatID) {
				refs = append(refs, b)
			}
		}
	}
	unpushed, err := unpushedCommits(ctx, repo, refs)
	if err != nil {
		// No origin remote configured -> keep safely rather than guessing.
		return false, fmt.Sprintf("%s: git unpushed check failed: %v", name, err)
	}
	if unpushed > 0 {
		return false, fmt.Sprintf("%s: %d unpushed commit(s)", name, unpushed)
	}
	return true, "clean"
}

// unpushedCommits counts commits on refs that origin lacks. It fetches origin before
// counting anything as unpushed, and drops commits whose patch is already on origin's
// default branch (a rebased push lands under a new hash).
func unpushedCommits(ctx context.Context, repo string, refs []string) (int, error) {
	missing := func() (map[string]bool, error) {
		args := append([]string{"rev-list"}, refs...)
		out, err := runGit(ctx, repo, append(args, "--not", "--remotes=origin")...)
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for _, h := range strings.Fields(out) {
			set[h] = true
		}
		return set, nil
	}
	set, err := missing()
	if err != nil || len(set) == 0 {
		return 0, err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	_, _ = runGit(fetchCtx, repo, "fetch", "--quiet", "origin")
	cancel()
	if set, err = missing(); err != nil || len(set) == 0 {
		return 0, err
	}
	upstream := "origin/main"
	if head, err := runGit(ctx, repo, "rev-parse", "--abbrev-ref", "origin/HEAD"); err == nil && strings.TrimSpace(head) != "" {
		upstream = strings.TrimSpace(head)
	}
	notLanded := map[string]bool{}
	for _, ref := range refs {
		out, err := runGit(ctx, repo, "cherry", upstream, ref)
		if err != nil {
			return len(set), nil
		}
		for _, line := range strings.Split(out, "\n") {
			if h, ok := strings.CutPrefix(strings.TrimSpace(line), "+ "); ok && set[h] {
				notLanded[h] = true
			}
		}
	}
	return len(notLanded), nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (opts Options) inUse(ctx context.Context, m state.RunManifest) string {
	if opts.CheckBuilder != nil {
		if err := opts.CheckBuilder(ctx, m); err != nil {
			return err.Error()
		}
	}
	return ""
}

func (opts Options) recheck(ctx context.Context, m state.RunManifest) string {
	if opts.Check != nil {
		shipped, err := opts.Check(ctx, m)
		if err != nil || shipped != opts.Shipped {
			return "cleanup permission changed during inspection"
		}
	}
	if reason := opts.inUse(ctx, m); reason != "" {
		return reason
	}
	if latest, err := state.Load(m.Dir); err != nil || latest != m {
		return "run changed during inspection"
	}
	return ""
}

func applyAndVerify(ctx context.Context, opts Options, m state.RunManifest, plan cleanupPlan) error {
	if opts.verified != nil {
		if ok, reason := opts.verified.inspect(ctx, plan.resolvedRunDir, true); !ok {
			return errors.New(reason)
		}
		if reason := opts.processSkipReason(ctx, plan.resolvedRunDir); reason != "" {
			return errors.New(reason)
		}
	}
	if reason := opts.inUse(ctx, m); reason != "" {
		return errors.New(reason)
	}
	if err := applyCleanupPlan(opts, plan); err != nil {
		return err
	}
	left, err := planRunCleanup(opts.RunsDir, plan.resolvedRunDir)
	if err != nil {
		return err
	}
	if len(left.targets) > 0 {
		return errors.New("cleanup incomplete")
	}
	return nil
}
