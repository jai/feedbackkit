package reaper

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Cache only remote tips verified in this sweep. Recheck local state after
// network operations, without a second slow fetch or a stale tracking ref.
type verifiedOrigins map[string][]string

// StrictGitCheck protects even unnamed work on a side branch. A stale local
// origin ref or a patch-equivalent commit is not proof the commit was pushed.
func StrictGitCheck(ctx context.Context, dir string) (bool, string) {
	return make(verifiedOrigins).inspect(ctx, dir, false)
}

func (tips verifiedOrigins) inspect(ctx context.Context, dir string, localOnly bool) (bool, string) {
	return tips.inspectFilters(ctx, dir, localOnly, false)
}

// inspectFilters can accept a configured filter that applies to no file in the checkout.
// Git LFS registers one for every repository on a machine, used or not.
func (tips verifiedOrigins) inspectFilters(ctx context.Context, dir string, localOnly, unusedFilters bool) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, "run folder unavailable"
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == "HEAD" && !d.IsDir() {
			parent := filepath.Dir(path)
			if _, err := os.Stat(filepath.Join(parent, "objects")); err == nil || !os.IsNotExist(err) {
				return fmt.Errorf("possible bare repository")
			}
		}
		if d.Name() != ".git" {
			return nil
		}
		repo := filepath.Dir(path)
		if d.Type()&fs.ModeSymlink != 0 || repo == dir {
			return fmt.Errorf("unexpected checkout layout")
		}
		worktrees, err := runGit(ctx, repo, "worktree", "list", "--porcelain")
		if err != nil || strings.Count("\n"+worktrees, "\nworktree ") != 1 || !d.IsDir() {
			return fmt.Errorf("linked or unreadable worktrees")
		}
		config, err := runGit(ctx, repo, "config", "--includes", "--null", "--name-only", "--list")
		if err != nil {
			return fmt.Errorf("unreadable git config: status not trustworthy")
		}
		if hasGitFilter(config, "clean", "smudge", "process") {
			filtered := "unchecked"
			if unusedFilters {
				if filtered, err = runGit(ctx, repo, "ls-files", "-z", "--", ".", ":(exclude,attr:!filter)"); err != nil {
					return fmt.Errorf("cannot check which files a git filter changes")
				}
			}
			if filtered != "" {
				return fmt.Errorf("configured git filter: status not trustworthy")
			}
		}
		status, err := runGit(ctx, repo, "status", "--porcelain", "--untracked-files=normal")
		if err != nil || strings.TrimSpace(status) != "" {
			return fmt.Errorf("uncommitted changes or unreadable status")
		}
		stash, err := runGit(ctx, repo, "stash", "list")
		if err != nil || stash != "" {
			return fmt.Errorf("stashed changes or unreadable stash")
		}
		if !localOnly {
			remote, err := runGit(ctx, repo, "ls-remote", "--heads", "origin")
			if err != nil {
				return fmt.Errorf("cannot verify origin")
			}
			tips[repo] = nil
			for _, line := range strings.Split(remote, "\n") {
				if hash, _, ok := strings.Cut(line, "\t"); ok {
					if _, err := runGit(ctx, repo, "cat-file", "-e", hash+"^{commit}"); err == nil {
						tips[repo] = append(tips[repo], hash)
					}
				}
			}
		}
		if len(tips[repo]) == 0 {
			return fmt.Errorf("no verified origin branches")
		}
		args := append([]string{"rev-list", "--max-count=1", "HEAD", "--branches", "--tags", "--not"}, tips[repo]...)
		missing, err := runGit(ctx, repo, args...)
		if err != nil || strings.TrimSpace(missing) != "" {
			return fmt.Errorf("unpushed commits or incomplete history")
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return false, err.Error()
	}
	return true, "clean"
}
