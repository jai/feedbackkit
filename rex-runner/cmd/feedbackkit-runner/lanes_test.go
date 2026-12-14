package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
)

// mapAPI serves fixed GET bodies by path.
type mapAPI map[string]string

func (m mapAPI) Get(path, accept string) ([]byte, error) {
	if body, ok := m[path]; ok {
		return []byte(body), nil
	}
	return nil, fmt.Errorf("unexpected GET %s", path)
}

func (m mapAPI) Post(path string, body []byte) ([]byte, error) {
	return nil, fmt.Errorf("unexpected POST %s", path)
}

func TestLanesCommandFlagsLanesThatCantRunBeforeTheMerge(t *testing.T) {
	base := strings.Repeat("a", 40)
	head := strings.Repeat("b", 40)
	blob := func(s string) string {
		b, _ := json.Marshal(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(s)), "encoding": "base64"})
		return string(b)
	}
	tree := `{"truncated": false, "tree": [
	  {"path": ".github/workflows/lint-kit.yml", "mode": "100644", "type": "blob", "sha": "k1"},
	  {"path": ".github/workflows/lint-workflows.yml", "mode": "100644", "type": "blob", "sha": "w1"},
	  {"path": ".github/workflows/release.yml", "mode": "100644", "type": "blob", "sha": "r1"},
	  {"path": "scripts/kit-release.sh", "mode": "100755", "type": "blob", "sha": "%s"}]}`
	api := mapAPI{
		"repos/o/r": `{"default_branch": "main"}`,
		"repos/o/r/compare/" + base + "..." + head + "?per_page=1": `{"merge_base_commit": {"sha": "` + base + `"}}`,
		"repos/o/r/git/commits/" + base:                            `{"tree": {"sha": "tb"}}`,
		"repos/o/r/git/commits/" + head:                            `{"tree": {"sha": "th"}}`,
		"repos/o/r/git/trees/tb?recursive=1":                       fmt.Sprintf(tree, "s1"),
		"repos/o/r/git/trees/th?recursive=1":                       strings.Replace(fmt.Sprintf(tree, "s2"), `"w1"`, `"w2"`, 1),
		"repos/o/r/git/blobs/k1":                                   blob("on:\n  push:\n    branches: [main]\n    paths: [\"scripts/**\", \".github/**\"]\n  workflow_dispatch:\n"),
		"repos/o/r/git/blobs/w1":                                   blob("on:\n  push:\n    branches: [main]\n    paths: [.github/workflows/**]\n"),
		"repos/o/r/git/blobs/w2":                                   blob("on:\n  push:\n    branches: [main]\n    paths: [.github/workflows/**]\n"),
		"repos/o/r/git/blobs/r1":                                   blob("on:\n  push:\n    tags: [rc-kit-v*]\n"),
	}
	old := newLanesAPI
	newLanesAPI = func(context.Context, string) lanes.API { return api }
	t.Cleanup(func() { newLanesAPI = old })

	var out, errOut bytes.Buffer
	if code := exitLanes(context.Background(), []string{"--repo", "o/r", "--base", base, "--head", head}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := "lint-kit.yml\nlint-workflows.yml\tNO workflow_dispatch: can't run before the merge\n"
	if out.String() != want {
		t.Fatalf("stdout = %q\nwant %q", out.String(), want)
	}
	if !strings.Contains(errOut.String(), "2 lane(s) a merge to main starts") || !strings.Contains(errOut.String(), "2 changed file(s)") {
		t.Fatalf("stderr = %q", errOut.String())
	}

	out.Reset()
	if code := exitLanes(context.Background(), []string{"--repo", "o/r", "--base", base, "--head", head, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("json exit %d", code)
	}
	var got struct {
		Lanes          []lanes.Lane `json:"lanes"`
		Undispatchable []string     `json:"undispatchable"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Lanes) != 2 ||
		len(got.Undispatchable) != 1 || got.Undispatchable[0] != "lint-workflows.yml (no workflow_dispatch)" {
		t.Fatalf("json = %s (%v)", out.String(), err)
	}

	// --dispatch refuses before it starts anything (mapAPI fails any POST).
	out.Reset()
	errOut.Reset()
	code := exitLanes(context.Background(), []string{"--repo", "o/r", "--base", base, "--head", head, "--dispatch", "--ref", "ci/x"}, &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "nothing was started: lint-workflows.yml") {
		t.Fatalf("dispatch exit %d: %s", code, errOut.String())
	}
}

func TestLanesCommandUsage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--repo", "o/r", "--base", "a"},
		{"--repo", "or", "--base", "a", "--head", "b"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "--dispatch"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "--ref", "x"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "extra"},
	} {
		var out, errOut bytes.Buffer
		if code := exitLanes(context.Background(), args, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "usage:") {
			t.Errorf("%v: exit %d %q", args, code, errOut.String())
		}
	}
}
