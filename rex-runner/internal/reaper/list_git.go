package reaper

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// CheckoutEvidence describes local Git observations. Cached origin refs are
// useful evidence of local-only work, but cannot prove shipment.
type CheckoutEvidence struct {
	Path                string   `json:"path"`
	GitDir              string   `json:"git_dir"`
	Dirty               *bool    `json:"dirty,omitempty"`
	Stashed             *bool    `json:"stashed,omitempty"`
	AheadOfCachedOrigin *bool    `json:"ahead_of_cached_origin,omitempty"`
	Errors              []string `json:"errors,omitempty"`
}

func listCheckouts(ctx context.Context, dir string) ([]CheckoutEvidence, []string) {
	repos := []CheckoutEvidence{}
	var problems []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			problems = append(problems, walkErr.Error())
			return nil
		}
		if d.Name() == "HEAD" && !d.IsDir() {
			parent := filepath.Dir(path)
			if _, err := os.Lstat(filepath.Join(parent, "objects")); !os.IsNotExist(err) {
				repos = append(repos, CheckoutEvidence{
					Path: parent, GitDir: "possible-bare",
					Errors: []string{"bare repository has no checkout status"},
				})
			}
		}
		if d.Name() != ".git" || path == dir {
			return nil
		}
		if d.IsDir() || d.Type().IsRegular() {
			repos = append(repos, inspectListingCheckout(ctx, filepath.Dir(path), d.IsDir()))
		} else {
			problems = append(problems, "unsupported .git entry: "+path)
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		problems = append(problems, err.Error())
	}
	return repos, problems
}

func inspectListingCheckout(ctx context.Context, dir string, gitDir bool) CheckoutEvidence {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	r := CheckoutEvidence{Path: dir, GitDir: "file"}
	if gitDir {
		r.GitDir = "directory"
	}
	top, err := listingGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		r.Errors = append(r.Errors, err.Error())
		return r
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil || strings.TrimSuffix(top, "\n") != want {
		r.Errors = append(r.Errors, "Git checkout root differs from discovered path")
		return r
	}
	config, err := listingGit(ctx, dir, "config", "--null", "--name-only", "--list")
	switch {
	case err != nil:
		r.Errors = append(r.Errors, err.Error())
	case hasGitFilter(config, "clean", "process"):
		r.Errors = append(r.Errors, "git status unavailable: configured external clean/process filter")
	default:
		r.Dirty = r.check(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=dirty")
	}
	stashLog := r.check(ctx, "stash", "list", "--format=%H", "--no-show-signature")
	stashRef := r.check(ctx, "for-each-ref", "--count=1", "--format=%(objectname)", "refs/stash")
	if stashLog != nil && stashRef != nil {
		stashed := *stashLog || *stashRef
		r.Stashed = &stashed
	}
	r.AheadOfCachedOrigin = r.check(ctx, "rev-list", "--max-count=1", "HEAD", "--branches", "--tags", "--not", "--remotes=origin")
	return r
}

func (r *CheckoutEvidence) check(ctx context.Context, args ...string) *bool {
	out, err := listingGit(ctx, r.Path, args...)
	if err != nil {
		r.Errors = append(r.Errors, err.Error())
		return nil
	}
	set := out != ""
	return &set
}

func hasGitFilter(config string, operations ...string) bool {
	for _, key := range strings.Split(config, "\x00") {
		key = strings.ToLower(key)
		if strings.HasPrefix(key, "filter.") && slices.Contains(operations, key[strings.LastIndexByte(key, '.')+1:]) {
			return true
		}
	}
	return false
}

// Git can update a shared index's mtime even with optional locks disabled.
const listingGitSandbox = `(version 1)(allow default)(deny file-write*)(allow file-write* (literal "/dev/null"))(deny network*)(deny signal)`

func listingGit(ctx context.Context, dir string, args ...string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("git %s: read-only Git sandbox unavailable on %s", args[0], runtime.GOOS)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	base := []string{"-p", listingGitSandbox, git, "-C", dir, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append(base, args...)...)
	// Ignore inherited repository and config overrides. Forbid fetches even on
	// Git versions that do not understand GIT_NO_LAZY_FETCH.
	for _, setting := range os.Environ() {
		if !strings.HasPrefix(setting, "GIT_") {
			cmd.Env = append(cmd.Env, setting)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	if stderr.Len() != 0 {
		return "", fmt.Errorf("git %s reported a diagnostic", args[0])
	}
	return string(out), nil
}
