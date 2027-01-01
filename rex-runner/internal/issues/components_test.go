package issues

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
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
	script := "component_paths() {\n\tcase $1 in\n\talpha) paths=(--include-path 'worker/alpha/**' --include-path \"go.mod\") ;;\n\tbeta) paths=(--include-path 'collector/**'\n\t\t--include-path 'hosts/*/beta.json') ;;\n\t*) return 1 ;;\n\tesac\n}\n"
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
