package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// Reverts on the release-close path: a fix a later commit reverts is not delivered by a release that holds the revert
// too, and a fix reverted on the default branch is no fix until a commit puts it back.

// revertLineRe is the line git revert writes: "This reverts commit <sha>." with a full or abbreviated SHA.
var revertLineRe = regexp.MustCompile(`(?mi)^\s*This reverts commit ([0-9a-f]{7,40})\b`)

// releaseHistoryPages caps how many pages of 100 commits a release's history is read to. A longer history holds the
// close back rather than pass a revert it did not read.
const releaseHistoryPages = 10

// loggedCommit is a commit in a history, with the SHAs, full or abbreviated, its message says it reverts.
type loggedCommit struct {
	SHA     string
	Reverts []string
}

func newLoggedCommit(sha, message string) loggedCommit {
	c := loggedCommit{SHA: strings.ToLower(sha)}
	for _, m := range revertLineRe.FindAllStringSubmatch(message, -1) {
		c.Reverts = append(c.Reverts, strings.ToLower(m[1]))
	}
	return c
}

// branchHistory is the default branch's commits as a history.
func branchHistory(list []issues.CommitInfo) []loggedCommit {
	out := make([]loggedCommit, 0, len(list))
	for _, c := range list {
		out = append(out, newLoggedCommit(c.SHA, c.Message))
	}
	return out
}

// namesCommit says whether ref, a full or abbreviated SHA, names the commit full.
func namesCommit(ref, full string) bool {
	return len(ref) >= 7 && strings.HasPrefix(strings.ToLower(full), ref)
}

// inEffect says whether sha's change stands in history, the commits that came with or after it: no commit there
// reverts it, or each one that does is itself reverted there (a revert of a revert puts the change back).
func inEffect(sha string, history []loggedCommit) bool {
	return inEffectWithin(strings.ToLower(sha), history, len(history))
}

func inEffectWithin(sha string, history []loggedCommit, depth int) bool {
	if depth < 0 {
		return true // a chain longer than the history is a loop no real history has
	}
	for _, c := range history {
		if c.SHA == sha {
			continue
		}
		for _, ref := range c.Reverts {
			if namesCommit(ref, sha) && inEffectWithin(c.SHA, history, depth-1) {
				return false
			}
		}
	}
	return true
}

// undoesAFix says whether the commit message reverts one of fixes, a commit that is itself a fix, and so takes a fix
// out rather than delivering one. A revert of an unrelated commit, or of a revert, may still be a fix. byRef holds each
// fix's message by full SHA.
func undoesAFix(message string, byRef map[string]string) bool {
	return undoesWithin(message, byRef, len(byRef))
}

func undoesWithin(message string, byRef map[string]string, depth int) bool {
	if depth < 0 {
		return false
	}
	for _, m := range revertLineRe.FindAllStringSubmatch(message, -1) {
		ref := strings.ToLower(m[1])
		for sha, msg := range byRef {
			if namesCommit(ref, sha) && !undoesWithin(msg, byRef, depth-1) {
				return true
			}
		}
	}
	return false
}

// releaseHistory reads the commits tag holds after sha (compare sha...tag), page by page; an error when the list
// cannot be read whole.
func releaseHistory(repo, sha, tag string, cache map[string][]loggedCommit) ([]loggedCommit, error) {
	key := repo + "|" + sha + "|" + tag
	if got, ok := cache[key]; ok {
		return got, nil
	}
	var out []loggedCommit
	for page := 1; ; page++ {
		if page > releaseHistoryPages {
			return nil, fmt.Errorf("compare %s...%s: more than %d commits", shortSHA(sha), tag, releaseHistoryPages*100)
		}
		raw, err := ghAPI(repo, fmt.Sprintf("repos/%s/compare/%s...%s?per_page=100&page=%d", repo, sha, tag, page))
		if err != nil {
			return nil, err
		}
		var cmp struct {
			TotalCommits int `json:"total_commits"`
			Commits      []struct {
				SHA    string `json:"sha"`
				Commit struct {
					Message string `json:"message"`
				} `json:"commit"`
			} `json:"commits"`
		}
		if err := json.Unmarshal(raw, &cmp); err != nil {
			return nil, fmt.Errorf("compare %s...%s: %w", shortSHA(sha), tag, err)
		}
		for _, c := range cmp.Commits {
			out = append(out, newLoggedCommit(c.SHA, c.Commit.Message))
		}
		if len(out) >= cmp.TotalCommits {
			break
		}
		if len(cmp.Commits) == 0 {
			return nil, fmt.Errorf("compare %s...%s: %d of %d commits", shortSHA(sha), tag, len(out), cmp.TotalCommits)
		}
	}
	cache[key] = out
	return out, nil
}

// firstDeliveredRelease is the first release that delivers commit's change: its tag contains the commit and no revert
// of it that stands. A release that also reverts it is marked in contains as not holding the commit, so the search
// goes on to a later one with the same component rules. reverted says a release held the commit but none delivered it.
func firstDeliveredRelease(repo string, rels []ghRelease, commit worker.UnreleasedCommit, contains map[string]bool, files map[string][]string, histories map[string][]loggedCommit) (rel *ghRelease, reverted bool, err error) {
	for range len(rels) + 1 {
		rel := findFirstReleaseForCommit(repo, rels, commit, contains, files)
		if rel == nil {
			return nil, reverted, nil
		}
		history, err := releaseHistory(repo, commit.SHA, rel.TagName, histories)
		if err != nil {
			return nil, false, err
		}
		if inEffect(commit.SHA, history) {
			return rel, false, nil
		}
		reverted = true
		contains[repo+"|"+commit.SHA+"|"+rel.TagName] = false
	}
	return nil, reverted, nil
}
