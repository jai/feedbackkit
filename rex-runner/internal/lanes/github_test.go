package lanes

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// fakeGitHub serves a repo's commits, trees and blobs from in-memory snapshots.
type fakeGitHub struct {
	repo     string
	branch   string
	refs     map[string]string // short ref -> full SHA
	commits  map[string]fakeCommit
	blobs    map[string]string
	gets     []string
	posts    []string
	postResp func(path string, body []byte) ([]byte, error)
	runs     map[string]string // GET path -> body
}

type fakeCommit struct {
	parents []string
	files   map[string]string
}

func hash(s string) string { h := sha1.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

func newFake(branch string) *fakeGitHub {
	return &fakeGitHub{repo: "o/r", branch: branch, refs: map[string]string{}, commits: map[string]fakeCommit{},
		blobs: map[string]string{}, runs: map[string]string{}}
}

// commit adds a commit with these files and returns its SHA.
func (f *fakeGitHub) commit(name string, files map[string]string, parents ...string) string {
	sha := hash("commit:" + name)
	f.commits[sha] = fakeCommit{parents: parents, files: files}
	f.refs[name] = sha
	for _, text := range files {
		f.blobs[hash("blob:"+text)] = text
	}
	return sha
}

func (f *fakeGitHub) ancestors(sha string) map[string]bool {
	seen := map[string]bool{}
	for queue := []string{sha}; len(queue) > 0; queue = queue[1:] {
		if !seen[queue[0]] {
			seen[queue[0]] = true
			queue = append(queue, f.commits[queue[0]].parents...)
		}
	}
	return seen
}

func (f *fakeGitHub) Get(path, accept string) ([]byte, error) {
	f.gets = append(f.gets, path)
	pre := "repos/" + f.repo
	switch {
	case path == pre:
		return json.Marshal(map[string]string{"default_branch": f.branch})
	case strings.HasPrefix(path, pre+"/commits/"):
		ref, _ := url.PathUnescape(strings.TrimPrefix(path, pre+"/commits/"))
		if accept != "application/vnd.github.sha" {
			return nil, errors.New("want the sha media type")
		}
		if sha, ok := f.refs[ref]; ok {
			return []byte(sha), nil
		}
		return nil, fmt.Errorf("404 %s", ref)
	case strings.HasPrefix(path, pre+"/git/commits/"):
		sha := strings.TrimPrefix(path, pre+"/git/commits/")
		c, ok := f.commits[sha]
		if !ok {
			return nil, fmt.Errorf("404 commit %s", sha)
		}
		parents := []map[string]string{}
		for _, p := range c.parents {
			parents = append(parents, map[string]string{"sha": p})
		}
		return json.Marshal(map[string]any{"sha": sha, "tree": map[string]string{"sha": "tree" + sha}, "parents": parents})
	case strings.HasPrefix(path, pre+"/git/trees/tree"):
		sha := strings.TrimSuffix(strings.TrimPrefix(path, pre+"/git/trees/tree"), "?recursive=1")
		var entries []map[string]string
		dirs := map[string]bool{}
		for name, text := range f.commits[sha].files {
			entries = append(entries, map[string]string{"path": name, "mode": "100644", "type": "blob", "sha": hash("blob:" + text)})
			for d := name; strings.Contains(d, "/"); {
				d = d[:strings.LastIndex(d, "/")]
				dirs[d] = true
			}
		}
		for d := range dirs {
			entries = append(entries, map[string]string{"path": d, "mode": "040000", "type": "tree", "sha": hash("dir:" + d)})
		}
		return json.Marshal(map[string]any{"tree": entries, "truncated": false})
	case strings.HasPrefix(path, pre+"/git/blobs/"):
		text := f.blobs[strings.TrimPrefix(path, pre+"/git/blobs/")]
		return json.Marshal(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(text)), "encoding": "base64"})
	case strings.HasPrefix(path, pre+"/compare/"):
		spec := strings.TrimSuffix(strings.TrimPrefix(path, pre+"/compare/"), "?per_page=1")
		base, head, _ := strings.Cut(spec, "...")
		inBase := f.ancestors(base)
		for queue := []string{head}; len(queue) > 0; queue = queue[1:] {
			if inBase[queue[0]] {
				return json.Marshal(map[string]any{"merge_base_commit": map[string]string{"sha": queue[0]}})
			}
			queue = append(queue, f.commits[queue[0]].parents...)
		}
		return nil, errors.New("no merge base")
	}
	if body, ok := f.runs[path]; ok {
		return []byte(body), nil
	}
	return nil, fmt.Errorf("unexpected GET %s", path)
}

func (f *fakeGitHub) Post(path string, body []byte) ([]byte, error) {
	f.posts = append(f.posts, path+" "+string(body))
	if f.postResp != nil {
		return f.postResp(path, body)
	}
	return nil, nil
}

const (
	kitLane  = "on:\n  push:\n    branches: [main]\n    paths: [\"Sources/**\", \".github/**\"]\n  workflow_dispatch:\n"
	flowLint = "on:\n  push:\n    branches: [main]\n    paths: [.github/workflows/**]\n"
)

func TestReadDiffsFromTheMergeBaseWithRenamesAsDeleteAndAdd(t *testing.T) {
	f := newFake("main")
	root := f.commit("root", map[string]string{
		".github/workflows/lint-kit.yml":       kitLane,
		".github/workflows/lint-workflows.yml": flowLint,
		".github/workflows/test-old.yml":       "on:\n  push:\n    branches: [main]\n    paths: [\"old/**\"]\n  workflow_dispatch:\n",
		"old/a.txt":                            "a",
		"docs/x.md":                            "x",
	})
	// main moves on with a Sources change the branch doesn't have: base...head must not count it.
	mainSHA := f.commit("main", map[string]string{
		".github/workflows/lint-kit.yml":       kitLane,
		".github/workflows/lint-workflows.yml": flowLint,
		".github/workflows/test-old.yml":       "on:\n  push:\n    branches: [main]\n    paths: [\"old/**\"]\n  workflow_dispatch:\n",
		"old/a.txt":                            "a",
		"docs/x.md":                            "x",
		"Sources/main-only.swift":              "m",
	}, root)
	// The branch renames old/a.txt to new/a.txt and deletes test-old.yml: the old path still starts test-old.
	head := f.commit("head", map[string]string{
		".github/workflows/lint-kit.yml":       kitLane,
		".github/workflows/lint-workflows.yml": flowLint + "  workflow_dispatch:\n",
		"new/a.txt":                            "a",
		"docs/x.md":                            "x",
	}, root)
	got, err := Read(f, "o/r", "main", "head")
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Repo: "o/r", DefaultBranch: "main", Base: mainSHA, Head: head, MergeBase: root, Files: 4, Lanes: []Lane{
		{File: "lint-kit.yml", Dispatch: true}, {File: "lint-workflows.yml", Dispatch: true},
		{File: "test-old.yml", BaseOnly: true},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	// A docs-only diff starts nothing.
	docs := f.commit("docs", map[string]string{
		".github/workflows/lint-kit.yml": kitLane, ".github/workflows/lint-workflows.yml": flowLint,
		".github/workflows/test-old.yml": "on:\n  push:\n    branches: [main]\n    paths: [\"old/**\"]\n  workflow_dispatch:\n",
		"old/a.txt":                      "a", "docs/x.md": "y",
	}, root)
	got, err = Read(f, "o/r", "root", docs)
	if err != nil || len(got.Lanes) != 0 || got.Files != 1 {
		t.Fatalf("docs-only: %+v %v", got, err)
	}
}

func TestResolveRefParents(t *testing.T) {
	f := newFake("main")
	a := f.commit("a", map[string]string{"x": "1"})
	b := f.commit("b", map[string]string{"x": "2"}, a)
	c := f.commit("c", map[string]string{"x": "3"})
	m := f.commit("m", map[string]string{"x": "4"}, b, c)
	for ref, want := range map[string]string{"m": m, "m^": b, "m^1": b, "m^2": c, "m~2": a, "m^^": a, "m~1^": a, "m^0": m, m: m, m + "^2": c} {
		got, err := ResolveRef(f, "o/r", ref)
		if err != nil || got != want {
			t.Errorf("%s = %s, %v; want %s", ref, got, err, want)
		}
	}
	if _, err := ResolveRef(f, "o/r", "a^"); err == nil {
		t.Error("a root has no parent")
	}
	if _, err := ResolveRef(f, "o/r", "^"); err == nil {
		t.Error("a bare ^ is not a ref")
	}
}

// A test-* or lint-* lane is a check even when the part it checks has a side-effect word in its name; any other
// workflow with one stays refused. The names are the workflows of two real repos, the ones the issue reported and a
// few near misses.
func TestRefusedLetsCheckLanesThroughAndKeepsSideEffectWorkflows(t *testing.T) {
	ok := []string{"lint-release-clock.yml", "test-unit-release-clock.yml", "test-integration-deploy.yml",
		"lint-kit.yml", "lint-workflows.yml", "test-unit-kit.yml", "test-ui-mac.yml", "rex-runner.yml", "resolve-packages.yml"}
	refused := []string{"release.yml", "deploy-worker.yml", "deploy-kit.yml", "deploy-sample.yml",
		"notify-update-available.yml", "publish-sdk.yml", "publish-docs.yml", "generate-release-candidate.yml",
		"automerge-renovate.yml", "testflight-release.yml", "linter-sync.yml", "Release.yml"}
	for _, f := range ok {
		if r := Refused([]Lane{{File: f, Dispatch: true}}); len(r) != 0 {
			t.Errorf("%s refused: %v", f, r)
		}
	}
	for _, f := range refused {
		if r := Refused([]Lane{{File: f, Dispatch: true}}); len(r) != 1 || !strings.Contains(r[0], "release or deploy") {
			t.Errorf("%s not refused: %v", f, r)
		}
	}
	g := newFake("main")
	h := g.commit("ci/x", map[string]string{"x": "1"})
	runs, err := Dispatch(g, "o/r", "ci/x", h, []Lane{{File: "lint-release-clock.yml", Dispatch: true},
		{File: "test-unit-release-clock.yml", Dispatch: true}}, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {})
	if len(g.posts) != 2 || len(runs) != 2 {
		t.Fatalf("release-clock lanes: runs %+v, err %v, posts %v", runs, err, g.posts)
	}
}

func TestDispatchStartsEveryLaneOrNoneAndReturnsRunIDs(t *testing.T) {
	f := newFake("main")
	f.postResp = func(path string, body []byte) ([]byte, error) {
		if strings.Contains(path, "test-b.yml") {
			return []byte(`{"workflow_run_id": 42, "html_url": "https://github.com/o/r/actions/runs/42"}`), nil
		}
		return nil, nil // 204: no run details
	}
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	head := f.commit("ci/x", map[string]string{"x": "1"})
	// Run 8 is newer but at another commit; 6 is at head but older than the dispatch.
	f.runs["repos/o/r/actions/workflows/lint-a.yml/runs?event=workflow_dispatch&per_page=10&branch=ci%2Fx"] =
		`{"workflow_runs": [{"id": 8, "head_sha": "other", "html_url": "u8", "created_at": "2026-12-15T01:00:03Z"},
		{"id": 7, "head_sha": "` + head + `", "html_url": "u7", "created_at": "2026-12-15T01:00:02Z"},
		{"id": 6, "head_sha": "` + head + `", "html_url": "u6", "created_at": "2026-12-14T00:00:00Z"}]}`
	polls := 0
	runs, err := Dispatch(f, "o/r", "ci/x", head, []Lane{{File: "lint-a.yml", Dispatch: true}, {File: "test-b.yml", Dispatch: true}},
		MacPool{Fallback: DefaultMacPoolSize}, func() time.Time { return now }, func() { polls++ })
	if err != nil {
		t.Fatal(err)
	}
	want := []Run{{File: "lint-a.yml", ID: 7, URL: "u7"}, {File: "test-b.yml", ID: 42, URL: "https://github.com/o/r/actions/runs/42"}}
	if !reflect.DeepEqual(runs, want) || polls != 1 {
		t.Fatalf("runs = %+v (polls %d)", runs, polls)
	}
	if !strings.Contains(f.posts[0], `"ref":"ci/x"`) || !strings.HasPrefix(f.posts[0], "repos/o/r/actions/workflows/lint-a.yml/dispatches") {
		t.Fatalf("post = %s", f.posts[0])
	}

	for _, refused := range [][]Lane{
		{{File: "test-a.yml", Dispatch: true}, {File: "test-b.yml"}},
		{{File: "test-a.yml", Dispatch: true}, {File: "test-gone.yml", BaseOnly: true}},
		{{File: "release.yml", Dispatch: true}},
		{{File: "deploy-worker.yml", Dispatch: true}},
		{{File: "notify-update-available.yml", Dispatch: true}},
		{{File: "lint-release-clock.yml", Dispatch: true}, {File: "publish-sdk.yml", Dispatch: true}},
	} {
		g := newFake("main")
		h := g.commit("ci/x", map[string]string{"x": "1"})
		if _, err := Dispatch(g, "o/r", "ci/x", h, refused, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {}); err == nil || len(g.posts) != 0 {
			t.Errorf("%+v: err %v, posts %v", refused, err, g.posts)
		}
	}
	// A branch that isn't at head starts nothing.
	g := newFake("main")
	g.commit("ci/x", map[string]string{"x": "1"})
	if _, err := Dispatch(g, "o/r", "ci/x", hash("elsewhere"), []Lane{{File: "test-a.yml", Dispatch: true}}, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {}); err == nil ||
		!strings.Contains(err.Error(), "not the head") || len(g.posts) != 0 {
		t.Errorf("moved ref: %v %v", err, g.posts)
	}
}

func TestDispatchStartsTheRestWhenOneLaneFails(t *testing.T) {
	f := newFake("main")
	head := f.commit("b", map[string]string{"x": "1"})
	f.postResp = func(path string, body []byte) ([]byte, error) {
		switch {
		case strings.Contains(path, "test-a.yml"):
			return nil, errors.New("HTTP 422: Required input 'tag' not provided")
		case strings.Contains(path, "test-b.yml"):
			return nil, nil // started, but its run never shows up
		}
		return []byte(`{"workflow_run_id": 3, "html_url": "u3"}`), nil
	}
	f.runs["repos/o/r/actions/workflows/test-b.yml/runs?event=workflow_dispatch&per_page=10&branch=b"] = `{"workflow_runs": []}`
	runs, err := Dispatch(f, "o/r", "b", head, []Lane{{File: "test-a.yml", Dispatch: true}, {File: "test-b.yml", Dispatch: true},
		{File: "test-c.yml", Dispatch: true}}, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {})
	if err == nil || !strings.Contains(err.Error(), "test-a.yml: HTTP 422") || !strings.Contains(err.Error(), "test-b.yml: dispatched, but") {
		t.Fatalf("err = %v", err)
	}
	if len(runs) != 3 || runs[0].Error == "" || runs[1].Error == "" || runs[2] != (Run{File: "test-c.yml", ID: 3, URL: "u3"}) {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestDispatchRetriesWithoutRunDetailsWhenGitHubRefusesTheKey(t *testing.T) {
	f := newFake("main")
	f.postResp = func(path string, body []byte) ([]byte, error) {
		if strings.Contains(string(body), "return_run_details") {
			return nil, errors.New(`HTTP 422: "return_run_details" is not a permitted key`)
		}
		return nil, nil
	}
	head := f.commit("b", map[string]string{"x": "1"})
	f.runs["repos/o/r/actions/workflows/test-a.yml/runs?event=workflow_dispatch&per_page=10&branch=b"] =
		`{"workflow_runs": [{"id": 9, "head_sha": "` + head + `", "html_url": "u9", "created_at": "2030-01-01T00:00:00Z"}]}`
	runs, err := Dispatch(f, "o/r", "b", head, []Lane{{File: "test-a.yml", Dispatch: true}}, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {})
	if err != nil || len(runs) != 1 || runs[0].ID != 9 || len(f.posts) != 2 {
		t.Fatalf("runs %+v err %v posts %v", runs, err, f.posts)
	}
}

func TestChangedCountsModeAndSubmoduleChangesAndRefusesATruncatedTree(t *testing.T) {
	from := map[string]treeEntry{"a.sh": {SHA: "1", Mode: "100644"}, "sub": {SHA: "s1", Mode: "160000", Type: "commit"},
		"same": {SHA: "x", Mode: "100644"}}
	to := map[string]treeEntry{"a.sh": {SHA: "1", Mode: "100755"}, "sub": {SHA: "s2", Mode: "160000", Type: "commit"},
		"same": {SHA: "x", Mode: "100644"}}
	got := changed(from, to)
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"a.sh", "sub"}) {
		t.Fatalf("changed = %v", got)
	}
	if _, err := tree(truncatedAPI{}, "o/r", strings.Repeat("a", 40)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("truncated: %v", err)
	}
}

type truncatedAPI struct{}

func (truncatedAPI) Get(string, string) ([]byte, error) {
	return []byte(`{"tree": [], "truncated": true}`), nil
}
func (truncatedAPI) Post(string, []byte) ([]byte, error) { return nil, nil }
