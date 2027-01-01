package main

import (
	"errors"
	"fmt"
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

func testCliff(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../internal/issues/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func prhubCliff(t *testing.T) string { return testCliff(t, "prhub-cliff.toml") }

// clockBug is chat fb_1, tracked as owner/repo#1, whose repo has a cliff.toml (none when empty).
type clockBug struct {
	cfg config.Config
	gh  *issuestest.GitHub
	n   int
	now time.Time
	// releases is what owner/repo's release list says; a compare of any commit with a tag finds the tag ahead.
	releases string
	api      error // fails every GitHub release read
}

func releaseClockBug(t *testing.T, cliff string) *clockBug {
	t.Helper()
	b := &clockBug{cfg: config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}, gh: issuestest.NewGitHub(map[string]bool{"owner/repo": false}), now: time.Now().UTC(), releases: "[]"}
	withIssueTracking(t, b.cfg, b.gh, &issuestest.Judge{}, b.now)
	trackedBug(t, b.cfg, b.gh, b.now)
	if cliff != "" {
		b.gh.Files["owner/repo:cliff.toml"] = cliff
	}
	old := ghAPI
	t.Cleanup(func() { ghAPI = old })
	ghAPI = func(repo, path string) ([]byte, error) {
		switch {
		case b.api != nil:
			return nil, b.api
		case path == "repos/owner/repo/releases?per_page=100":
			return []byte(b.releases), nil
		case strings.HasPrefix(path, "repos/owner/repo/compare/"):
			return []byte(`{"status":"ahead","total_commits":0,"commits":[]}`), nil
		}
		return nil, fmt.Errorf("unexpected GitHub read %s", path)
	}
	return b
}

// land lands a commit that names the issue on owner/repo's default branch, a minute after the last.
func (b *clockBug) land(c byte, message string, files ...string) string {
	b.n++
	sha := strings.Repeat(string(c), 40)
	var changed []issues.File
	for _, f := range files {
		changed = append(changed, issues.File{Name: f})
	}
	b.gh.AddCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: b.now.Add(time.Duration(b.n) * time.Minute).Format(time.RFC3339), Message: message + "\n\nRefs #1", Files: changed, Parents: []string{"p"}}, "owner/repo#1")
	return sha
}

func (b *clockBug) done() error { return requireFix(b.cfg, "fb_1", "") }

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

func wantAccepted(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("the done gate refused:\n%v", err)
	}
}

func TestIssue213APlainSubjectInAReleaseClockRepoIsRefused(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	sha := b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), sha, `"Keep the Save form open"`, "not a conventional commit", "releases worker/", "owner/repo's cliff.toml", "^feat", "Features", "^fix", "^perf", ".*BREAKING")
}

func TestIssue213ASkippedTypeAloneDoesNotRelease(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	sha := b.land('a', "chore(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), sha, `"chore(worker): keep the Save form open"`, "commit_parsers[5] (message .*) skips it")
}

func TestIssue213ASkippedTypeAfterAReleasingCommitIsRefused(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	refactor := b.land('b', "refactor(worker): share the Save helper", "worker/src/helper.ts")
	wantRefused(t, b.done(), refactor, `"refactor(worker): share the Save helper"`, "skips it")
}

func TestIssue213AReleasingCommitMayLandWithSkippedTestAndCIWork(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "test(worker): cover Save", "worker/test/save.test.ts")
	b.land('b', "fix(worker): keep the Save form open", "worker/src/save.ts")
	b.land('c', "ci: run the Save test", ".github/workflows/worker.yml")
	wantAccepted(t, b.done())
	if tg := triageOf(t, b.cfg, "fb_1"); len(tg.FixCommits) != 1 || tg.FixCommits[0] != "owner/repo@aaaaaaaaaaaa" {
		t.Errorf("fix commits %v", tg.FixCommits)
	}
}

func TestIssue213ALandingOfOnlyTestsDocsAndCINeedsNoRelease(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "test(worker): cover Save", "worker/test/save.test.ts")
	b.land('b', "docs: note how Save works", "docs/save.md", "README.md", "PRIVACY.md")
	b.land('c', "Run the Save test in CI", ".github/workflows/worker.yml", "worker/test/save2.test.ts")
	wantAccepted(t, b.done())
}

func TestIssue213MarkdownInsideAComponentShips(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	prompt := b.land('a', "Tighten the review prompt", "worker/prompts/review.md", "worker/test/prompt.test.ts")
	docs := b.land('b', "docs(prompts): tighten the hub prompt", "prompts/hub.md")
	wantRefused(t, b.done(), prompt, docs, "releases worker/", "releases prompts/")
}

func TestIssue213AReleasingCommitClearsOnlyItsOwnComponent(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	plain := b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	// A releasing commit on another file leaves the plain one's change unreleased.
	b.land('b', "feat(ios): show the Save button", "ios/Save.swift")
	wantRefused(t, b.done(), plain, "releases worker/")
	// As in jai/prhub#213: a later fix(worker) commit cuts the Worker release that carries the plain commit's change.
	b.land('c', "fix(worker): release the Save form fix", "worker/README.md")
	wantAccepted(t, b.done())

	b = releaseClockBug(t, prhubCliff(t))
	both := b.land('a', "Keep approvals across PRs", "worker/src/approve.ts", "PRKit/Sources/Approve.swift", "worker/test/approve.test.ts")
	b.land('b', "fix(worker): release approvals", "worker/src/approve.ts")
	wantRefused(t, b.done(), both, "releases PRKit/")
	if err := b.done(); err != nil && strings.Contains(err.Error(), "releases PRKit/, worker/") {
		t.Errorf("the worker/ change was released: %v", err)
	}

	// A shared root is in every component's paths.
	b = releaseClockBug(t, prhubCliff(t))
	b.land('a', "Keep the Save form open", "worker/src/save.ts", "PRKit/Sources/Save.swift", "worker/test/save.test.ts")
	b.land('b', "fix(build): pin the toolchain", "Makefile")
	wantAccepted(t, b.done())
}

func TestIssue213AnEarlierReleasingCommitDoesNotClearALaterPlainOne(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	plain := b.land('b', "Also keep it open on retry", "worker/src/save.ts")
	wantRefused(t, b.done(), plain, `"Also keep it open on retry"`)
}

func TestIssue213ACommitAReleaseDeliversIsAccepted(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), "releases worker/")
	b.releases = `[{"tag_name":"v1.4.0","name":"v1.4.0","html_url":"https://github.com/owner/repo/releases/tag/v1.4.0","published_at":"` + b.now.Add(time.Hour).Format(time.RFC3339) + `"}]`
	wantAccepted(t, b.done())
	b.api = errors.New("gh api: HTTP 502")
	b.land('b', "Also keep it open on retry", "worker/src/save.ts")
	wantRefused(t, b.done(), "releases", "HTTP 502", "try again")
}

func TestIssue213RevertsCancelAsTheCandidateScriptDoes(t *testing.T) {
	// A fix, its revert and the revert's revert: the fix stands.
	b := releaseClockBug(t, prhubCliff(t))
	fix := b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	revert := b.land('b', fmt.Sprintf("Revert \"fix(worker): keep the Save form open\"\n\nThis reverts commit %s.", fix), "worker/src/save.ts", "worker/test/save.test.ts")
	b.land('c', fmt.Sprintf("Reapply \"fix(worker): keep the Save form open\"\n\nThis reverts commit %s.", revert), "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())

	// A reverted fix releases nothing, so it does not clear a plain commit.
	b = releaseClockBug(t, prhubCliff(t))
	plain := b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	fix = b.land('b', "fix(worker): release it", "worker/src/save.ts")
	b.land('c', fmt.Sprintf("Revert \"fix(worker): release it\"\n\nThis reverts commit %s.", fix), "worker/src/save.ts")
	wantRefused(t, b.done(), plain)

	// Reverting the revert brings the fix back.
	b.land('d', fmt.Sprintf("Revert \"Revert fix\" (%s)", strings.Repeat("c", 12)), "worker/src/save.ts")
	wantAccepted(t, b.done())

	// A subject that starts with Revert and names no commit is judged like any other.
	b = releaseClockBug(t, prhubCliff(t))
	timeout := b.land('a', "Revert the Save timeout to 30s", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), timeout, "not a conventional commit")

	// So is a revert of a commit outside the landing: the release clock skips it.
	b = releaseClockBug(t, prhubCliff(t))
	outside := b.land('a', fmt.Sprintf("Revert \"feat(worker): retry Save\"\n\nThis reverts commit %s.", strings.Repeat("e", 40)), "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), outside)
}

func TestIssue213AMergeCommitIsNotJudged(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	merge := b.land('a', "Merge pull request #12 from owner/save", "worker/src/save.ts", "worker/test/save.test.ts")
	c := b.gh.Commits["owner/repo@"+merge]
	c.Parents = []string{"p1", "p2"}
	b.gh.Commits["owner/repo@"+merge] = c
	wantAccepted(t, b.done())
}

func TestIssue213ARepoWithoutCliffTomlIsUnchanged(t *testing.T) {
	b := releaseClockBug(t, "")
	b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())
}

func TestIssue213TheGateReadsTheReposOwnCliffToml(t *testing.T) {
	// A repo whose clock releases chore commits, and nothing else.
	choresOnly := "[git]\ncommit_parsers = [\n  { message = \"^chore\", group = \"Chores\" },\n  { message = \".*\", skip = true },\n]\n"
	b := releaseClockBug(t, choresOnly)
	b.land('a', "chore(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())
	b = releaseClockBug(t, choresOnly)
	fix := b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), fix, "skips it", "^chore", "Chores")

	// prhub's preprocessor turns a FeedbackKit update into a fix.
	b = releaseClockBug(t, prhubCliff(t))
	b.land('a', "chore(deps): update dependency jai/feedbackkit to v0.52.0", "Package.resolved", "Tests/SaveTests.swift")
	wantAccepted(t, b.done())

	// prhub's body parser releases a breaking change described in the body.
	b = releaseClockBug(t, prhubCliff(t))
	b.land('a', "docs(worker): rename the Save route\n\nThe old route is BREAKING for old clients.", "worker/src/routes.ts", "worker/test/routes.test.ts")
	wantAccepted(t, b.done())
}

func TestIssue213ACommandPreprocessorIsJudgedWithout(t *testing.T) {
	// One release-clock repo's preprocessor runs a script that only turns skipped commits into fixes.
	b := releaseClockBug(t, testCliff(t, "command-preprocessor-cliff.toml"))
	b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())
	b = releaseClockBug(t, testCliff(t, "command-preprocessor-cliff.toml"))
	plain := b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), plain, `judged without commit_preprocessors[0] ((?s)^.*$ runs "bash ci/release-type.sh")`)
}

func TestIssue213ACommitOffTheDefaultBranchIsNotJudged(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	// An abandoned validation-branch commit still names the issue on its timeline.
	b.gh.OffBranch["owner/repo@"+b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")] = true
	b.land('b', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())
}

func TestIssue213UnreadableOrUnsupportedCliffTomlRefuses(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	b.gh.FailFile = errors.New("gh api: HTTP 502")
	wantRefused(t, b.done(), "owner/repo's cliff.toml", "HTTP 502", "try again")
	b.gh.FailFile = nil
	b.gh.FailOnBranch = errors.New("gh api: HTTP 502")
	wantRefused(t, b.done(), "default branch", "HTTP 502", "try again")
	b.gh.FailOnBranch = nil
	for cliff, want := range map[string]string{
		"[git]\ncommit_parsers = [ { message = \"^feat(\", group = \"Features\" } ]\n":                                "commit_parsers[0].message",
		"[git]\nfilter_commits = true\ncommit_parsers = [ { message = \"^feat\", group = \"Features\" } ]\n":          "git.filter_commits",
		"[git]\ncommit_parsers = [ { sha = \"abc\", skip = true }, { message = \"^feat\", group = \"Features\" } ]\n": "git.commit_parsers.sha",
		"[git]\nconventional_commits = true\n":                                                                        "no git.commit_parsers",
	} {
		b.gh.Files["owner/repo:cliff.toml"] = cliff
		wantRefused(t, b.done(), "owner/repo's cliff.toml", want, "tell the Orchestrator")
	}
	b.gh.Files["owner/repo:cliff.toml"] = prhubCliff(t)
	wantAccepted(t, b.done())
}

func TestIssue213BuildersAreToldTheCommitSubjectRule(t *testing.T) {
	want := "- Commit subjects in repos with a cliff.toml must be conventional, with a type that cliff.toml keeps (feat, fix or perf in these repos: type(scope): ...); the release clock skips anything else.\n"
	if !strings.Contains(builderRules, want) {
		t.Fatalf("builderRules missing %q", want)
	}
}
