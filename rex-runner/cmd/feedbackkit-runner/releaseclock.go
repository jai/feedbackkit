package main

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// releaseClockFile makes a repo a release-clock repo: git-cliff's config at the root of its default branch, which
// decides the commits that count towards the next release.
const releaseClockFile = "cliff.toml"

// A revert, as the release clock's candidate script (release/next-candidate.sh) reads one: a subject that starts with
// revert or Reapply, naming the commits it reverts as git revert does ("This reverts commit <sha>."), as "Revert
// <sha> ...", or in parentheses in its subject.
var (
	revertSubject     = regexp.MustCompile(`^([Rr]evert|Reapply)`)
	revertedInMessage = regexp.MustCompile(`[Rr]everts? (?:commit )?([0-9a-f]{7,40})\b`)
	revertedInSubject = regexp.MustCompile(`\(([0-9a-f]{7,40})\)`)
)

// sharedRoots are in every release component's paths, so a kept commit that changes one releases every component.
var sharedRoots = []string{"Makefile", "cliff.toml", ".github/workflows/"}

// shippedFile says whether a release can ship the file: anything but a test, the top-level docs/, a root-level
// Markdown file and .github/. Markdown inside a component, such as a prompt a Worker compiles in, ships.
func shippedFile(name string) bool {
	rootMarkdown := !strings.Contains(name, "/") && strings.HasSuffix(strings.ToLower(name), ".md")
	return !issues.IsTestFile(name) && !strings.HasPrefix(name, "docs/") && !strings.HasPrefix(name, ".github/") && !rootMarkdown
}

// component is the part of a repo a path is released with, as near as the runner can tell: its top-level directory,
// or the file itself at the root. Release components are sets of top-level paths.
func component(path string) string {
	if i := strings.IndexByte(path, '/'); i >= 0 {
		return path[:i+1]
	}
	return path
}

func sharedRoot(path string) bool {
	for _, r := range sharedRoots {
		if path == r || strings.HasSuffix(r, "/") && strings.HasPrefix(path, r) {
			return true
		}
	}
	return false
}

// requireReleasable is the release-clock part of the done gate (jai/prhub#213). It judges, in each repo whose default
// branch has a cliff.toml, the chat's fix commits on that branch, merges aside, by that cliff.toml as git-cliff would.
// Reverts cancel as the candidate script cancels them: a revert that names a landed commit takes out both.
//
// A commit that changes a shipped file and that git-cliff skips (a plain subject, or a type the file does not keep) is
// refused, unless its change still ships: in every top-level directory it changed, a later landed commit that
// git-cliff keeps changes the same directory or a shared root (Makefile, cliff.toml, .github/workflows); or a release
// tag already delivers it. So each directory the chat changed gets a kept commit, and a test, docs or CI commit beside
// one may be skipped.
//
// A repo with no cliff.toml is not checked. A cliff.toml, branch or release list that cannot be read refuses and asks
// to try again, as the gate does when it cannot read the issue's references; a cliff.toml setting the check does not
// follow refuses and names it.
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
			return fmt.Errorf("%s's %s: %w. The done gate cannot tell which commits its release clock keeps; tell the Orchestrator, which can extend the check", repo, releaseClockFile, err)
		}
		branch, err := issueGitHub.DefaultBranch(repo)
		if err != nil {
			return fmt.Errorf("read %s's default branch to check its release clock: %w; try again", repo, err)
		}
		var onBranch []clockCommit
		for _, c := range byRepo[repo] {
			if len(c.Parents) > 1 {
				continue // a merge: the release clock judges the commits it brings in
			}
			on, after, err := issueGitHub.OnBranch(repo, branch, c.SHA)
			if err != nil {
				return fmt.Errorf("check whether %s@%s is on %s's default branch (%s): %w; try again", repo, shortSHA(c.SHA), repo, branch, err)
			}
			if on {
				onBranch = append(onBranch, clockCommit{info: c, after: after})
			}
		}
		found, err := releaseClockProblems(repo, clock, onBranch)
		if err != nil {
			return fmt.Errorf("read %s's releases to check its release clock: %w; try again", repo, err)
		}
		problems = append(problems, found...)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("chat %s is tracked as %s, and the release clock would not ship its fix:\n%s\n"+
		"Commit subjects in repos with a cliff.toml must be conventional, with a type the cliff.toml keeps (listed above). "+
		"A landed commit cannot be reworded: land a follow-up that the cliff.toml keeps, in each directory named, that "+
		"says `Refs %s`, then report done again", chatID, issueRef, strings.Join(problems, "\n"), issueRef)
}

type clockCommit struct {
	info  issues.CommitInfo
	after int // how many of the default branch's commits came after it
}

// releaseClockProblems judges one repo's landed commits by its cliff.toml.
func releaseClockProblems(repo string, clock issues.ReleaseClock, landed []clockCommit) ([]string, error) {
	// Newest first, as the candidate script reads the log.
	sort.SliceStable(landed, func(i, j int) bool { return landed[i].after < landed[j].after })
	skipped := cancelReverts(landed)
	var commits []clockCommit
	for _, c := range landed {
		if !skipped[c.info.SHA] {
			commits = append(commits, c)
		}
	}
	verdicts := make([]issues.Verdict, len(commits))
	for i, c := range commits {
		verdicts[i] = clock.Judge(c.info.Message)
	}
	var bad []string
	var rels []ghRelease
	relsRead := false
	contains, files, histories := map[string]bool{}, map[string][]string{}, map[string][]loggedCommit{}
	for i, c := range commits {
		if verdicts[i].Kept {
			continue
		}
		var unreleased []string
		for _, f := range c.info.Files {
			if d := component(f.Name); shippedFile(f.Name) && !slices.Contains(unreleased, d) {
				unreleased = append(unreleased, d)
			}
		}
		// A newer kept commit releases the directories it changes, and a shared root releases them all.
		for j := range i {
			if !verdicts[j].Kept {
				continue
			}
			for _, f := range commits[j].info.Files {
				if sharedRoot(f.Name) {
					unreleased = nil
					break
				}
				unreleased = slices.DeleteFunc(unreleased, func(d string) bool { return d == component(f.Name) })
			}
		}
		if len(unreleased) == 0 {
			continue
		}
		// A release that already delivers the commit, read as the close sweep reads it.
		if !relsRead {
			var err error
			if rels, err = fetchRepoReleases(repo); err != nil {
				return nil, err
			}
			relsRead = true
		}
		title := commitSubject(c.info.Message)
		at := c.info.Date
		rel, _, err := firstDeliveredRelease(repo, rels, worker.UnreleasedCommit{SHA: c.info.SHA, Title: title, At: &at}, contains, files, histories)
		if err != nil {
			return nil, err
		}
		if rel != nil {
			continue
		}
		sort.Strings(unreleased)
		bad = append(bad, fmt.Sprintf("- %s@%s %q: %s, and no kept commit after it releases %s", repo, c.info.SHA, title, verdicts[i].Reason, strings.Join(unreleased, ", ")))
	}
	if len(bad) == 0 {
		return nil, nil
	}
	out := append([]string{fmt.Sprintf("%s's cliff.toml skips these landed commits, and no later kept commit or release ships their changes:", repo)}, bad...)
	return append(out, fmt.Sprintf("%s's cliff.toml keeps commits that match: %s", repo, strings.Join(clock.Accepted(), "; "))), nil
}

// cancelReverts follows the candidate script: newest first, a revert that nothing newer has cancelled cancels each
// landed commit it names, and both leave the judgement. Reverting a revert brings the first commit back.
func cancelReverts(newestFirst []clockCommit) map[string]bool {
	cancelled, skipped := map[string]bool{}, map[string]bool{}
	for _, r := range newestFirst {
		subject := commitSubject(r.info.Message)
		if !revertSubject.MatchString(subject) || cancelled[r.info.SHA] {
			continue
		}
		var refs []string
		for _, m := range revertedInMessage.FindAllStringSubmatch(r.info.Message, -1) {
			refs = append(refs, m[1])
		}
		for _, m := range revertedInSubject.FindAllStringSubmatch(subject, -1) {
			refs = append(refs, m[1])
		}
		for _, c := range newestFirst {
			if c.info.SHA == r.info.SHA || !slices.ContainsFunc(refs, func(ref string) bool { return namesCommit(ref, c.info.SHA) }) {
				continue
			}
			cancelled[c.info.SHA] = true
			skipped[c.info.SHA], skipped[r.info.SHA] = true, true
		}
	}
	return skipped
}

func commitSubject(message string) string {
	subject, _, _ := strings.Cut(message, "\n")
	return strings.TrimSpace(subject)
}
