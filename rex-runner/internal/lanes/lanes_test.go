package lanes

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".yml") || strings.HasSuffix(e.Name(), ".yaml") {
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out[e.Name()] = string(raw)
		}
	}
	return out
}

func names(t *testing.T, workflows map[string]string, files []string) []string {
	t.Helper()
	found, err := Lanes(workflows, files, "main")
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, l := range found {
		out = append(out, l.File)
	}
	return out
}

// pushLanes: every workflow a push to main can start, whatever its paths.
func pushLanes(t *testing.T, workflows map[string]string) []string {
	t.Helper()
	var out []string
	for file, text := range workflows {
		tr, err := ParseTriggers(text, file)
		if err != nil {
			t.Fatal(err)
		}
		if tr.Push == nil {
			continue
		}
		push := map[string][]string{}
		for k, v := range tr.Push {
			if k != "paths" && k != "paths-ignore" {
				push[k] = v
			}
		}
		if ok, _ := RunsOnPush(push, []string{"any"}, "main"); ok {
			out = append(out, file)
		}
	}
	sort.Strings(out)
	return out
}

// git diff --name-only --no-renames 3baa436b^ 3baa436b in jai/prhub: #173, which merged after six hand-picked lanes
// passed and broke test-ui-ios on main.
var pr173 = strings.Fields(`PRKit/Sources/PRKit/PRAskSheet.swift PRKit/Sources/PRKit/PRDescriptionView.swift
PRKit/Sources/PRKit/PRKeyLinesSummaryCard.swift PRKit/Sources/PRKit/PRKitHost.swift PRKit/Sources/PRKit/PRScreen.swift
PRKit/Sources/PRKit/PRSession+Diff.swift PRKit/Sources/PRKit/PRSession+ReviewDetails.swift
PRKit/Sources/PRKit/PRSession.swift PRKit/Tests/PRKitTests/Unit/PRReviewDetailsTests.swift
app/PRHub/Views/AccountViews.swift app/PRHubCore/Analytics/AnalyticsEvent.swift app/PRHubCore/App/PRHubHost.swift
app/PRHubCore/Debug/PRHubFixtureEnvironment.swift app/PRHubCore/Hosted/AccountClient.swift
app/PRHubCore/Pairing/DeviceConfig.swift app/PRHubTests/Integration/PRHubTests.swift
app/PRHubTests/Unit/HostedConfigDecodeTests.swift app/PRHubTests/Unit/HostedProtocolTests.swift
app/PRHubUITests/PRHubHostedUITests.swift docs/api.md worker/src/account-core.ts worker/src/account.ts
worker/src/ai-jobs.ts worker/src/ai-problem.ts worker/src/ai-run.ts worker/src/ai.ts worker/src/ask-setup.ts
worker/src/config.ts worker/src/env.ts worker/src/hosted.ts worker/src/index.ts
worker/test/integration/runtime/hosted-ai.test.ts worker/test/integration/runtime/key-lines-status.test.ts
worker/test/unit/hosted.test.ts worker/test/unit/versioned.test.ts`)

func TestPRHub173ListsEveryLaneItsMergeRanTestUIIOSIncluded(t *testing.T) {
	// The on: blocks of 3baa436b, the workflows #173's merge ran (3baa436b^ has the same ones), and of prhub's main now.
	for _, dir := range []string{"testdata/prhub-173", "testdata/prhub-main"} {
		t.Run(dir, func(t *testing.T) { prhub173(t, readDir(t, dir)) })
	}
	// At 3baa436b test-ui-ios couldn't be dispatched: the list flags it (#178 added workflow_dispatch).
	found := mustUnion(t, readDir(t, "testdata/prhub-173"), readDir(t, "testdata/prhub-173"), pr173)
	refused := strings.Join(Refused(found), " ")
	if !strings.Contains(refused, "test-ui-ios.yml (no workflow_dispatch)") {
		t.Fatalf("refused = %s", refused)
	}
}

func prhub173(t *testing.T, prhub map[string]string) {
	if len(pr173) != 35 {
		t.Fatalf("fixture has %d files", len(pr173))
	}
	want := []string{
		"lint-ios.yml", "lint-prkit.yml", "lint-worker.yml",
		"test-integration-ios.yml", "test-integration-prkit.yml", "test-integration-worker.yml",
		"test-ui-ios.yml", "test-ui-mac.yml", "test-ui-prkit.yml",
		"test-unit-ios.yml", "test-unit-prkit.yml", "test-unit-worker.yml",
	}
	if got := names(t, prhub, pr173); !reflect.DeepEqual(got, want) {
		t.Fatalf("lanes = %v\nwant    %v", got, want)
	}
	// Tag, renovate-branch and dispatch-only workflows never run on a push to main.
	all := names(t, prhub, []string{"Package.resolved", "app/x.swift", ".github/workflows/release.yml"})
	for _, file := range []string{"deploy-worker.yml", "release.yml", "resolve-packages.yml",
		"generate-release-candidate.yml", "notify-update-available.yml", "automerge-renovate.yml"} {
		for _, got := range all {
			if got == file {
				t.Errorf("%s listed for a push to main", file)
			}
		}
	}
}

// git diff --name-only --no-renames 3b0ef28...9bb1b4e: jai/feedbackkit#90, whose GO watched a hand-picked list that
// left out lint-kit.
var fk90 = []string{
	".github/workflows/generate-release-candidate.yml", ".github/workflows/lint-workflows.yml",
	".github/workflows/release.yml", "Makefile", "docs/workflow.md", "scripts/kit-release.sh",
	"scripts/test_kit_release.py",
}

func fkWorkflows(t *testing.T) map[string]string {
	return readDir(t, filepath.Join("..", "..", "..", ".github", "workflows"))
}

func TestFeedbackKit90ListsLintKit(t *testing.T) {
	want := []string{"lint-kit.yml", "lint-workflows.yml", "test-integration-kit.yml", "test-unit-kit.yml"}
	// The on: blocks at 3b0ef28 and 9bb1b4e, the workflows #90's merge ran.
	found := mustUnion(t, readDir(t, "testdata/feedbackkit-90/base"), readDir(t, "testdata/feedbackkit-90/head"), fk90)
	got := []string{}
	for _, l := range found {
		got = append(got, l.File)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lanes at #90 = %v\nwant    %v", got, want)
	}
	if refused := Refused(found); !reflect.DeepEqual(refused, []string{"lint-workflows.yml (no workflow_dispatch)"}) {
		t.Fatalf("refused at #90 = %v", refused)
	}
	// This repo's workflows now.
	if got := names(t, fkWorkflows(t), fk90); !reflect.DeepEqual(got, want) {
		t.Fatalf("lanes = %v\nwant    %v", got, want)
	}
	// A diff touching only .github/** (not workflows) still starts the kit lanes, and not lint-workflows.
	want = []string{"lint-kit.yml", "test-integration-kit.yml", "test-unit-kit.yml"}
	if got := names(t, fkWorkflows(t), []string{".github/CODEOWNERS"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("lanes = %v\nwant    %v", got, want)
	}
	if got := names(t, fkWorkflows(t), []string{"rex-runner/internal/lanes/lanes.go"}); !reflect.DeepEqual(got, []string{"rex-runner.yml"}) {
		t.Fatalf("a runner-only diff lists %v", got)
	}
}

func TestEveryFeedbackKitPushLaneCanBeDispatched(t *testing.T) {
	workflows := fkWorkflows(t)
	lanes := pushLanes(t, workflows)
	if len(lanes) < 5 {
		t.Fatalf("push lanes = %v", lanes)
	}
	for _, file := range lanes {
		tr, _ := ParseTriggers(workflows[file], file)
		if !tr.Dispatch {
			t.Errorf("%s runs on a push to main but has no workflow_dispatch, so it can't run before a merge", file)
		}
		if neverDispatch.MatchString(file) {
			t.Errorf("%s runs on a push to main but --dispatch refuses release/deploy workflows", file)
		}
	}
}

func TestEveryPRHubPushLaneCanBeDispatched(t *testing.T) {
	prhub := readDir(t, "testdata/prhub-main")
	lanes := pushLanes(t, prhub)
	if len(lanes) != 13 {
		t.Fatalf("push lanes = %v", lanes)
	}
	if refused := Refused(mustUnion(t, prhub, prhub, []string{"app/x", "PRKit/x", "worker/x", ".github/workflows/x.yml"})); len(refused) != 0 {
		t.Fatalf("refused: %v", refused)
	}
}

func mustUnion(t *testing.T, base, head map[string]string, files []string) []Lane {
	t.Helper()
	found, err := Union(base, head, files, "main")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestGitHubFilterRules(t *testing.T) {
	cases := []struct {
		patterns []string
		value    string
		want     bool
	}{
		{[]string{"app/**"}, "app/a/b/c.swift", true},
		{[]string{"app/*"}, "app/a/b.swift", false},
		{[]string{"app/*"}, "app/b.swift", true},
		{[]string{"**/README.md"}, "README.md", true},
		{[]string{"**/README.md"}, "a/b/README.md", true},
		{[]string{"*.md"}, "docs/a.md", false},
		{[]string{"**.md"}, "docs/a.md", true},
		{[]string{".swift*"}, ".swiftlint.yml", true},
		{[]string{"Package.*"}, "Package.swift", true},
		{[]string{"Package.*"}, "PackageXswift", false},
		{[]string{"app/**", "!app/docs/**"}, "app/docs/x.md", false},
		{[]string{"app/**", "!app/docs/**"}, "app/src/x.swift", true},
		{[]string{"app/**", "!app/docs/**", "app/docs/keep.md"}, "app/docs/keep.md", true},
		{[]string{"!app/**"}, "app/x", false},
	}
	for _, c := range cases {
		got, err := Matches(c.patterns, c.value)
		if err != nil || got != c.want {
			t.Errorf("Matches(%v, %q) = %v, %v; want %v", c.patterns, c.value, got, err, c.want)
		}
	}
}

func TestPathsIgnoreNegationNoFilterAndBranches(t *testing.T) {
	one := func(yaml string, files ...string) int {
		t.Helper()
		found, err := Lanes(map[string]string{"x.yml": yaml}, files, "main")
		if err != nil {
			t.Fatalf("%q: %v", yaml, err)
		}
		return len(found)
	}
	ignore := "on:\n  push:\n    paths-ignore: [\"docs/**\"]\n"
	if one(ignore, "docs/a.md") != 0 || one(ignore, "docs/a.md", "b") != 1 {
		t.Error("paths-ignore: a workflow runs when any file is outside the ignored paths")
	}
	negIgnore := "on:\n  push:\n    paths-ignore: [\"docs/**\", \"!docs/api.md\"]\n"
	if one(negIgnore, "docs/a.md") != 0 || one(negIgnore, "docs/api.md") != 1 {
		t.Error("paths-ignore with ! negation")
	}
	neg := "on:\n  push:\n    branches: [main]\n    paths:\n      - 'app/**'\n      - '!app/docs/**'\n"
	if one(neg, "app/docs/x.md") != 0 || one(neg, "app/docs/x.md", "app/x.swift") != 1 {
		t.Error("paths with ! negation")
	}
	if one("on:\n  push:\n", "anything") != 1 || one("on: push\n", "x") != 1 || one("on: [push, pull_request]\n", "x") != 1 {
		t.Error("a push with no filter runs on every push")
	}
	if one("on:\n  push:\n    branches: [main]\n", "x") != 1 {
		t.Error("branches: [main] with no paths runs on every push to main")
	}
	for _, other := range []string{
		"on:\n  push:\n    branches: [release]\n",
		"on:\n  push:\n    branches: ['renovate/**']\n    paths: [Package.resolved]\n",
		"on:\n  push:\n    branches-ignore: [main]\n",
		"on:\n  push:\n    tags: [v*]\n",
		"on:\n  pull_request:\n    paths: [\"**\"]\n  workflow_dispatch:\n",
	} {
		if one(other, "Package.resolved") != 0 {
			t.Errorf("%q runs on a push to main", other)
		}
	}
	if one("on:\n  push:\n    branches: ['**']\n    paths: [a]\n", "a") != 1 ||
		one("on:\n  push:\n    branches: [main, 'releases/**']\n", "a") != 1 {
		t.Error("branch globs that cover main")
	}
	// The default branch is the repo's, not always main.
	found, err := Lanes(map[string]string{"x.yml": "on:\n  push:\n    branches: [master]\n"}, []string{"a"}, "master")
	if err != nil || len(found) != 1 {
		t.Errorf("master default branch: %v %v", found, err)
	}
}

func TestParseTriggersShapes(t *testing.T) {
	text := "name: x\n\"on\":\n# a note at column 0\n\n  push:\n    # paths of the app\n    branches: [main] # trailing\n" +
		"    paths: [\"app/**\", 'x', y, 'it''s']\n    paths-ignore:\n    - docs/**   # indentless block list\n" +
		"  workflow_dispatch: {}\n  release:\n    types: [published]\njobs:\n  a:\n"
	got, err := ParseTriggers(text, "x.yml")
	want := Triggers{Dispatch: true, Push: map[string][]string{
		"branches": {"main"}, "paths": {"app/**", "x", "y", "it's"}, "paths-ignore": {"docs/**"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v\nwant %+v", got, err, want)
	}
	multi := "on:\n    push:\n        paths: [\n          \"a/**\",\n          b\n        ]\n    workflow_dispatch:\n"
	got, err = ParseTriggers(multi, "m.yml")
	if err != nil || !reflect.DeepEqual(got.Push["paths"], []string{"a/**", "b"}) || !got.Dispatch {
		t.Fatalf("multi-line flow list: %+v %v", got, err)
	}
	for _, text := range []string{
		"on:\n  workflow_call:\n  schedule:\n    - cron: '0 * * * *'\n",
		"on:\n  schedule:\n  - cron: '0 * * * *'\n  workflow_call:\n",
	} {
		if got, err := ParseTriggers(text, "s"); err != nil || got.Push != nil || got.Dispatch {
			t.Fatalf("%q: %+v %v", text, got, err)
		}
	}
	if got, err := ParseTriggers("on: \"push\"\n", "q"); err != nil || got.Push == nil {
		t.Fatalf("quoted on: %+v %v", got, err)
	}
	// A comment inside a multi-line list, even one with commas or brackets, adds no pattern.
	commented := "on:\n  push:\n    paths-ignore: [ # docs, images\n      \"docs/**\",\n      \"*.md\" # markdown, images/**\n" +
		"      , 'a # b' # ]\n    ]\n"
	got, err = ParseTriggers(commented, "c.yml")
	if err != nil || !reflect.DeepEqual(got.Push["paths-ignore"], []string{"docs/**", "*.md", "a # b"}) {
		t.Fatalf("commented list: %+v %v", got, err)
	}
	if found, err := Lanes(map[string]string{"c.yml": commented}, []string{"images/x.png"}, "main"); err != nil || len(found) != 1 {
		t.Fatalf("images/ is not ignored: %v %v", found, err)
	}
}

func TestPRHub188WorkflowListAnchorsAndAliases(t *testing.T) {
	for _, test := range []struct {
		name     string
		filter   string
		patterns []string
		matches  string
		misses   string
	}{
		{"paths", "paths", []string{"src/**", "!src/docs/**"}, "src/main.go", "src/docs/a.md"},
		{"paths-ignore", "paths-ignore", []string{"docs/**", "*.md"}, "src/main.go", "docs/a.md"},
		{"branches", "branches", []string{"main", "release/**"}, "main", "develop"},
	} {
		for _, anchorEvent := range []string{"push", "pull_request"} {
			t.Run(test.name+"/anchor-in-"+anchorEvent, func(t *testing.T) {
				aliasEvent := "push"
				if anchorEvent == "push" {
					aliasEvent = "pull_request"
				}
				workflow := "on:\n  " + anchorEvent + ":\n    " + test.filter + ": &shared\n"
				for _, pattern := range test.patterns {
					workflow += "      - '" + pattern + "'\n"
				}
				workflow += "  " + aliasEvent + ":\n    " + test.filter + ": *shared\n  workflow_dispatch:\n"
				triggers, err := ParseTriggers(workflow, "example.yml")
				if err != nil || !triggers.Dispatch || !reflect.DeepEqual(triggers.Push[test.filter], test.patterns) {
					t.Fatalf("triggers = %+v, %v; want %v", triggers, err, test.patterns)
				}
				for _, tc := range []struct {
					value string
					want  bool
				}{{test.matches, true}, {test.misses, false}} {
					branch, file := "main", tc.value
					if test.filter == "branches" {
						branch, file = tc.value, "src/main.go"
					}
					got, err := Lanes(map[string]string{"example.yml": workflow}, []string{file}, branch)
					if err != nil || (len(got) == 1) != tc.want {
						t.Errorf("lanes for %q = %v, %v; want lane = %v", tc.value, got, err, tc.want)
					}
				}
			})
		}
	}
}

func TestPRHub188AliasBeforeAnchorFailsInsteadOfDroppingALane(t *testing.T) {
	for _, workflow := range []string{
		"on:\n  push:\n    paths: *shared\n  pull_request:\n    paths: &shared\n      - src/**\n",
		"on:\n  pull_request:\n    paths: *shared\n  push:\n    paths: &shared\n      - src/**\n",
		"on:\n  push:\n  pull_request:\n    paths: *shared\n  pull_request_target:\n    paths: &shared\n      - src/**\n",
	} {
		got, err := Lanes(map[string]string{"example.yml": workflow}, []string{"src/main.go"}, "main")
		if err == nil || !strings.Contains(err.Error(), "example.yml") || len(got) != 0 {
			t.Errorf("lanes = %v, %v; want workflow error", got, err)
		}
	}
}

func TestPRHub188WorkflowYAMLShapes(t *testing.T) {
	for _, text := range []string{
		"on:\n  push: {branches: [main]}\n  workflow_dispatch:\n",
		"on: {push: {branches: [main]}, workflow_dispatch: null}\n",
		"on:\n  pull_request: &trigger {branches: [main]}\n  push: *trigger\n  workflow_dispatch:\n",
	} {
		got, err := ParseTriggers(text, "example.yml")
		want := Triggers{Push: map[string][]string{"branches": {"main"}}, Dispatch: true}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %+v, %v; want %+v", text, got, err, want)
		}
	}
	for _, text := range []string{"on:\n  - push\n  - workflow_dispatch\n", "on: [push, workflow_dispatch]\n"} {
		got, err := ParseTriggers(text, "example.yml")
		if err != nil || got.Push == nil || !got.Dispatch {
			t.Errorf("%q: got %+v, %v", text, got, err)
		}
	}
}

func TestAFilterItCantReadFailsInsteadOfDroppingALane(t *testing.T) {
	for text, want := range map[string]string{
		"jobs: {}\n":                                                                             "no top-level on:",
		"on:\n  push:\n    types: [x]\n":                                                         "unsupported filter",
		"on:\n  push:\n    paths: [\"app/**\" x, b]\n":                                           "invalid workflow YAML",
		"on:\n  push:\n    paths: [a,, b]\n":                                                     "invalid workflow YAML",
		"on:\n  push:\n    paths: app/**\n":                                                      "expected a list",
		"on:\n  push:\n    paths:\n":                                                             "expected a list",
		"on:\n  push:\n    paths: [a\n":                                                          "invalid workflow YAML",
		"on:\n  push:\n    paths:\n      - !docs/**\n":                                           "expected a nonempty string pattern",
		"on:\n  push:\n    paths: [*.md]\n":                                                      "invalid workflow YAML",
		"on:\n  push:\n    paths: [a]\n    paths: [b]\n":                                         "given twice",
		"on:\n  push:\n    paths: [\"a\\\\b\"]\n":                                                "can't read escaped pattern",
		"on:\n  push:\n   paths: [a]\n    branches: [main]\n":                                    "invalid workflow YAML",
		"on:\n\tpush:\n":                                                                         "invalid workflow YAML",
		"on:\n  push:\n    paths:\n      - foo:\n":                                               "expected a nonempty string pattern",
		"on:\n  push:\n    paths: *missing\n":                                                    "invalid workflow YAML",
		"on:\n  pull_request:\n    paths: &shared src/**\n  push:\n    paths: *shared\n":         "expected a list",
		"on:\n  pull_request:\n    paths: &shared [src/**, null]\n  push:\n    paths: *shared\n": "expected a nonempty string pattern",
		"on: {push: {}}\non: pull_request\n":                                                     "given twice",
		"on: {push: {}, push: {}}\n":                                                             "given twice",
		"on: push\n---\non: pull_request\n":                                                      "expected a single YAML document",
		"on: push\njobs: [bad\n":                                                                 "invalid workflow YAML",
	} {
		if _, err := ParseTriggers(text, "example.yml"); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "example.yml") {
			t.Errorf("%q: err = %v, want %q", text, err, want)
		}
	}
	for _, pattern := range []string{"app/?.swift", "**/*.{yml,yaml}", "app/[ab]/**", "a+"} {
		if _, err := Lanes(map[string]string{"x.yml": "on:\n  push:\n    paths: [\"" + pattern + "\"]\n"}, []string{"a"}, "main"); err == nil ||
			!strings.Contains(err.Error(), "unsupported") {
			t.Errorf("%s: %v", pattern, err)
		}
	}
}

func TestUnionReadsBaseAndHeadWorkflows(t *testing.T) {
	base := map[string]string{
		"test-a.yml":   "on:\n  push:\n    branches: [main]\n    paths: [\"a/**\"]\n  workflow_dispatch:\n",
		"test-old.yml": "on:\n  push:\n    branches: [main]\n    paths: [\"a/**\"]\n  workflow_dispatch:\n",
	}
	head := map[string]string{
		// head drops dispatch from test-a and widens nothing; adds test-new.
		"test-a.yml":   "on:\n  push:\n    branches: [main]\n    paths: [\"a/**\"]\n",
		"test-new.yml": "on:\n  push:\n    branches: [main]\n    paths: [\"a/**\"]\n  workflow_dispatch:\n",
	}
	got := mustUnion(t, base, head, []string{"a/x"})
	want := []Lane{{File: "test-a.yml"}, {File: "test-new.yml", Dispatch: true}, {File: "test-old.yml", BaseOnly: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if refused := Refused(got); !reflect.DeepEqual(refused, []string{"test-a.yml (no workflow_dispatch)", "test-old.yml (only in base)"}) {
		t.Fatalf("refused = %v", refused)
	}
}
