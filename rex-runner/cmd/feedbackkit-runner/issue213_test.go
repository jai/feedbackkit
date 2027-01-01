package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
)

// jai/prhub#213: the release clock (git-cliff with the repo's cliff.toml) skipped three commits with plain subjects,
// so a fix the done gate accepted never shipped. The gate now judges each landed commit by its repo's cliff.toml.
// All repos, names and texts here are made up, except the cliff.toml fixture, copied from jai/prhub.

func prhubCliff(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../internal/issues/testdata/prhub-cliff.toml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// releaseClockBug tracks chat fb_1 as owner/repo#1, gives owner/repo the cliff.toml cliff (none when empty), and
// returns a func that lands a commit naming the issue on owner/repo's default branch, a minute after the last.
func releaseClockBug(t *testing.T, cliff string) (config.Config, *issuestest.GitHub, func(c byte, subject string, files ...string) string) {
	t.Helper()
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	gh := issuestest.NewGitHub(map[string]bool{"owner/repo": false})
	now := time.Now().UTC()
	withIssueTracking(t, cfg, gh, &issuestest.Judge{}, now)
	trackedBug(t, cfg, gh, now)
	if cliff != "" {
		gh.Files["owner/repo:cliff.toml"] = cliff
	}
	n := 0
	land := func(c byte, message string, files ...string) string {
		n++
		sha := strings.Repeat(string(c), 40)
		var changed []issues.File
		for _, f := range files {
			changed = append(changed, issues.File{Name: f})
		}
		gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: now.Add(time.Duration(n) * time.Minute).Format(time.RFC3339), Message: message + "\n\nRefs #1", Files: changed}, "owner/repo#1")
		return sha
	}
	return cfg, gh, land
}

func wantRefused(t *testing.T, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the done gate accepted; want a refusal naming %q", want)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("refusal does not name %q:\n%v", w, err)
		}
	}
}

func TestIssue213APlainSubjectInAReleaseClockRepoIsRefused(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	sha := land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, requireFix(cfg, "fb_1", ""), sha, `"Keep the Save form open"`, "not a conventional commit", "owner/repo's cliff.toml", "^feat", "Features", "^fix", "^perf", ".*BREAKING")
}

func TestIssue213ASkippedTypeAloneDoesNotRelease(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	sha := land('a', "chore(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, requireFix(cfg, "fb_1", ""), sha, `"chore(worker): keep the Save form open"`, "skipped", "none would release")
}

func TestIssue213AReleasingCommitMayLandWithSkippedTestAndCIWork(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	land('a', "test(worker): cover Save", "worker/test/save.test.ts")
	land('b', "fix(worker): keep the Save form open", "worker/src/save.ts")
	land('c', "ci: run the Save test", ".github/workflows/worker.yml")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
	if tg := triageOf(t, cfg, "fb_1"); len(tg.FixCommits) != 1 || tg.FixCommits[0] != "owner/repo@aaaaaaaaaaaa" {
		t.Errorf("fix commits %v", tg.FixCommits)
	}
}

func TestIssue213ALandingOfOnlyTestsDocsAndCINeedsNoRelease(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	land('a', "test(worker): cover Save", "worker/test/save.test.ts")
	land('b', "docs: note how Save works", "docs/save.md", "README.md")
	land('c', "Run the Save test in CI", ".github/workflows/worker.yml", "worker/test/save2.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestIssue213AReleasingFollowUpOnTheSameFileClearsAPlainCommit(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	plain := land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	// A releasing commit on another file leaves the plain one's change unreleased.
	land('b', "feat(ios): show the Save button", "ios/Save.swift")
	wantRefused(t, requireFix(cfg, "fb_1", ""), plain)
	land('c', "fix(worker): release the Save form fix", "worker/src/save.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestIssue213AnEarlierReleasingCommitDoesNotClearALaterPlainOne(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	plain := land('b', "Also keep it open on retry", "worker/src/save.ts")
	wantRefused(t, requireFix(cfg, "fb_1", ""), plain, `"Also keep it open on retry"`)
}

func TestIssue213RevertsFollowTheRepoConvention(t *testing.T) {
	cfg, _, land := releaseClockBug(t, prhubCliff(t))
	land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	land('b', `Revert "fix(worker): keep the Save form open"`, "worker/src/save.ts", "worker/test/save.test.ts")
	land('c', `Reapply "fix(worker): keep the Save form open"`, "worker/src/save.ts", "worker/test/save.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}

	cfg, _, land = releaseClockBug(t, prhubCliff(t))
	land('a', `Revert "feat(worker): retry Save"`, "worker/src/save.ts", "worker/test/save.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a landing of only a revert: %v", err)
	}
}

func TestIssue213ARepoWithoutCliffTomlIsUnchanged(t *testing.T) {
	cfg, _, land := releaseClockBug(t, "")
	land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestIssue213TheGateReadsTheReposOwnCliffToml(t *testing.T) {
	// A repo whose clock releases chore commits, and nothing else.
	choresOnly := "[git]\ncommit_parsers = [\n  { message = \"^chore\", group = \"Chores\" },\n  { message = \".*\", skip = true },\n]\n"
	cfg, _, land := releaseClockBug(t, choresOnly)
	land('a', "chore(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a chore commit in a repo that releases chores: %v", err)
	}
	cfg, _, land = releaseClockBug(t, choresOnly)
	fix := land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, requireFix(cfg, "fb_1", ""), fix, "skipped", "none would release", "^chore", "Chores")

	// prhub's preprocessor turns a FeedbackKit update into a fix.
	cfg, _, land = releaseClockBug(t, prhubCliff(t))
	land('a', "chore(deps): update dependency jai/feedbackkit to v0.52.0", "Package.resolved", "Tests/SaveTests.swift")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a FeedbackKit update: %v", err)
	}

	// prhub's body parser releases a breaking change described in the body.
	cfg, _, land = releaseClockBug(t, prhubCliff(t))
	land('a', "docs(worker): rename the Save route\n\nThe old route is BREAKING for old clients.", "worker/src/routes.ts", "worker/test/routes.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatalf("a breaking change in the body: %v", err)
	}
}

func TestIssue213ACommitOffTheDefaultBranchIsNotJudged(t *testing.T) {
	cfg, gh, land := releaseClockBug(t, prhubCliff(t))
	// An abandoned validation-branch commit still names the issue on its timeline.
	gh.OffBranch["owner/repo@"+land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")] = true
	land('b', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestIssue213UnreadableOrUnsupportedCliffTomlRefuses(t *testing.T) {
	cfg, gh, land := releaseClockBug(t, prhubCliff(t))
	land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	gh.FailFile = errors.New("gh api: HTTP 502")
	wantRefused(t, requireFix(cfg, "fb_1", ""), "owner/repo's cliff.toml", "HTTP 502", "try again")
	gh.FailFile = nil
	gh.FailOnBranch = errors.New("gh api: HTTP 502")
	wantRefused(t, requireFix(cfg, "fb_1", ""), "default branch", "HTTP 502", "try again")
	gh.FailOnBranch = nil
	gh.Files["owner/repo:cliff.toml"] = "[git]\ncommit_parsers = [ { message = \"^feat(\", group = \"Features\" } ]\n"
	wantRefused(t, requireFix(cfg, "fb_1", ""), "owner/repo's cliff.toml", "commit_parsers[0].message")
	gh.Files["owner/repo:cliff.toml"] = "[git]\ncommit_preprocessors = [ { pattern = \".*\", replace_command = \"typos -\" } ]\n"
	wantRefused(t, requireFix(cfg, "fb_1", ""), "replace_command")
	gh.Files["owner/repo:cliff.toml"] = prhubCliff(t)
	if err := requireFix(cfg, "fb_1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestIssue213BuildersAreToldTheCommitSubjectRule(t *testing.T) {
	want := "- Commit subjects in repos with a cliff.toml must be conventional (feat|fix|perf(scope): ...); the release clock skips anything else.\n"
	if !strings.Contains(builderRules, want) {
		t.Fatalf("builderRules missing %q", want)
	}
}
