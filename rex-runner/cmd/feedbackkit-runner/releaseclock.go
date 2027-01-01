package main

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
)

// releaseClockFile makes a repo a release-clock repo: git-cliff's config at the root of its default branch, which
// decides the commits that count towards the next release.
const releaseClockFile = "cliff.toml"

// releaseRevert is a revert's subject, as the release clock's candidate script reads it: it cancels the commit it
// reverts instead of releasing.
var releaseRevert = regexp.MustCompile(`^([Rr]evert|Reapply)`)

// unshippedFile is a file no release ships: documentation and CI. Tests are issues.IsTestFile.
var unshippedFile = regexp.MustCompile(`(?i)(^|/)docs?/|\.md$|^\.github/`)

// requireReleasable is the release-clock part of the done gate (jai/prhub#213). In each repo whose default branch has
// a cliff.toml, over the commits the chat landed there (the gate's fix commits that are on that branch), reverts aside:
//
//  1. a commit that changes a shipped file (anything but tests, docs and CI) must be a conventional commit, as
//     git-cliff reads it after the repo's preprocessors, unless a later landed commit there is one git-cliff keeps:
//     that one cuts the release the plain commit's change rides in, and a landed commit cannot be reworded;
//  2. when any of them changes a shipped file, git-cliff must keep at least one of them.
//
// A repo with no cliff.toml is not checked. A cliff.toml or a branch that cannot be read refuses, as the gate does when
// it cannot read the issue's references.
func requireReleasable(chatID, issueRef string, landed []issues.CommitInfo) error {
	byRepo := map[string][]issues.CommitInfo{}
	seen := map[string]bool{}
	var repos []string
	for _, c := range landed {
		if seen[c.Repo+"@"+c.SHA] {
			continue
		}
		seen[c.Repo+"@"+c.SHA] = true
		if _, ok := byRepo[c.Repo]; !ok {
			repos = append(repos, c.Repo)
		}
		byRepo[c.Repo] = append(byRepo[c.Repo], c)
	}
	sort.Strings(repos)
	var problems []string
	for _, repo := range repos {
		raw, err := issueGitHub.File(repo, releaseClockFile)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s's %s to check its release clock: %w; try again", repo, releaseClockFile, err)
		}
		clock, err := issues.ParseReleaseClock(raw)
		if err != nil {
			return fmt.Errorf("read %s's %s to check its release clock: %w; the done gate cannot tell which commits it releases, so fix the file or the runner, then try again", repo, releaseClockFile, err)
		}
		var onBranch []issues.CommitInfo
		for _, c := range byRepo[repo] {
			on, err := issueGitHub.OnDefaultBranch(repo, c.SHA)
			if err != nil {
				return fmt.Errorf("check whether %s@%s is on %s's default branch: %w; try again", repo, shortSHA(c.SHA), repo, err)
			}
			if on {
				onBranch = append(onBranch, c)
			}
		}
		problems = append(problems, releaseClockProblems(repo, clock, onBranch)...)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("chat %s is tracked as %s, and the release clock would not ship its fix:\n%s\n"+
		"Commit subjects in repos with a cliff.toml must be conventional (feat|fix|perf(scope): ...). A landed commit "+
		"cannot be reworded: land a follow-up that the cliff.toml keeps, in the component the change belongs to, that "+
		"says `Refs %s`, then report done again", chatID, issueRef, strings.Join(problems, "\n"), issueRef)
}

type clockCommit struct {
	info    issues.CommitInfo
	verdict issues.Verdict
	at      time.Time
	ships   bool // it changes a shipped file
}

// releaseClockProblems judges one repo's landed commits by its cliff.toml, oldest first.
func releaseClockProblems(repo string, clock issues.ReleaseClock, landed []issues.CommitInfo) []string {
	var commits []clockCommit
	for _, c := range landed {
		if releaseRevert.MatchString(commitSubject(c.Message)) {
			continue
		}
		at, _ := time.Parse(time.RFC3339, c.Date)
		cc := clockCommit{info: c, verdict: clock.Judge(c.SHA, c.Message), at: at}
		for _, f := range c.Files {
			cc.ships = cc.ships || !issues.IsTestFile(f.Name) && !unshippedFile.MatchString(f.Name)
		}
		commits = append(commits, cc)
	}
	sort.SliceStable(commits, func(i, j int) bool { return commits[i].at.Before(commits[j].at) })
	line := func(c clockCommit) string {
		return fmt.Sprintf("- %s@%s %q: %s", repo, c.info.SHA, commitSubject(c.info.Message), c.verdict.Reason)
	}
	var bad []string
	ships, kept := false, false
	for i, c := range commits {
		ships = ships || c.ships
		kept = kept || c.verdict.Kept
		if c.verdict.Unconventional && c.ships && !releasedLater(commits, i) {
			bad = append(bad, line(c))
		}
	}
	var out []string
	if len(bad) > 0 {
		out = append(out, fmt.Sprintf("%s's cliff.toml skips these landed commits, and no later landed commit releases their changes:", repo))
		out = append(out, bad...)
	}
	if ships && !kept {
		out = append(out, fmt.Sprintf("%s's cliff.toml skipped every commit landed there, so none would release its changes:", repo))
		for _, c := range commits {
			out = append(out, line(c))
		}
	}
	if len(out) > 0 {
		out = append(out, fmt.Sprintf("%s's cliff.toml keeps commits that match: %s", repo, strings.Join(clock.Accepted(), "; ")))
	}
	return out
}

// releasedLater says whether git-cliff keeps a commit landed after commits[i].
func releasedLater(commits []clockCommit, i int) bool {
	for _, later := range commits[i+1:] {
		if later.verdict.Kept && !later.at.Before(commits[i].at) {
			return true
		}
	}
	return false
}

func commitSubject(message string) string {
	subject, _, _ := strings.Cut(message, "\n")
	return strings.TrimSpace(subject)
}
