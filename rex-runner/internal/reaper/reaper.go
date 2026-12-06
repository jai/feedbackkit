package reaper

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// Decision records what the reaper did (or would do under dry-run) for one run.
type Decision struct {
	ChatID string
	Action string // skipped | kept | reaped | wiped
	Reason string
}

// GitCheck inspects a run folder for uncommitted changes, stashes or unpushed commits
// in any git checkout inside it.
type GitCheck func(ctx context.Context, dir string) (clean bool, reason string)

// WindowCloser closes an open Rex window by ID.
type WindowCloser func(ctx context.Context, sessionID, windowID string) error

// ProcessStopper ends processes still working in a run folder after its window closed,
// and reports an error when one survives.
type ProcessStopper func(ctx context.Context, dir string) error

// Options controls a reaper sweep.
type Options struct {
	RunsDir     string
	TTL         time.Duration
	DryRun      bool
	Now         time.Time
	CheckGit    GitCheck
	CloseWindow WindowCloser
	// StopProcesses defaults to DefaultStopProcesses.
	StopProcesses ProcessStopper
}

// Sweep inspects every run.json in RunsDir. A run idle past TTL is finished when it is
// done, failed or blocked, or active but marked stuck by the builder watch. Finished runs
// whose checkouts are clean and pushed get their Rex window closed and their folder emptied
// (run.json stays as the record); runs with uncommitted, stashed or unpushed work are kept.
// Reaped runs from before folders were emptied are emptied once their checkouts are clean.
func Sweep(ctx context.Context, opts Options) ([]Decision, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if opts.TTL <= 0 {
		opts.TTL = 24 * time.Hour
	}
	checkGit := opts.CheckGit
	if checkGit == nil {
		checkGit = DefaultGitCheck
	}
	if opts.StopProcesses == nil {
		opts.StopProcesses = DefaultStopProcesses
	}

	runs, err := state.ListAll(opts.RunsDir)
	if err != nil {
		return nil, err
	}
	var decisions []Decision
	for _, m := range runs {
		if m.Status == state.StatusReaped {
			if d, ok := wipeReaped(ctx, opts, checkGit, m); ok {
				decisions = append(decisions, d)
			}
			continue
		}
		age := opts.Now.Sub(m.UpdatedAt)
		if age < opts.TTL {
			decisions = append(decisions, Decision{
				ChatID: m.ChatID,
				Action: "skipped",
				Reason: fmt.Sprintf("idle %s < ttl %s", age.Truncate(time.Second), opts.TTL),
			})
			continue
		}
		if m.Status == state.StatusActive && m.StuckReason == "" {
			decisions = append(decisions, Decision{
				ChatID: m.ChatID,
				Action: "skipped",
				Reason: "status is active and the builder watch has not marked it stuck",
			})
			continue
		}

		clean, reason := checkGit(ctx, m.Dir)
		if !clean {
			decisions = append(decisions, Decision{
				ChatID: m.ChatID,
				Action: "kept",
				Reason: reason,
			})
			if !opts.DryRun {
				m.Status = state.StatusKept
				m.KeptReason = reason
				_ = state.Save(m)
			}
			continue
		}

		was := m.Status
		if !opts.DryRun {
			if opts.CloseWindow != nil && m.RexSessionID != "" && m.RexWindowID != "" {
				_ = opts.CloseWindow(ctx, m.RexSessionID, m.RexWindowID)
			}
			m.Status = state.StatusReaped
			m.KeptReason = ""
			m.StuckReason = ""
			_ = state.Save(m)
		}
		why := fmt.Sprintf("%s, idle past TTL, git clean/pushed", was)
		if !opts.DryRun {
			if err := opts.StopProcesses(ctx, m.Dir); err != nil {
				decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "reaped",
					Reason: why + "; folder kept: " + err.Error()})
				continue
			}
		}
		if err := emptyRunDir(opts, m.Dir); err != nil {
			why += "; folder not emptied: " + err.Error()
		} else if opts.DryRun {
			why += "; would empty folder"
		} else {
			why += "; folder emptied"
		}
		decisions = append(decisions, Decision{ChatID: m.ChatID, Action: "reaped", Reason: why})
	}
	return decisions, nil
}

// wipeReaped empties the folder of a run reaped before folders were emptied, once its
// checkouts are clean and pushed. It reports nothing for an already empty folder.
func wipeReaped(ctx context.Context, opts Options, checkGit GitCheck, m state.RunManifest) (Decision, bool) {
	if !hasContent(m.Dir) {
		return Decision{}, false
	}
	if clean, reason := checkGit(ctx, m.Dir); !clean {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder kept: " + reason}, true
	}
	if !opts.DryRun {
		if err := opts.StopProcesses(ctx, m.Dir); err != nil {
			return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder kept: " + err.Error()}, true
		}
	}
	if err := emptyRunDir(opts, m.Dir); err != nil {
		return Decision{ChatID: m.ChatID, Action: "skipped", Reason: "reaped, folder not emptied: " + err.Error()}, true
	}
	return Decision{ChatID: m.ChatID, Action: "wiped", Reason: "reaped earlier, git clean/pushed; folder emptied"}, true
}

// hasContent reports whether dir holds anything besides run.json.
func hasContent(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != state.ManifestName {
			return true
		}
	}
	return false
}

// emptyRunDir removes everything in a run folder except run.json. It refuses any folder
// that is not a direct child of RunsDir. Dry-run changes nothing.
func emptyRunDir(opts Options, dir string) error {
	runsDir, err := filepath.Abs(opts.RunsDir)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if filepath.Dir(abs) != runsDir {
		return fmt.Errorf("%s is not a run folder in %s", abs, runsDir)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if opts.DryRun {
		return nil
	}
	for _, e := range entries {
		if e.Name() == state.ManifestName {
			continue
		}
		if err := os.RemoveAll(filepath.Join(abs, e.Name())); err != nil {
			return err
		}
	}
	return nil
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
	if err != nil && len(out) == 0 {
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
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
