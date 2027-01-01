package issues

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The release-clock check for jai/prhub#213 follows git-cliff and git-conventional. testdata/cliff-golden.json holds
// git-cliff's own verdicts on a corpus of messages under several cliff.toml files.

func readClock(t *testing.T, name string) ReleaseClock {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := ParseReleaseClock(raw)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

type cliffGolden struct {
	GitCliff string            `json:"git_cliff"`
	Configs  map[string]string `json:"configs"` // name: cliff.toml, or "testdata/<file>"
	Messages []string          `json:"messages"`
	Kept     map[string][]bool `json:"kept"` // name: whether git-cliff keeps each message
}

func (g cliffGolden) config(t *testing.T, name string) string {
	t.Helper()
	c := g.Configs[name]
	if path, ok := strings.CutPrefix(c, "testdata/"); ok {
		raw, err := os.ReadFile(filepath.Join("testdata", path))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	return c
}

// TestIssue213JudgeAgreesWithGitCliff checks Judge against the golden verdicts. With GIT_CLIFF_BIN set, it first
// checks them against that git-cliff (run in a new repo with one commit per message); CLIFF_GOLDEN_WRITE=1 records
// that git-cliff's verdicts instead.
func TestIssue213JudgeAgreesWithGitCliff(t *testing.T) {
	raw, err := os.ReadFile("testdata/cliff-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g cliffGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if g.GitCliff != CliffVersion {
		t.Fatalf("the golden verdicts are git-cliff %s's, and the check follows %s", g.GitCliff, CliffVersion)
	}
	if bin := os.Getenv("GIT_CLIFF_BIN"); bin != "" {
		live := gitCliffVerdicts(t, bin, g)
		if os.Getenv("CLIFF_GOLDEN_WRITE") == "1" {
			g.Kept = live
			out, _ := json.MarshalIndent(g, "", "  ")
			if err := os.WriteFile("testdata/cliff-golden.json", append(out, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for name, kept := range live {
			for i, k := range kept {
				if g.Kept[name][i] != k {
					t.Errorf("%s: git-cliff at %s keeps %q: %v; golden: %v", name, bin, g.Messages[i], k, g.Kept[name][i])
				}
			}
		}
	}
	for name := range g.Configs {
		rc, err := ParseReleaseClock([]byte(g.config(t, name)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(g.Kept[name]) != len(g.Messages) {
			t.Fatalf("%s: %d verdicts for %d messages", name, len(g.Kept[name]), len(g.Messages))
		}
		for i, m := range g.Messages {
			if v := rc.Judge(m); v.Kept != g.Kept[name][i] {
				t.Errorf("%s: %q: Judge %+v, git-cliff kept %v", name, m, v, g.Kept[name][i])
			}
		}
	}
}

func gitCliffVerdicts(t *testing.T, bin string, g cliffGolden) map[string][]bool {
	t.Helper()
	if out, err := exec.Command(bin, "--version").Output(); err != nil || !strings.Contains(string(out), g.GitCliff) {
		t.Fatalf("%s is %q (%v); the golden verdicts are git-cliff %s's", bin, out, err, g.GitCliff)
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	index := map[string]int{}
	for i, m := range g.Messages {
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(strings.Repeat("x", i+1)), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "f.txt")
		git("commit", "-q", "--cleanup=verbatim", "-m", m)
		index[git("rev-parse", "HEAD")] = i
	}
	out := map[string][]bool{}
	for name := range g.Configs {
		path := filepath.Join(t.TempDir(), "cliff.toml")
		if err := os.WriteFile(path, []byte(g.config(t, name)), 0o644); err != nil {
			t.Fatal(err)
		}
		raw, err := exec.Command(bin, "--config", path, "--context", "--repository", dir).Output()
		if err != nil {
			t.Fatalf("%s: git-cliff: %v", name, err)
		}
		var releases []struct {
			Commits []struct {
				ID string `json:"id"`
			} `json:"commits"`
		}
		if err := json.Unmarshal(raw, &releases); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		kept := make([]bool, len(g.Messages))
		for _, r := range releases {
			for _, c := range r.Commits {
				if i, ok := index[c.ID]; ok {
					kept[i] = true
				}
			}
		}
		out[name] = kept
	}
	return out
}

func TestIssue213PrhubsCliffTomlSaysWhyAndWhatItKeeps(t *testing.T) {
	rc := readClock(t, "prhub-cliff.toml")
	for message, want := range map[string]Verdict{
		"fix: keep the form open":                                     {Kept: true, Group: "Fixes"},
		"docs: rename the route\n\nThis is BREAKING for old clients.": {Kept: true, Group: "Breaking changes"},
		"chore(deps): update dependency jai/feedbackkit to v0.52.0":   {Kept: true, Group: "Fixes"},
		"test(worker): cover Save":                                    {Reason: "commit_parsers[5] (message .*) skips it"},
		"Keep the Save form open":                                     {Reason: "it is not a conventional commit (type(scope): description, then a blank line before any body)"},
	} {
		if got := rc.Judge(message); got != want {
			t.Errorf("%q: %+v, want %+v", message, got, want)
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

func TestIssue213ACommandPreprocessorIsLeftOut(t *testing.T) {
	rc := readClock(t, "command-preprocessor-cliff.toml")
	if v := rc.Judge("docs(prompts): tighten the hub prompt"); v.Kept {
		t.Errorf("judged as if the command ran: %+v", v)
	}
	if v := rc.Judge("fix(worker): keep the form"); !v.Kept {
		t.Errorf("%+v", v)
	}
	if accepted := strings.Join(rc.Accepted(), "; "); !strings.Contains(accepted, `judged without commit_preprocessors[0] ((?s)^.*$ runs "bash ci/release-type.sh"), which can only keep more`) {
		t.Errorf("accepted %q does not say the command was left out", accepted)
	}
}

func TestIssue213SettingsTheCheckDoesNotFollowAreErrors(t *testing.T) {
	parsers := "commit_parsers = [ { message = \"^feat\", group = \"Features\" } ]\n"
	for _, c := range []struct{ toml, want string }{
		{"[git]\nprocessing_order = [\"commit_parsers\"]\n" + parsers, "git.processing_order"},
		{"[git]\nsplit_commits = true\n" + parsers, "git.split_commits"},
		{"[git]\ninclude_paths = [\"worker/**\"]\n" + parsers, "git.include_paths"},
		{"[git]\ncommit_parsers = [ { field = \"author.name\", pattern = \"bot\", skip = true } ]\n", "git.commit_parsers.field"},
		{"[git]\ncommit_parsers = [ { message = \"^fix\", continue = true } ]\n", "git.commit_parsers.continue"},
		{"[git]\ncommit_parsers = [ { message = \"(\", group = \"x\" } ]\n", "commit_parsers[0].message"},
		{"[git]\nconventional_commits = true\n", "no git.commit_parsers"},
		{"[git\n", "toml"},
	} {
		if _, err := ParseReleaseClock([]byte(c.toml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want an error naming %q", c.toml, err, c.want)
		}
	}
	// Tag, order and link settings do not decide which commits git-cliff keeps.
	if _, err := ParseReleaseClock([]byte("[changelog]\nbody = \"\"\n[git]\ntag_pattern = \"^v\"\nsort_commits = \"oldest\"\nlink_parsers = [ { pattern = \"#(\\\\d+)\", href = \"x\" } ]\n" + parsers)); err != nil {
		t.Error(err)
	}
}

func TestIssue213ConventionalCommitGrammar(t *testing.T) {
	for _, c := range []struct {
		message string
		ok      bool
		body    string
	}{
		{"feat: x", true, ""},
		{"feat: x\n", true, ""},
		{"feat(a-b): x\n\nbody line\nmore\n\nRefs #12\nCo-authored-by: A <a@example.com>\n", true, "body line\nmore"},
		{"feat: x\n\nRefs: one\ntwo", true, ""},
		{"feat: x\n\nBREAKING CHANGE: gone", true, ""},
		{"feat!: x", true, ""},
		{"feat: x\n\nRefs:", false, ""},
		{"Update: x", true, ""},
		{"feat x", false, ""},
		{"feat (a): x", false, ""},
		{"feat(a: x", false, ""},
		{"feat(): x", false, ""},
		{"feat:", false, ""},
		{"feat: x\nbody", false, ""},
		{"feat: x\r\n\r\nbody", true, "body"},
		{"feat: x\rbody", false, ""},
	} {
		body, ok := parseConventional(c.message)
		if ok != c.ok || ok && body != c.body {
			t.Errorf("%q: ok %v body %q", c.message, ok, body)
		}
	}
}
