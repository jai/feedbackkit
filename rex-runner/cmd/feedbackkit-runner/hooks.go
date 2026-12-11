package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
)

// hookTypes are the hooks every builder clone needs: the repo's checks before each commit and each push.
var hookTypes = []string{"pre-commit", "pre-push"}

// preCommitCommand finds the pre-commit tool; tests swap it.
var preCommitCommand = func() (string, error) {
	if p, err := exec.LookPath("pre-commit"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{filepath.Join(home, ".local", "bin", "pre-commit"), "/opt/homebrew/bin/pre-commit", "/usr/local/bin/pre-commit"} {
		if isExecutable(p) {
			return p, nil
		}
	}
	return "", errors.New("pre-commit is not installed (pipx install pre-commit)")
}

const hookCommandTimeout = 60 * time.Second

func runPreCommit(dir string, args ...string) error {
	bin, err := preCommitCommand()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pre-commit %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func isExecutable(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

// missingHooks lists the hook types a hooks folder lacks.
func missingHooks(hooksDir string) []string {
	var missing []string
	for _, h := range hookTypes {
		if !isExecutable(filepath.Join(hooksDir, h)) {
			missing = append(missing, h)
		}
	}
	return missing
}

// hookTemplateDir is the git template every builder clone starts from: git_template_dir when config.json names one,
// else one the runner keeps in its state folder.
func hookTemplateDir(cfg config.Config) string {
	if dir := config.LoadRuntimeGitTemplateDir(cfg.StateDir); dir != "" {
		return dir
	}
	return filepath.Join(cfg.StateDir, "git-template")
}

// ensureHookTemplate makes sure the template holds the pre-commit and pre-push hooks, writing them with
// `pre-commit init-templatedir` when it does not. Its hooks run the clone's own .pre-commit-config.yaml and skip a
// repo without one. An error means a builder's clones would come without hooks.
func ensureHookTemplate(cfg config.Config) (string, error) {
	dir := hookTemplateDir(cfg)
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("git template %q is not a full path", dir)
	}
	hooks := filepath.Join(dir, "hooks")
	missing := missingHooks(hooks)
	if len(missing) == 0 {
		return dir, nil
	}
	// Only the missing ones: init-templatedir overwrites a hook it writes, and a hook already there may be custom.
	args := []string{"init-templatedir"}
	for _, h := range missing {
		args = append(args, "-t", h)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := runPreCommit(dir, append(args, dir)...); err != nil {
		return "", err
	}
	if missing := missingHooks(hooks); len(missing) > 0 {
		return "", fmt.Errorf("git template %s still lacks %s", dir, strings.Join(missing, ", "))
	}
	return dir, nil
}

// cloneHookProblem is one clone whose hooks are not active, after an install was tried.
type cloneHookProblem struct {
	Clone string
	Why   string
}

// ensureCloneHooks finds the git clones in a run folder (the folder itself and two levels down) that have a
// .pre-commit-config.yaml, and installs the pre-commit and pre-push hooks in each clone that lacks them. It returns
// the clones it installed in and the ones still without hooks.
func ensureCloneHooks(runDir string) (installed []string, problems []cloneHookProblem) {
	for _, clone := range findClones(runDir, 2) {
		if _, err := os.Stat(filepath.Join(clone, ".pre-commit-config.yaml")); err != nil {
			continue
		}
		hooks, err := cloneHooksDir(clone)
		if err != nil {
			problems = append(problems, cloneHookProblem{clone, err.Error()})
			continue
		}
		missing := missingHooks(hooks)
		if len(missing) == 0 {
			continue
		}
		args := []string{"install"}
		for _, h := range missing {
			args = append(args, "-t", h)
		}
		if err := runPreCommit(clone, args...); err != nil {
			problems = append(problems, cloneHookProblem{clone, err.Error()})
			continue
		}
		if missing := missingHooks(hooks); len(missing) > 0 {
			problems = append(problems, cloneHookProblem{clone, "still lacks " + strings.Join(missing, ", ")})
			continue
		}
		installed = append(installed, clone)
	}
	return installed, problems
}

// cloneHooksDir is where git looks for the clone's hooks: it follows worktrees and core.hooksPath.
func cloneHooksDir(clone string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", clone, "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "", fmt.Errorf("find its hooks folder: %v", err)
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(clone, p)
	}
	return p, nil
}

// skipDirs are folders never searched for clones.
var skipDirs = map[string]bool{"node_modules": true, ".build": true, "DerivedData": true, ".git": true, "build": true, "Pods": true}

// findClones lists the folders under root, root included, down to depth levels, that hold a .git (a folder, or a
// file for a worktree).
func findClones(root string, depth int) []string {
	var out []string
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		out = append(out, root)
	}
	if depth == 0 {
		return out
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() || skipDirs[e.Name()] || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		out = append(out, findClones(filepath.Join(root, e.Name()), depth-1)...)
	}
	return out
}
