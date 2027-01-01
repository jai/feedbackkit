package issues

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The release-clock done check (jai/prhub#213) reads each repo's components as its candidate workflow lists them.

func TestIssue213PrhubsMatrixGivesItsComponents(t *testing.T) {
	raw, err := os.ReadFile("testdata/prhub-generate-release-candidate.yml")
	if err != nil {
		t.Fatal(err)
	}
	comps, err := ReleaseComponents(raw, func(string) ([]byte, error) { return nil, fs.ErrNotExist })
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ReleaseComponent{}
	for _, c := range comps {
		got[c.Name] = c
	}
	if len(comps) != 3 || got["ios"].TagPrefix != "ios-v" || got["worker"].TagPrefix != "worker-v" || got["prkit"].TagPrefix != "v" {
		t.Fatalf("%+v", comps)
	}
	for file, want := range map[string][]string{
		"app/Approve.swift":                              {"ios"},
		"PRKit/Sources/Diff.swift":                       {"ios", "prkit"},
		"PRKit/Tests/PRContractFixtures/Fixtures/a.json": {"ios", "prkit", "worker"},
		"deploy/hosted/wrangler.jsonc":                   {"worker"},
		"deploy/wrangler.template.jsonc":                 nil,
		"Makefile":                                       {"ios", "prkit", "worker"},
		".github/workflows/release.yml":                  {"ios", "prkit", "worker"},
		".github/dependabot.yml":                         nil,
		"scripts/ask-trace.sh":                           {"worker"},
		"scripts/ask-trace.sh.bak":                       nil,
		"workers/x.ts":                                   nil,
		"docs/workflow.md":                               nil,
		"worker/prompts/review.md":                       {"worker"},
		"Package.swift":                                  {"ios", "prkit"},
	} {
		var names []string
		for _, c := range comps {
			if c.Matches(file) {
				names = append(names, c.Name)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Errorf("%s: %v, want %v", file, names, want)
		}
	}
}

func TestIssue213CaseArmsGiveComponents(t *testing.T) {
	workflow := "jobs:\n  candidate:\n    steps:\n      - run: |\n          source scripts/component-paths.sh\n          component_paths \"$component\"\n"
	script := "#!/usr/bin/env bash\n# The paths each component ships from, as git-cliff --include-path arguments (generate-release-candidate.yml, release.yml).\ncomponent_paths() {\n\tcase $1 in\n\talpha) paths=(--include-path 'worker/alpha/**' --include-path \"go.mod\") ;;\n\tbeta) paths=(--include-path 'collector/**'\n\t\t--include-path 'hosts/*/beta.json') ;;\n\t*) return 1 ;;\n\tesac\n}\n"
	comps, err := ReleaseComponents([]byte(workflow), func(path string) ([]byte, error) {
		if path != "scripts/component-paths.sh" {
			t.Fatalf("read %s", path)
		}
		return []byte(script), nil
	})
	if err != nil || len(comps) != 2 || comps[0].Name != "alpha" || comps[0].TagPrefix != "alpha-v" || comps[1].Name != "beta" {
		t.Fatalf("%+v %v", comps, err)
	}
	for file, want := range map[string]string{"worker/alpha/a.ts": "alpha", "go.mod": "alpha", "go.mod.x": "", "worker/beta/a.ts": "", "hosts/one/beta.json": "beta", "collector/x/y.go": "beta", "worker/alphabet": ""} {
		got := ""
		for _, c := range comps {
			if c.Matches(file) {
				got += c.Name
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
	// Inline arms, in the workflow itself.
	inline := "jobs:\n  candidate:\n    steps:\n      - run: |\n          case $component in\n          ios) paths=(--include-path 'ios/**') ;;\n          worker) paths=(--include-path 'worker/**' --include-path 'prompts/**') ;;\n          esac\n"
	comps, err = ReleaseComponents([]byte(inline), nil)
	if err != nil || len(comps) != 2 || !comps[1].Matches("prompts/hub.md") || comps[0].Matches("prompts/hub.md") {
		t.Fatalf("%+v %v", comps, err)
	}
}

func TestIssue213AWorkflowWithoutListsGivesNoComponents(t *testing.T) {
	for _, workflow := range []string{
		"jobs:\n  candidate:\n    steps:\n      - run: rc=$(bash scripts/kit-release.sh candidate)\n",
		"jobs:\n  candidate:\n    steps:\n      - run: next=$(npx --yes git-cliff@2.14.2 --unreleased --bumped-version)\n",
	} {
		if comps, err := ReleaseComponents([]byte(workflow), nil); err != nil || len(comps) != 0 {
			t.Errorf("%q: %+v %v", workflow, comps, err)
		}
	}
	if _, err := ReleaseComponents([]byte("jobs: [\n"), nil); err == nil {
		t.Error("bad YAML parsed")
	}
	missing := errors.New("gone")
	if _, err := ReleaseComponents([]byte("jobs:\n  c:\n    steps:\n      - run: source scripts/paths.sh\n"), func(string) ([]byte, error) { return nil, missing }); !errors.Is(err, missing) || !strings.Contains(err.Error(), "scripts/paths.sh") {
		t.Errorf("%v", err)
	}
}

func TestIssue213ReleaseTagsAreReadAsTheCandidateScriptReadsThem(t *testing.T) {
	tags := []string{"v0.61.9", "v0.61.11", "v0.61.10", "ios-v0.61.12", "ios-v0.61.9", "rc-prkit-v0.61.12-0f3cf87", "worker-v0.53.5", "v1.0.0-beta", "vendor-1.0.0"}
	for prefix, want := range map[string]string{"v": "v0.61.11", "ios-v": "ios-v0.61.12", "worker-v": "worker-v0.53.5", "prkit-v": ""} {
		if got := NewestReleaseTag(tags, prefix); got != want {
			t.Errorf("%s: %q, want %q", prefix, got, want)
		}
	}
	if got := ReleaseTagPrefixes(tags); !slices.Equal(got, []string{"v", "ios-v", "worker-v"}) {
		t.Errorf("prefixes %v", got)
	}
}

func TestIssue213AComponentTheReaderMayMissIsAnError(t *testing.T) {
	if _, err := ReleaseComponents([]byte("jobs:\n  c:\n    strategy:\n      matrix:\n        include:\n          - component: ios\n            tag: ios-v\n            paths: app\n          - component: worker\n            paths: ${{ inputs.paths }}\n"), nil); err != nil {
		t.Errorf("a templated path is still a path: %v", err)
	}
	if _, err := ReleaseComponents([]byte("jobs:\n  c:\n    strategy:\n      matrix:\n        include:\n          - component: ios\n            paths: app\n          - component: worker\n"), nil); err == nil || !strings.Contains(err.Error(), "worker gives no paths") {
		t.Errorf("a component without paths: %v", err)
	}
	arms := "jobs:\n  c:\n    steps:\n      - run: |\n          case $c in\n          ios) paths=(--include-path 'ios/**') ;;\n          mac|tv) paths=(--include-path 'mac/**') ;;\n          esac\n"
	if _, err := ReleaseComponents([]byte(arms), nil); err == nil || !strings.Contains(err.Error(), "list 2 --include-path, and this check reads 1") {
		t.Errorf("an arm in another shape: %v", err)
	}
}

func TestIssue213CandidatesAreEveryVersionAboveTheRelease(t *testing.T) {
	tags := []string{"v0.61.11", "rc-prkit-v0.61.11-da91407", "rc-prkit-v0.61.12-0f3cf87", "rc-prkit-v0.62.0-1234abc", "rc-prkit-v0.61.12-1234abc", "rc-ios-v0.61.13-0f3cf87", "ios-v0.61.12", "rc-ios-v0.61.12-0f3cf87", "rc-worker-v0.53.6-6a60af9", "worker-v0.53.6"}
	for _, c := range []struct {
		name, release, prefix string
		want                  []string
	}{
		{"prkit", "v0.61.11", "v", []string{"rc-prkit-v0.62.0-1234abc", "rc-prkit-v0.61.12-0f3cf87", "rc-prkit-v0.61.12-1234abc"}},
		{"ios", "ios-v0.61.12", "ios-v", []string{"rc-ios-v0.61.13-0f3cf87"}},
		{"worker", "worker-v0.53.6", "worker-v", []string{}},
		{"tv", "", "tv-v", []string{}},
	} {
		if got := Candidates(tags, c.name, c.release, c.prefix); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := Candidates([]string{"rc-tv-v0.1.0-abc1234"}, "tv", "", "tv-v"); !slices.Equal(got, []string{"rc-tv-v0.1.0-abc1234"}) {
		t.Errorf("a first candidate: %v", got)
	}
	for path, want := range map[string]string{"worker/alpha/**": "worker/alpha", "hosts/*/beta.json": "hosts", "go.mod": "go.mod", "PRKit/": "PRKit", "*.md": ""} {
		if got, _ := Literal(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

func TestIssue213ShellCommentsAreNotPaths(t *testing.T) {
	for in, want := range map[string]string{
		"# as git-cliff --include-path arguments":               "",
		"  x) paths=(--include-path 'a/**') # --include-path b": "  x) paths=(--include-path 'a/**') ",
		"echo '#not' \"# nor this\" ${#paths[@]} # but this":    "echo '#not' \"# nor this\" ${#paths[@]} ",
	} {
		if got := stripShellComments(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestIssue213ACommentedOutSourceIsNotRead(t *testing.T) {
	workflow := "jobs:\n  c:\n    steps:\n      - run: |\n          # source scripts/old-paths.sh\n          source scripts/component-paths.sh\n"
	comps, err := ReleaseComponents([]byte(workflow), func(path string) ([]byte, error) {
		if path != "scripts/component-paths.sh" {
			return nil, fs.ErrNotExist
		}
		return []byte("case $1 in\nalpha) paths=(--include-path 'alpha/**') ;;\nesac\n"), nil
	})
	if err != nil || len(comps) != 1 {
		t.Fatalf("%+v %v", comps, err)
	}
}

func TestIssue213KitCandidatesGoWithTheVReleases(t *testing.T) {
	tags := []string{"v0.1.0", "ios-v0.1.0", "rc-kit-v0.1.1-abc1234", "rc-sdk-v0.2.0-abc1234", "rc-ios-v0.1.1-abc1234", "rc-kit-v0.0.9-abc1234"}
	prefixes := ReleaseTagPrefixes(tags)
	if got := FolderCandidates(tags, prefixes, "v0.1.0", "v"); !slices.Equal(got, []string{"rc-sdk-v0.2.0-abc1234", "rc-kit-v0.1.1-abc1234"}) {
		t.Errorf("v: %v", got)
	}
	if got := FolderCandidates(tags, prefixes, "ios-v0.1.0", "ios-v"); !slices.Equal(got, []string{"rc-ios-v0.1.1-abc1234"}) {
		t.Errorf("ios-v: %v", got)
	}
}

func TestIssue213ARunMayReleaseWhileTheWatchdogCanRetryIt(t *testing.T) {
	now := time.Date(2027, 1, 1, 1, 45, 0, 0, time.UTC)
	for run, want := range map[WorkflowRun]bool{
		{Status: "queued", Attempt: 1, UpdatedAt: now.Add(-time.Hour)}:                                   true,
		{Status: "completed", Conclusion: "cancelled", Attempt: 1, UpdatedAt: now.Add(-5 * time.Minute)}: true,
		{Status: "completed", Conclusion: "cancelled", Attempt: 1, UpdatedAt: now.Add(-RetryWindow)}:     false,
		{Status: "completed", Conclusion: "failure", Attempt: 2, UpdatedAt: now}:                         false,
		{Status: "completed", Conclusion: "success", Attempt: 1, UpdatedAt: now}:                         false,
		{Status: "completed", Conclusion: "skipped", Attempt: 1, UpdatedAt: now}:                         false,
		{Status: "completed", Conclusion: "startup_failure", Attempt: 1, UpdatedAt: now}:                 true,
	} {
		if got := run.MayRelease(now); got != want {
			t.Errorf("%+v: %v, want %v", run, got, want)
		}
	}
}
