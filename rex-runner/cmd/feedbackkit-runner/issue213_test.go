package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/issues/issuestest"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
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
}

func releaseClockBug(t *testing.T, cliff string) *clockBug {
	t.Helper()
	b := &clockBug{cfg: config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}, gh: issuestest.NewGitHub(map[string]bool{"owner/repo": false}), now: time.Now().UTC()}
	withIssueTracking(t, b.cfg, b.gh, &issuestest.Judge{}, b.now)
	trackedBug(t, b.cfg, b.gh, b.now)
	if cliff != "" {
		b.gh.Files["owner/repo:cliff.toml"] = cliff
	}
	return b
}

// components gives owner/repo a candidate workflow that lists its components.
func (b *clockBug) components(workflow string) {
	b.gh.Files["owner/repo:"+issues.CandidateWorkflow] = workflow
}

// tag names owner/repo's commit sha with a tag.
func (b *clockBug) tag(name, sha string) {
	if b.gh.TagSHAs["owner/repo"] == nil {
		b.gh.TagSHAs["owner/repo"] = map[string]string{}
	}
	b.gh.TagSHAs["owner/repo"][name] = sha
}

// other lands someone else's commit on owner/repo's default branch, one that does not name the issue.
func (b *clockBug) other(c byte, message string, files ...string) string {
	b.n++
	sha := strings.Repeat(string(c), 40)
	var changed []issues.File
	for _, f := range files {
		changed = append(changed, issues.File{Name: f})
	}
	b.gh.AddBranchCommit(issues.CommitInfo{Repo: "owner/repo", SHA: sha, Date: b.now.Add(time.Duration(b.n) * time.Minute).Format(time.RFC3339), Message: message, Files: changed, Parents: []string{"p"}})
	return sha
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

// Without a candidate workflow that lists components, each top-level folder is judged as one; with no release tags,
// the clock reads the whole branch.

func TestIssue213APlainSubjectInAReleaseClockRepoIsRefused(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	sha := b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), sha, `"Keep the Save form open"`, "not a conventional commit", "top-level worker (no release yet)",
		"judged by top-level folder", "lists no component paths", "owner/repo's cliff.toml", "^feat", "Features", "^fix", "^perf", ".*BREAKING")
}

func TestIssue213ASkippedTypeAloneDoesNotRelease(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	sha := b.land('a', "chore(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), sha, `"chore(worker): keep the Save form open"`, "commit_parsers[5] (message .*) skips it")
}

func TestIssue213ASkippedTypeBesideAReleasingCommitIsRefused(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	refactor := b.land('b', "refactor(ios): share the Save helper", "ios/Helper.swift")
	wantRefused(t, b.done(), refactor, `"refactor(ios): share the Save helper"`, "skips it", "top-level ios")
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
	wantRefused(t, b.done(), prompt, docs, "top-level worker", "top-level prompts")
}

func TestIssue213AReleasingCommitClearsOnlyItsOwnComponent(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	plain := b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	// A releasing commit on another component leaves the plain one's change unreleased.
	b.land('b', "feat(ios): show the Save button", "ios/Save.swift")
	wantRefused(t, b.done(), plain, "top-level worker")
	// As in jai/prhub#213: a later fix(worker) commit cuts the Worker release that carries the plain commit's change.
	b.land('c', "fix(worker): release the Save form fix", "worker/README.md")
	wantAccepted(t, b.done())

	b = releaseClockBug(t, prhubCliff(t))
	both := b.land('a', "Keep approvals across PRs", "worker/src/approve.ts", "PRKit/Sources/Approve.swift", "worker/test/approve.test.ts")
	b.land('b', "fix(worker): release approvals", "worker/src/approve.ts")
	wantRefused(t, b.done(), both, "top-level PRKit")
	if err := b.done(); err != nil && strings.Contains(err.Error(), "top-level worker") {
		t.Errorf("the worker change was released: %v", err)
	}
}

func TestIssue213AKeptCommitAnywhereAfterTheReleaseShipsAPlainOne(t *testing.T) {
	// The clock cuts at the head of the branch: a fix before a plain commit, with no release between, carries both.
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	b.land('b', "Also keep it open on retry", "worker/src/save.ts")
	wantAccepted(t, b.done())

	// Not when a release came between: the fix is in it, and nothing kept comes after.
	b = releaseClockBug(t, prhubCliff(t))
	fix := b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	b.tag("v1.4.0", fix)
	plain := b.land('b', "Also keep it open on retry", "worker/src/save.ts")
	wantRefused(t, b.done(), plain, "top-level worker since v1.4.0")
	// Someone else's kept commit on the same component after the release ships it.
	b.other('c', "fix(worker): retry Save", "worker/src/retry.ts")
	wantAccepted(t, b.done())
}

func TestIssue213ACommitAReleaseHasIsAccepted(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.land('a', "Keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), "top-level worker (no release yet)")
	b.tag("v1.4.0", b.other('b', "fix(ios): show the Save button", "ios/Save.swift"))
	wantAccepted(t, b.done())
	b.gh.FailTags = errors.New("gh api: HTTP 502")
	wantRefused(t, b.done(), "owner/repo's tags", "HTTP 502", "try again")
	b.gh.FailTags = nil
	b.gh.FailBetween = errors.New("gh api: HTTP 502")
	b.land('c', "Also keep it open on retry", "worker/src/save.ts")
	wantRefused(t, b.done(), "commits since v1.4.0", "HTTP 502", "try again")
}

func TestIssue213RevertsCancelAsTheCandidateScriptDoes(t *testing.T) {
	// A fix, its revert and the revert's revert: the fix stands.
	b := releaseClockBug(t, prhubCliff(t))
	fix := b.land('a', "fix(worker): keep the Save form open", "worker/src/save.ts", "worker/test/save.test.ts")
	revert := b.land('b', fmt.Sprintf("Revert \"fix(worker): keep the Save form open\"\n\nThis reverts commit %s.", fix), "worker/src/save.ts", "worker/test/save.test.ts")
	b.land('c', fmt.Sprintf("Reapply \"fix(worker): keep the Save form open\"\n\nThis reverts commit %s.", revert), "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())

	// A reverted fix releases nothing, so it does not ship a plain commit.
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

	// A revert of another chat's commit after the release cancels both, as the script cancels them.
	b = releaseClockBug(t, prhubCliff(t))
	theirs := b.other('a', "Retry Save on a timeout", "worker/src/save.ts")
	b.land('b', fmt.Sprintf("Revert \"Retry Save on a timeout\"\n\nThis reverts commit %s.", theirs), "worker/src/save.ts", "worker/test/save.test.ts")
	wantAccepted(t, b.done())

	// A revert of a commit a release already has cancels nothing: the clock skips the revert subject.
	b = releaseClockBug(t, prhubCliff(t))
	fix = b.other('a', "fix(worker): retry Save", "worker/src/save.ts")
	b.tag("v1.4.0", fix)
	released := b.land('b', fmt.Sprintf("Revert \"fix(worker): retry Save\"\n\nThis reverts commit %s.", fix), "worker/src/save.ts", "worker/test/save.test.ts")
	wantRefused(t, b.done(), released, "top-level worker since v1.4.0")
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

	// A commit that names the issue and that GitHub does not serve is not left out.
	b.gh.Refs["owner/repo#1"] = append(b.gh.Refs["owner/repo#1"], issues.CommitRef{Repo: "owner/repo", SHA: strings.Repeat("d", 40)})
	wantRefused(t, b.done(), "owner/repo@dddddddddddd", "no such commit", "try again", `--no-fix-reason "<why the fix ships>"`)
}

func TestIssue213BuildersAreToldTheCommitSubjectRule(t *testing.T) {
	want := "- Commit subjects in repos with a cliff.toml must be conventional, with a type that cliff.toml keeps (feat, fix or perf in these repos: type(scope): ...); the release clock skips anything else.\n"
	if !strings.Contains(builderRules, want) {
		t.Fatalf("builderRules missing %q", want)
	}
}

// Components, as the repo's candidate workflow lists them.

func TestIssue213AReleaseOfOneComponentDoesNotShipAnother(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	plain := b.land('a', "Keep approvals across PRs", "app/Approve.swift", "worker/src/approve.ts", "worker/test/approve.test.ts")
	fix := b.land('b', "fix(worker): release approvals", "worker/src/approve.ts")
	b.tag("worker-v0.2.0", fix)
	wantRefused(t, b.done(), plain, "ios (no release yet) (paths: app PRKit", "components and their paths are read from "+issues.CandidateWorkflow)
	if err := b.done(); err != nil && strings.Contains(err.Error(), "worker ") {
		t.Errorf("the worker change was refused: %v", err)
	}
	// A root file in every component's paths ships them all.
	b.land('c', "fix(build): pin the toolchain", "Makefile")
	wantAccepted(t, b.done())
}

func TestIssue213AFileInNoComponentIsNotJudged(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.land('a', "Keep the self-host template quiet", "deploy/wrangler.template.jsonc", "worker/test/config.test.ts")
	b.land('b', "fix(worker): release it", "worker/src/config.ts")
	wantAccepted(t, b.done())
	// A test in a component's paths ships with it, and needs no release of its own.
	b = releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.land('a', "test(worker): pin the contract fixture", "PRKit/Tests/PRContractFixtures/Fixtures/approve.json", "worker/test/contract.test.ts")
	wantAccepted(t, b.done())
}

func TestIssue213TestCIAndDocsInComponentPathsNeedNoRelease(t *testing.T) {
	// In prhub, .github/workflows and Makefile are in every component's paths, and tests sit inside component folders.
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.land('a', "test(worker): cover Save", "worker/test/save.test.ts")
	b.land('b', "fix(worker): keep the Save form open", "worker/src/save.ts")
	b.land('c', "ci: run the Save test", ".github/workflows/worker.yml")
	b.land('d', "docs(worker): say how Save retries", "worker/README.md", "docs/save.md")
	wantAccepted(t, b.done())
	// A test-only landing after a release needs none either.
	b = releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.2.0", b.other('a', "fix(worker): retry Save", "worker/src/save.ts"))
	b.land('b', "test(worker): cover the Save retry", "worker/test/save.test.ts")
	wantAccepted(t, b.done())
}

func TestIssue213ACommitAfterACandidateBeingReleasedIsRefused(t *testing.T) {
	// A kept commit is cut as a candidate; a plain commit lands while that candidate is released. The release tags
	// the candidate's commit, so nothing kept carries the plain one.
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('a', "fix(worker): first Save", "worker/src/save.ts"))
	fix := b.other('b', "fix(worker): retry Save", "worker/src/save.ts")
	b.tag("rc-worker-v0.1.1-bbbbbbb", fix)
	b.gh.ActiveRuns["owner/repo:rc-worker-v0.1.1-bbbbbbb"] = true
	plain := b.land('c', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	wantRefused(t, b.done(), plain, "worker since the candidate rc-worker-v0.1.1-bbbbbbb, not released yet")
	// A kept commit after the candidate carries it into the next one.
	b.other('d', "fix(worker): keep the retry quiet", "worker/src/retry.ts")
	wantAccepted(t, b.done())

	// A plain commit the candidate already has rides it.
	b = releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('a', "fix(worker): first Save", "worker/src/save.ts"))
	b.land('b', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	fix = b.other('c', "fix(worker): retry Save", "worker/src/save.ts")
	b.tag("rc-worker-v0.1.1-ccccccc", fix)
	b.gh.ActiveRuns["owner/repo:rc-worker-v0.1.1-ccccccc"] = true
	wantAccepted(t, b.done())
	// A candidate that is not newer than the release is done with.
	b.tag("worker-v0.1.1", fix)
	b.tag("rc-worker-v0.1.1-ccccccc", fix)
	plain = b.land('d', "Keep it open on retry", "worker/src/form.ts")
	wantRefused(t, b.done(), plain, "worker since worker-v0.1.1 ")
}

func TestIssue213ADeadCandidateIsNotTheBase(t *testing.T) {
	// A candidate whose release run failed or was cancelled never ships: the clock cuts the same version again from
	// the release, so a kept commit after the release still carries a plain commit after the dead candidate.
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('a', "fix(worker): first Save", "worker/src/save.ts"))
	b.tag("rc-worker-v0.1.1-bbbbbbb", b.other('b', "fix(worker): retry Save", "worker/src/save.ts"))
	b.land('c', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	wantAccepted(t, b.done())

	// A dead candidate of a higher version beside a live one of a lower version: the live one is the base.
	b = releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('a', "fix(worker): first Save", "worker/src/save.ts"))
	b.tag("rc-worker-v0.2.0-bbbbbbb", b.other('b', "feat(worker): retry Save", "worker/src/save.ts"))
	b.other('c', fmt.Sprintf("Revert \"feat(worker): retry Save\"\n\nThis reverts commit %s.", strings.Repeat("b", 40)), "worker/src/save.ts")
	live := b.other('d', "fix(worker): time Save out", "worker/src/save.ts")
	b.tag("rc-worker-v0.1.1-ddddddd", live)
	b.gh.ActiveRuns["owner/repo:rc-worker-v0.1.1-ddddddd"] = true
	plain := b.land('e', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	wantRefused(t, b.done(), plain, "worker since the candidate rc-worker-v0.1.1-ddddddd, not released yet")

	b.gh.FailRuns = errors.New("gh api: HTTP 502")
	wantRefused(t, b.done(), "is being released", "HTTP 502", "try again")
}

func TestIssue213AStaleComponentIsReadByPath(t *testing.T) {
	// Many kept commits since the component's release, none of them on its paths: GitHub lists the commits on each
	// path, rather than the check reading every kept commit's files.
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('0', "fix(worker): first Save", "worker/src/save.ts"))
	plain := b.land('1', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	for i := range 30 {
		b.other(byte('A'+i), fmt.Sprintf("fix(ios): step %d", i), "app/Step.swift")
	}
	calls := b.gh.CommitCalls
	wantRefused(t, b.done(), plain, "worker since worker-v0.1.0")
	if n := b.gh.CommitCalls - calls; n > 5 {
		t.Errorf("%d commit reads", n)
	}
	if b.gh.TouchingCalls == 0 {
		t.Error("the component's paths were not listed")
	}
	b.other('a', "fix(worker): keep the form quiet", "deploy/hosted/wrangler.jsonc")
	wantAccepted(t, b.done())
}

func TestIssue213AStaleComponentWithAGlobOnlyPathSaysWhatToDo(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.components("jobs:\n  c:\n    steps:\n      - run: |\n          case $component in\n          notes) paths=(--include-path '*.notes') ;;\n          esac\n")
	plain := b.land('0', "Reword the notes", "a.notes", "a.test.ts")
	for i := range 25 {
		b.other(byte('A'+i), fmt.Sprintf("fix(ios): step %d", i), "app/Step.swift")
	}
	wantRefused(t, b.done(), `the path "*.notes", which names no folder`, `--no-fix-reason "<why the fix ships>"`)
	_ = plain
}

// caseArmWorkflow sources a script of shell case arms, one repo's shape: two components under one top-level folder.
const caseArmWorkflow = `name: generate-release-candidate
on: workflow_dispatch
jobs:
  candidate:
    runs-on: ubuntu-latest
    steps:
      - run: |
          source scripts/component-paths.sh
          for component in alpha beta; do
            component_paths "$component"
            npx --yes git-cliff@2.14.2 "${paths[@]}" --tag-pattern "^$component-v" --bumped-version
          done
`

// caseArmScript starts with the real script's header, whose comment names --include-path.
const caseArmScript = `#!/usr/bin/env bash
# The paths each component ships from, as git-cliff --include-path arguments (generate-release-candidate.yml, release.yml).
# A commit counts toward a component's next version only when it touches one of these.
component_paths() {
	case $1 in
	alpha) paths=(--include-path 'worker/alpha/**' --include-path 'go.mod') ;;
	beta) paths=(--include-path 'collector/**' --include-path 'worker/beta/**'
		--include-path 'hosts/*/beta.json') ;;
	*) return 1 ;;
	esac
}
`

func TestIssue213ComponentsSplitUnderOneFolderAreJudgedApart(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.components(caseArmWorkflow)
	b.gh.Files["owner/repo:scripts/component-paths.sh"] = caseArmScript
	plain := b.land('a', "Keep the alpha clock steady", "worker/alpha/clock.ts", "worker/alpha/clock.test.ts")
	b.land('b', "fix(beta): report the host load", "worker/beta/load.ts", "hosts/one/beta.json")
	wantRefused(t, b.done(), plain, "alpha (no release yet) (paths: worker/alpha/** go.mod)")
	b.land('c', "fix(alpha): release the clock fix", "worker/alpha/README.md")
	wantAccepted(t, b.done())

	// A sourced script that is not there leaves the components unknown.
	delete(b.gh.Files, "owner/repo:scripts/component-paths.sh")
	wantRefused(t, b.done(), "scripts/component-paths.sh", "tell the Orchestrator")
}

// TestIssue213TheReplayedLandingIsAccepted replays jai/prhub#213's landing as the default branch stood when its done
// report ran (01:40 UTC on 1 January): ios-v0.61.12 has 25d9e42's app and PRKit change, the prkit candidate
// rc-prkit-v0.61.12-0f3cf87, then being released, has its PRKit change, 6a60af9's fix(worker) ships every Worker change, and the
// self-host template is in no component.
func TestIssue213TheReplayedLandingIsAccepted(t *testing.T) {
	var landing struct {
		Base       string            `json:"base"`
		Tags       map[string]string `json:"tags"`
		ActiveRuns []string          `json:"active_runs"`
		Commits    []struct {
			SHA     string   `json:"sha"`
			Date    string   `json:"date"`
			Parents int      `json:"parents"`
			Refs    bool     `json:"refs_213"`
			Message string   `json:"message"`
			Files   []string `json:"files"`
		} `json:"commits"`
	}
	if err := json.Unmarshal([]byte(testCliff(t, "prhub-213-landing.json")), &landing); err != nil {
		t.Fatal(err)
	}
	replay := func(upTo string) error {
		t.Helper()
		cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
		gh := issuestest.NewGitHub(map[string]bool{"jai/prhub": false})
		decided := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
		withIssueTracking(t, cfg, gh, &issuestest.Judge{}, time.Date(2027, 1, 1, 1, 40, 0, 0, time.UTC))
		gh.Add("jai/prhub", 213, "Approval results and diagnostics never shipped", "open", "", "feedback", "bug")
		tg := issues.Triage{Status: issues.StatusDone, Kind: issues.KindBug, Repo: "jai/prhub", Issue: 213, URL: issues.IssueURL("jai/prhub", 213), Action: issues.ActionOpened, Since: decided, DecidedAt: decided}
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{ChatID: "fb_1", App: "demo", Login: "octocat", Repo: "jai/prhub", Triage: &tg}); err != nil {
			t.Fatal(err)
		}
		gh.Files["jai/prhub:cliff.toml"] = prhubCliff(t)
		gh.Files["jai/prhub:"+issues.CandidateWorkflow] = testCliff(t, "prhub-generate-release-candidate.yml")
		gh.TagSHAs["jai/prhub"] = landing.Tags
		for _, tag := range landing.ActiveRuns {
			gh.ActiveRuns["jai/prhub:"+tag] = true
		}
		gh.AddBranchCommit(issues.CommitInfo{Repo: "jai/prhub", SHA: landing.Base, Date: "2026-12-30T12:57:24Z", Message: "worker-v0.53.5", Parents: []string{"p"}})
		for _, c := range landing.Commits {
			info := issues.CommitInfo{Repo: "jai/prhub", SHA: c.SHA, Date: c.Date, Message: c.Message, Parents: make([]string, c.Parents)}
			for _, f := range c.Files {
				info.Files = append(info.Files, issues.File{Name: f})
			}
			if c.Refs {
				gh.AddCommit(info, "jai/prhub#213")
			} else {
				gh.AddBranchCommit(info)
			}
			if strings.HasPrefix(c.SHA, upTo) {
				break
			}
		}
		return requireFix(cfg, "fb_1", "")
	}
	wantAccepted(t, replay("6a60af9"))

	// Before 6a60af9, the Worker changes had no kept commit, and the gate names each, for worker alone.
	err := replay("f2b6e25")
	wantRefused(t, err, "25d9e42140a09210f21deb2eade85ea3655f66ab", "a6b1d9a", "f2b6e25", "worker since worker-v0.53.5")
	// ea0e122 changes only a Worker test.
	for _, not := range []string{"ios ", "prkit ", "99fee2b", "4a99bdf", "dbb4d66", "ea0e122", "top-level", "not released yet"} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("refusal names %q:\n%v", not, err)
		}
	}
}

func TestIssue213AFirstAttemptFailureStaysTheBaseUntilTheWatchdogWindowPasses(t *testing.T) {
	// The release clock's watchdog re-runs a candidate whose first attempt failed, within its next 20-minute sweep;
	// a second failure, or a failure long ago, is dead.
	for _, c := range []struct {
		name string
		run  issuestest.Run
		base bool
	}{
		{"attempt 1 failed 5 minutes ago", issuestest.Run{Status: "completed", Conclusion: "failure", Attempt: 1, UpdatedAt: time.Now().Add(-5 * time.Minute)}, true},
		{"attempt 1 cancelled 5 minutes ago", issuestest.Run{Status: "completed", Conclusion: "cancelled", Attempt: 1, UpdatedAt: time.Now().Add(-5 * time.Minute)}, true},
		{"attempt 1 timed out 5 minutes ago", issuestest.Run{Status: "completed", Conclusion: "timed_out", Attempt: 1, UpdatedAt: time.Now().Add(-5 * time.Minute)}, true},
		{"attempt 1 failed 40 minutes ago", issuestest.Run{Status: "completed", Conclusion: "failure", Attempt: 1, UpdatedAt: time.Now().Add(-40 * time.Minute)}, false},
		{"attempt 2 failed 5 minutes ago", issuestest.Run{Status: "completed", Conclusion: "failure", Attempt: 2, UpdatedAt: time.Now().Add(-5 * time.Minute)}, false},
		{"attempt 1 succeeded 5 minutes ago", issuestest.Run{Status: "completed", Conclusion: "success", Attempt: 1, UpdatedAt: time.Now().Add(-5 * time.Minute)}, false},
		{"attempt 2 in progress", issuestest.Run{Status: "in_progress", Attempt: 2, UpdatedAt: time.Now().Add(-50 * time.Minute)}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := releaseClockBug(t, prhubCliff(t))
			b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
			b.tag("worker-v0.1.0", b.other('a', "fix(worker): first Save", "worker/src/save.ts"))
			b.tag("rc-worker-v0.1.1-bbbbbbb", b.other('b', "fix(worker): retry Save", "worker/src/save.ts"))
			b.gh.RefRuns["owner/repo:rc-worker-v0.1.1-bbbbbbb"] = []issuestest.Run{c.run}
			plain := b.land('c', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
			if c.base {
				wantRefused(t, b.done(), plain, "worker since the candidate rc-worker-v0.1.1-bbbbbbb, not released yet")
			} else {
				wantAccepted(t, b.done())
			}
		})
	}
}

func TestIssue213TwoActiveCandidatesTakeTheNewest(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('a', "fix(worker): first Save", "worker/src/save.ts"))
	b.tag("rc-worker-v0.1.1-bbbbbbb", b.other('b', "fix(worker): retry Save", "worker/src/save.ts"))
	b.land('c', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	b.tag("rc-worker-v0.1.2-ddddddd", b.other('d', "fix(worker): time Save out", "worker/src/save.ts"))
	b.gh.ActiveRuns["owner/repo:rc-worker-v0.1.1-bbbbbbb"] = true
	b.gh.ActiveRuns["owner/repo:rc-worker-v0.1.2-ddddddd"] = true
	// The plain commit rides the newer candidate.
	wantAccepted(t, b.done())
	plain := b.land('e', "Keep it open on retry", "worker/src/form.ts")
	wantRefused(t, b.done(), plain, "worker since the candidate rc-worker-v0.1.2-ddddddd, not released yet")
}

func TestIssue213ARepoJudgedByFolderFollowsItsKitCandidate(t *testing.T) {
	// Repos without component lists tag their candidates after the kit (rc-kit-v..., rc-sdk-v...), with v releases.
	b := releaseClockBug(t, prhubCliff(t))
	b.tag("v0.1.0", b.other('a', "fix: first Save", "Sources/Save.swift"))
	b.tag("rc-kit-v0.1.1-bbbbbbb", b.other('b', "fix: retry Save", "Sources/Save.swift"))
	plain := b.land('c', "Keep the Save form open", "Sources/Form.swift", "Tests/FormTests.swift")
	wantAccepted(t, b.done()) // the candidate's run is done
	b.gh.ActiveRuns["owner/repo:rc-kit-v0.1.1-bbbbbbb"] = true
	wantRefused(t, b.done(), plain, "top-level Sources since the candidate rc-kit-v0.1.1-bbbbbbb, not released yet")

	// A candidate named after a release prefix of its own maps to that prefix.
	b = releaseClockBug(t, prhubCliff(t))
	b.tag("v0.1.0", b.other('a', "fix: first Save", "Sources/Save.swift"))
	b.tag("ios-v0.1.0", b.other('b', "fix(ios): first screen", "ios/Screen.swift"))
	b.tag("rc-ios-v0.1.1-ccccccc", b.other('c', "fix(ios): retry screen", "ios/Screen.swift"))
	b.gh.ActiveRuns["owner/repo:rc-ios-v0.1.1-ccccccc"] = true
	plain = b.land('d', "Keep the Save form open", "Sources/Form.swift", "Tests/FormTests.swift")
	b.other('e', "fix: keep the form quiet", "Sources/Quiet.swift")
	wantAccepted(t, b.done())
}

func TestIssue213TooManyCommitsOnAPathSaysWhatToDo(t *testing.T) {
	b := releaseClockBug(t, prhubCliff(t))
	b.components(testCliff(t, "prhub-generate-release-candidate.yml"))
	b.tag("worker-v0.1.0", b.other('0', "fix(worker): first Save", "worker/src/save.ts"))
	b.land('1', "Keep the Save form open", "worker/src/form.ts", "worker/test/form.test.ts")
	for i := range 25 {
		b.other(byte('A'+i), fmt.Sprintf("fix(ios): step %d", i), "app/Step.swift")
	}
	b.gh.FailTouching = fmt.Errorf("owner/repo's main has more than 1000 commits that change worker: %w", issues.ErrTouchingTruncated)
	wantRefused(t, b.done(), "more than 1000 commits that change worker", `--no-fix-reason "<why the fix ships>"`)
}
