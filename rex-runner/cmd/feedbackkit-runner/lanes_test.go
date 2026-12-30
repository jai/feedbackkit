package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestPRHub212WaitingReasons(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	head := strings.Repeat("a", 40)
	api := &macDispatchAPI{mapAPI: mapAPI{
		"repos/o/r":            `{"default_branch":"main"}`,
		"repos/o/r/commits/ci": head,
		"repos/o/r/compare/" + head + "..." + head + "?per_page=1": `{"merge_base_commit":{"sha":"` + head + `"}}`,
		"repos/o/r/git/commits/" + head:                            `{"tree":{"sha":"tree"}}`,
		"repos/o/r/git/trees/tree?recursive=1": `{"tree":[
			{"path":".github/workflows/test-ui-a.yml","type":"blob","sha":"mac"},
			{"path":".github/workflows/test-ui-b.yml","type":"blob","sha":"mac"},
			{"path":".github/workflows/unit.yml","type":"blob","sha":"mac"}]}`,
		"repos/o/r/git/blobs/mac": `{"encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte("on: [push, workflow_dispatch]\njobs:\n  test:\n    runs-on: xcode-27")) + `"}`,
	}}
	for _, status := range []string{"queued", "waiting", "requested", "pending", "in_progress"} {
		api.mapAPI["repos/o/r/actions/runs?status="+status+"&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
	}
	old := newLanesAPI
	newLanesAPI = func(context.Context, string) lanes.API { return api }
	t.Cleanup(func() { newLanesAPI = old })
	args := []string{"--repo", "o/r", "--base", head, "--head", head, "--dispatch", "--ref", "ci", "--mac-pool-repos", "o/r", "--mac-pool-size", "2"}
	var out, errOut bytes.Buffer
	if code := exitLanes(context.Background(), args, &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	plain := out.String()
	out.Reset()
	if code := exitLanes(context.Background(), append(args, "--json"), &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	var result struct {
		Runs []struct {
			File, Reason string
			Waiting      bool `json:"waiting_for_mac"`
		}
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || len(result.Runs) != 3 {
		t.Fatalf("dispatch JSON: %s (%v)", out.String(), err)
	}
	for i, want := range []string{"one builder UI", "slots available"} {
		run := result.Runs[i+1]
		if !run.Waiting || !strings.Contains(run.Reason, want) || !strings.Contains(plain, run.File+": "+run.Reason) {
			t.Errorf("want %q for %s in JSON and text, got %+v, %s", want, run.File, run, plain)
		}
	}
	api.mapAPI["repos/o/r/actions/runners?per_page=100&page=1"] = `{"total_count":1,"runners":[{"id":1,"status":"online","labels":[{"name":"xcode-27"}]}]}`
	out.Reset()
	if code := exitLanes(context.Background(), args, &out, &errOut); code != 1 || len(api.posts) != 2 {
		t.Fatalf("expected all lanes deferred, got %d, %v", code, api.posts)
	}
	for _, run := range result.Runs {
		if !strings.Contains(out.String(), run.File+": builder Mac jobs exceed") {
			t.Errorf("missing capacity reason for %s: %s", run.File, out.String())
		}
	}
}

func TestLanesCommandUsage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--repo", "o/r", "--base", "a"},
		{"--repo", "or", "--base", "a", "--head", "b"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "--dispatch"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "--ref", "x"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "--mac-lane", "check.yml"},
		{"--repo", "o/r", "--base", "a", "--head", "b", "extra"},
	} {
		var out, errOut bytes.Buffer
		if code := exitLanes(context.Background(), args, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "usage:") {
			t.Errorf("%v: exit %d %q", args, code, errOut.String())
		}
	}
}

type macDispatchAPI struct {
	mapAPI
	posts []string
}

func (api *macDispatchAPI) Post(path string, body []byte) ([]byte, error) {
	api.posts = append(api.posts, path)
	return []byte(`{"workflow_run_id":44}`), nil
}

func TestFeedbackKit106SelectDeferredMacLane(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	head := strings.Repeat("a", 40)
	api := &macDispatchAPI{mapAPI: mapAPI{
		"repos/o/r":                `{"default_branch":"main"}`,
		"repos/o/r/commits/ci%2Fx": head,
	}}
	for _, status := range []string{"queued", "waiting", "requested", "pending", "in_progress"} {
		api.mapAPI["repos/o/r/actions/runs?status="+status+"&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
	}
	result := lanes.Result{Repo: "o/r", Head: head, Lanes: []lanes.Lane{
		{File: "a.yml", Mac: true, Dispatch: true},
		{File: "b.yml", Mac: true, Dispatch: true},
		{File: "linux.yml", Dispatch: true},
	}}
	for _, name := range []string{"other.yml", "linux.yml"} {
		if _, err := dispatchLanes(api, result, "ci/x", name, lanes.MacPool{Fallback: 3}); err == nil || len(api.posts) != 0 {
			t.Fatalf("invalid selection %s: %v, %v", name, err, api.posts)
		}
	}
	schedule := guardSchedule{idleDelay: 2 * time.Minute, skip: 1}
	if schedule.due() {
		t.Fatal("idle guard should wait")
	}
	runs, err := dispatchLanes(api, result, "ci/x", "b.yml", lanes.MacPool{Fallback: 3})
	if err != nil || len(runs) != 1 || runs[0].ID != 44 || len(api.posts) != 1 || api.posts[0] != "repos/o/r/actions/workflows/b.yml/dispatches" {
		t.Fatalf("selected b.yml: %v, %v, %v", runs, api.posts, err)
	}
	if !schedule.due() || schedule.next(false) != time.Minute {
		t.Fatal("local Mac dispatch should wake the guard and reset idle backoff")
	}
}

func TestPRHub212CalleeRequiresAppToken(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	api := &poolAPI{ctx: context.Background(), clients: map[string]lanes.API{
		"org/callee": &ghLanesAPI{ctx: ctx, repo: "org/callee"},
	}}
	for _, path := range []string{
		"repos/org/callee/git/matching-refs/tags/v1",
		"repos/org/callee/contents/.github/workflows/test.yml?ref=refs%2Ftags%2Fv1",
	} {
		_, err := api.Get(path, "")
		if err == nil || !strings.Contains(err.Error(), "App token required") {
			t.Fatalf("expected the missing App token to stop %s before gh, got %v", path, err)
		}
	}
}

func TestPRHub212GuardReusesInstallationToken(t *testing.T) {
	const repo = "o/guard"
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Cleanup(func() { lanesTokens.Delete(repo) })
	// A second mint returns a different credential. No network or real
	// installation credentials are involved.
	helper := `#!/bin/sh
if [ -f "$0.minted" ]; then
	echo replacement
else
	: > "$0.minted"
	echo initial
fi
`
	if err := os.WriteFile(filepath.Join(dir, "jai-agents-token"), []byte(helper), 0700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	first := newGHLanesAPI(context.Background(), repo)
	saved, ok := lanesTokens.Load(repo)
	if !ok || first.tok == "" {
		t.Fatal("missing cached installation token")
	}
	token := saved.(cachedLanesToken)
	if token.until.Before(start.Add(50*time.Minute)) || token.until.After(time.Now().Add(50*time.Minute)) {
		t.Fatalf("cache window %s, want 50 minutes", token.until.Sub(start))
	}
	// Model a later poll without sleeping through the cache window.
	token.until = token.until.Add(-10 * time.Minute)
	lanesTokens.Store(repo, token)
	if newGHLanesAPI(context.Background(), repo).tok != first.tok {
		t.Fatal("token rotated within the cache window")
	}
	token.until = start
	lanesTokens.Store(repo, token)
	if next := newGHLanesAPI(context.Background(), repo); next.tok == "" || next.tok == first.tok {
		t.Fatal("expired token was not replaced")
	}
}
