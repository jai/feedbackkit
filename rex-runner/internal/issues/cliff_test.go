package issues

import (
	"os"
	"strings"
	"testing"
)

// The release-clock check for jai/prhub#213 follows git-cliff 2.14 and git-conventional. Each case here is what
// git-cliff does with the same message.

func prhubClock(t *testing.T) ReleaseClock {
	t.Helper()
	raw, err := os.ReadFile("testdata/prhub-cliff.toml")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := ParseReleaseClock(raw)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

func TestIssue213PrhubsCliffTomlKeepsOnlyReleasingTypes(t *testing.T) {
	rc := prhubClock(t)
	for _, c := range []struct {
		message string
		group   string // empty: skipped
		uncon   bool
	}{
		{"feat(worker): retry Save", "Features", false},
		{"fix: keep the form open\n\nRefs jai/prhub#213", "Fixes", false},
		{"perf(worker)!: read replies by key", "Performance", false},
		{"refactor(worker)!: drop the old route", "Breaking changes", false},
		{"docs: rename the route\n\nThis is BREAKING for old clients.", "Breaking changes", false},
		{"chore(deps): update dependency jai/feedbackkit to v0.52.0", "Fixes", false},
		{"chore(deps): update dependency wrangler to v4", "", false},
		{"test(worker): cover Save", "", false},
		{"ci: run the Save test", "", false},
		{"chore: tidy", "", false},
		// A BREAKING CHANGE footer is not the body, so prhub's body parser does not see it.
		{"docs: rename\n\nBREAKING CHANGE: the old route is gone", "", false},
		{"Keep the Save form open", "", true},
		{"Fix the Save form (worker)", "", true},
		{"Merge pull request #12 from owner/branch", "", true},
		{`Revert "feat(worker): retry Save"`, "", true},
		// The body must begin one blank line after the summary.
		{"fix: keep the form open\nRefs jai/prhub#213", "", true},
		{"fix(): empty scope", "", true},
		{"fix:", "", true},
	} {
		v := rc.Judge(strings.Repeat("a", 40), c.message)
		if v.Kept != (c.group != "") || v.Group != c.group || v.Unconventional != c.uncon {
			t.Errorf("%q: %+v, want group %q unconventional %v", c.message, v, c.group, c.uncon)
		}
		if !v.Kept && v.Reason == "" {
			t.Errorf("%q: skipped with no reason", c.message)
		}
	}
	accepted := strings.Join(rc.Accepted(), "; ")
	for _, want := range []string{"message ^feat → Features", "message ^fix → Fixes", "message ^perf → Performance", "body .*BREAKING → Breaking changes", "conventional commit", "fix(deps): $1"} {
		if !strings.Contains(accepted, want) {
			t.Errorf("accepted %q lacks %q", accepted, want)
		}
	}
	if strings.Contains(accepted, "message .*") {
		t.Errorf("accepted lists the skip parser: %q", accepted)
	}
}

func TestIssue213KeysACliffTomlLeavesOutTakeGitCliffsDefaults(t *testing.T) {
	// No [git] keys at all: git-cliff's default parsers, which keep docs and test commits and drop unconventional ones.
	rc, err := ParseReleaseClock([]byte("[changelog]\nbody = \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if v := rc.Judge("a", "test: cover Save"); !v.Kept || !strings.Contains(v.Group, "Testing") {
		t.Errorf("test commit: %+v", v)
	}
	if v := rc.Judge("a", "chore(deps): bump"); v.Kept {
		t.Errorf("chore(deps): %+v", v)
	}
	if v := rc.Judge("a", "Keep the form open"); v.Kept || !v.Unconventional {
		t.Errorf("plain subject: %+v", v)
	}

	// Unconventional commits kept, and a parser list with no catch-all: an unmatched commit is kept with no group.
	rc, err = ParseReleaseClock([]byte("[git]\nfilter_unconventional = false\ncommit_parsers = [ { message = \"^feat\", group = \"Features\" }, { message = \"^Keep\", skip = true } ]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if v := rc.Judge("a", "Fix the form"); !v.Kept || v.Group != "" {
		t.Errorf("unmatched plain subject: %+v", v)
	}
	if v := rc.Judge("a", "Keep the form open"); v.Kept || v.Unconventional {
		t.Errorf("skipped plain subject: %+v", v)
	}

	rc, err = ParseReleaseClock([]byte("[git]\nfilter_commits = true\ncommit_parsers = [ { message = \"^feat\", group = \"Features\" } ]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if v := rc.Judge("a", "fix: keep the form"); v.Kept || !strings.Contains(v.Reason, "filter_commits") {
		t.Errorf("filtered: %+v", v)
	}

	rc, err = ParseReleaseClock([]byte("[git]\nrequire_conventional = true\nconventional_commits = true\ncommit_parsers = [ { message = \".*\", group = \"All\" } ]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if v := rc.Judge("a", "Keep the form"); v.Kept || !v.Unconventional || !strings.Contains(v.Reason, "require_conventional") {
		t.Errorf("required: %+v", v)
	}
}

func TestIssue213ParsersFollowGitCliffsOrder(t *testing.T) {
	rc, err := ParseReleaseClock([]byte(`[git]
protect_breaking_commits = true
commit_parsers = [
  { message = "^fix\\(worker\\)", group = "Worker", continue = true },
  { footer = "^Security", group = "Security" },
  { sha = "BBBB", skip = true },
  { message = "^fix", body = "release", group = "Fixes" },
  { message = ".*", skip = true },
]
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sha, message, group string
	}{
		// A continuing parser sets the group, and the next match keeps its own.
		{"a", "fix(worker): x\n\nrelease it", "Fixes"},
		// A continuing parser does not keep a commit the catch-all skips.
		{"a", "fix(worker): x", ""},
		{"a", "chore: x\n\nSecurity: patched", "Security"},
		{"bbbb", "fix: x\n\nrelease it", ""},
		// Both conditions of one parser must hold.
		{"a", "fix: x\n\nno", ""},
		// protect_breaking_commits keeps a breaking commit a skip parser would drop.
		{"a", "chore!: x", ""},
	} {
		v := rc.Judge(c.sha, c.message)
		if v.Kept != (c.group != "" || strings.HasPrefix(c.message, "chore!")) || v.Group != c.group {
			t.Errorf("%s %q: %+v, want group %q", c.sha, c.message, v, c.group)
		}
	}
}

func TestIssue213UnsupportedCliffSettingsAreErrors(t *testing.T) {
	for _, c := range []struct{ toml, want string }{
		{"[git]\nprocessing_order = [\"commit_parsers\"]\n", "processing_order"},
		{"[git]\ncommit_preprocessors = [ { pattern = \".*\", replace_command = \"typos -\" } ]\n", "replace_command"},
		{"[git]\ncommit_parsers = [ { field = \"author.name\", pattern = \"bot\", skip = true } ]\n", "author.name"},
		{"[git]\ncommit_parsers = [ { message = \"(\", group = \"x\" } ]\n", "commit_parsers[0].message"},
		{"[git\n", "toml"},
	} {
		if _, err := ParseReleaseClock([]byte(c.toml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want an error naming %q", c.toml, err, c.want)
		}
	}
}

func TestIssue213ConventionalCommitGrammar(t *testing.T) {
	for _, c := range []struct {
		message  string
		ok       bool
		body     string
		footers  []string
		breaking bool
	}{
		{"feat: x", true, "", nil, false},
		{"feat: x\n", true, "", nil, false},
		{"feat(a-b): x\n\nbody line\nmore\n\nRefs #12\nCo-authored-by: A <a@example.com>\n", true, "body line\nmore", []string{"Refs #12", "Co-authored-by:A <a@example.com>"}, false},
		{"feat: x\n\nRefs: one\ntwo", true, "", []string{"Refs:one\ntwo"}, false},
		{"feat: x\n\nBREAKING CHANGE: gone", true, "", []string{"BREAKING CHANGE:gone"}, true},
		{"feat!: x", true, "", nil, true},
		{"feat: x\n\nRefs:", false, "", nil, false},
		{"Update: x", true, "", nil, false},
		{"feat x", false, "", nil, false},
		{"feat (a): x", false, "", nil, false},
		{"feat(a: x", false, "", nil, false},
		{"feat: x\r\n\r\nbody", true, "body", nil, false},
		{"feat: x\rbody", false, "", nil, false},
	} {
		got, ok := parseConventional(c.message)
		if ok != c.ok {
			t.Errorf("%q: ok %v", c.message, ok)
			continue
		}
		if ok && (got.body != c.body || strings.Join(got.footers, "|") != strings.Join(c.footers, "|") || got.breaking != c.breaking) {
			t.Errorf("%q: %+v", c.message, got)
		}
	}
}
