package lanes

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// API is the GitHub REST API. Get returns the body of a GET (accept "" means JSON); Post sends a JSON body.
type API interface {
	Get(path, accept string) ([]byte, error)
	Post(path string, body []byte) ([]byte, error)
}

// Result is what a merge of Head into the default branch starts.
type Result struct {
	Repo          string `json:"repo"`
	DefaultBranch string `json:"default_branch"`
	Base          string `json:"base"`
	Head          string `json:"head"`
	MergeBase     string `json:"merge_base"`
	Files         int    `json:"changed_files"`
	Lanes         []Lane `json:"lanes"`
}

type commit struct {
	SHA     string                 `json:"sha"`
	Tree    struct{ SHA string }   `json:"tree"`
	Parents []struct{ SHA string } `json:"parents"`
}

type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

var (
	refSuffix = regexp.MustCompile(`(\^[0-9]*|~[0-9]*)$`)
	fullSHA   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	workflow  = regexp.MustCompile(`^\.github/workflows/[^/]+\.ya?ml$`)
)

func getJSON(api API, path string, out any) error {
	return readJSON(api.Get, path, out)
}

func readJSON(get func(string, string) ([]byte, error), path string, out any) error {
	raw, err := get(path, "")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}

// ResolveRef turns a branch, tag or SHA, with optional ^, ^N and ~N suffixes, into a full commit SHA.
func ResolveRef(api API, repo, ref string) (string, error) {
	var steps []string
	rest := ref
	for {
		m := refSuffix.FindStringSubmatchIndex(rest)
		if m == nil {
			break
		}
		steps = append([]string{rest[m[2]:m[3]]}, steps...)
		rest = rest[:m[0]]
	}
	if rest == "" {
		return "", fmt.Errorf("can't read the ref %q", ref)
	}
	sha := rest
	if !fullSHA.MatchString(rest) {
		raw, err := api.Get("repos/"+repo+"/commits/"+url.PathEscape(rest), "application/vnd.github.sha")
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", rest, err)
		}
		sha = strings.TrimSpace(string(raw))
		if !fullSHA.MatchString(sha) {
			return "", fmt.Errorf("resolve %s: got %q", rest, clip(sha, 80))
		}
	}
	for _, step := range steps {
		n := 1
		if len(step) > 1 {
			v, err := strconv.Atoi(step[1:])
			if err != nil {
				return "", fmt.Errorf("can't read the ref %q", ref)
			}
			n = v
		}
		walk := 1 // ~N walks N first parents; ^N takes the Nth parent once.
		parent := n
		if step[0] == '~' {
			walk, parent = n, 1
		}
		for range walk {
			var c commit
			if err := getJSON(api, "repos/"+repo+"/git/commits/"+sha, &c); err != nil {
				return "", err
			}
			if parent == 0 {
				break
			}
			if parent > len(c.Parents) {
				return "", fmt.Errorf("%s: %s has no parent %d", ref, sha[:12], parent)
			}
			sha = c.Parents[parent-1].SHA
		}
	}
	return sha, nil
}

func tree(api API, repo, sha string) (map[string]treeEntry, error) {
	var t struct {
		Tree      []treeEntry `json:"tree"`
		Truncated bool        `json:"truncated"`
	}
	if err := getJSON(api, "repos/"+repo+"/git/trees/"+sha+"?recursive=1", &t); err != nil {
		return nil, err
	}
	if t.Truncated {
		return nil, fmt.Errorf("the tree %s of %s is too large for one read", sha[:12], repo)
	}
	out := make(map[string]treeEntry, len(t.Tree))
	for _, e := range t.Tree {
		if e.Type != "tree" {
			out[e.Path] = e
		}
	}
	return out, nil
}

func commitTree(api API, repo, sha string) (string, error) {
	var c commit
	if err := getJSON(api, "repos/"+repo+"/git/commits/"+sha, &c); err != nil {
		return "", err
	}
	return c.Tree.SHA, nil
}

// changed is `git diff --name-only --no-renames from to`: every path whose blob, mode or presence differs.
func changed(from, to map[string]treeEntry) []string {
	var files []string
	for path, a := range from {
		if b, ok := to[path]; !ok || a.SHA != b.SHA || a.Mode != b.Mode {
			files = append(files, path)
		}
	}
	for path := range to {
		if _, ok := from[path]; !ok {
			files = append(files, path)
		}
	}
	return files
}

func workflows(api API, repo string, t map[string]treeEntry, cache map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for path, e := range t {
		if !workflow.MatchString(path) || e.Type != "blob" {
			continue
		}
		text, ok := cache[e.SHA]
		if !ok {
			var blob struct {
				Content  string `json:"content"`
				Encoding string `json:"encoding"`
			}
			if err := getJSON(api, "repos/"+repo+"/git/blobs/"+e.SHA, &blob); err != nil {
				return nil, err
			}
			if blob.Encoding != "base64" {
				return nil, fmt.Errorf("%s: blob encoding %q", path, blob.Encoding)
			}
			raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(blob.Content, "\n", ""))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			text = string(raw)
			cache[e.SHA] = text
		}
		out[strings.TrimPrefix(path, ".github/workflows/")] = text
	}
	return out, nil
}

// Read lists the lanes a merge of head into repo's default branch starts. The diff is base...head (from their merge
// base, what a squash merge brings); the workflows are base's and head's together.
func Read(api API, repo, base, head string) (Result, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := getJSON(api, "repos/"+repo, &r); err != nil {
		return Result{}, err
	}
	if r.DefaultBranch == "" {
		return Result{}, fmt.Errorf("%s has no default branch", repo)
	}
	baseSHA, err := ResolveRef(api, repo, base)
	if err != nil {
		return Result{}, err
	}
	headSHA, err := ResolveRef(api, repo, head)
	if err != nil {
		return Result{}, err
	}
	var cmp struct {
		MergeBase commit `json:"merge_base_commit"`
	}
	if err := getJSON(api, "repos/"+repo+"/compare/"+baseSHA+"..."+headSHA+"?per_page=1", &cmp); err != nil {
		return Result{}, err
	}
	if !fullSHA.MatchString(cmp.MergeBase.SHA) {
		return Result{}, fmt.Errorf("%s...%s has no merge base", base, head)
	}
	trees := map[string]map[string]treeEntry{}
	treeAt := func(sha string) (map[string]treeEntry, error) {
		if t, ok := trees[sha]; ok {
			return t, nil
		}
		ts, err := commitTree(api, repo, sha)
		if err != nil {
			return nil, err
		}
		t, err := tree(api, repo, ts)
		if err != nil {
			return nil, err
		}
		trees[sha] = t
		return t, nil
	}
	mbTree, err := treeAt(cmp.MergeBase.SHA)
	if err != nil {
		return Result{}, err
	}
	headTree, err := treeAt(headSHA)
	if err != nil {
		return Result{}, err
	}
	baseTree, err := treeAt(baseSHA)
	if err != nil {
		return Result{}, err
	}
	files := changed(mbTree, headTree)
	cache := map[string]string{}
	baseFlows, err := workflows(api, repo, baseTree, cache)
	if err != nil {
		return Result{}, err
	}
	headFlows, err := workflows(api, repo, headTree, cache)
	if err != nil {
		return Result{}, err
	}
	found, err := union(api, baseFlows, headFlows, files, r.DefaultBranch)
	if err != nil {
		return Result{}, err
	}
	if found == nil {
		found = []Lane{}
	}
	return Result{Repo: repo, DefaultBranch: r.DefaultBranch, Base: baseSHA, Head: headSHA,
		MergeBase: cmp.MergeBase.SHA, Files: len(files), Lanes: found}, nil
}

// Run records a dispatch or a Mac lane deferred until the slot is free.
type Run struct {
	File    string `json:"file"`
	ID      int64  `json:"run_id"`
	Waiting bool   `json:"waiting_for_mac,omitempty"`
	Reason  string `json:"reason,omitempty"`
	URL     string `json:"url,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Workflow files whose names say they have side effects are never dispatched from here, even when a push to the default
// branch starts them. pr-lanes.mjs dispatches only test-* and lint-*; this command runs any other push lane too
// (FeedbackKit's rex-runner.yml), since a merge runs it anyway, and refuses the side-effect names instead. The word is
// matched anywhere, so generate-release-candidate.yml stays refused, but a test-* or lint-* lane is a check whatever
// part it checks: lint-release-clock.yml is dispatched.
var (
	neverDispatch = regexp.MustCompile(`(?i)(release|deploy|publish|notify|upload|sync|cleanup|automerge|renovate)`)
	checkLane     = regexp.MustCompile(`^(test|lint)-`)
)

// Refused lists the lanes --dispatch can't start: no workflow_dispatch at head, only in base, or release-shaped.
func Refused(found []Lane) []string {
	var out []string
	for _, l := range found {
		switch {
		case l.BaseOnly:
			out = append(out, l.File+" (only in base)")
		case !l.Dispatch:
			out = append(out, l.File+" (no workflow_dispatch)")
		case neverDispatch.MatchString(l.File) && !checkLane.MatchString(l.File):
			out = append(out, l.File+" (release or deploy workflow)")
		}
	}
	return out
}

// Dispatch starts all non-Mac lanes and the Mac lanes that fit on ref, or none when a workflow is undispatchable or
// ref has moved, and returns each run's id. A lane that fails to start doesn't stop the others; the error names it.
// poll waits between run lookups when GitHub doesn't return the run id with the dispatch.
func Dispatch(api API, repo, ref, head string, found []Lane, pool MacPool, now func() time.Time, poll func()) ([]Run, error) {
	if refused := Refused(found); len(refused) > 0 {
		return nil, fmt.Errorf("not dispatchable, so nothing was started: %s", strings.Join(refused, ", "))
	}
	at, err := ResolveRef(api, repo, ref)
	if err != nil {
		return nil, fmt.Errorf("nothing was started: %w", err)
	}
	if at != head {
		return nil, fmt.Errorf("nothing was started: %s is at %s, not the head %s", ref, at[:12], head[:12])
	}
	waiting, budgetErr := planMacDispatch(api, repo, ref, found, pool)
	var runs []Run
	if budgetErr != nil {
		for _, lane := range found {
			if run, ok := waiting[lane.File]; ok {
				runs = append(runs, run)
			}
		}
		return runs, budgetErr
	}
	var failed []string
	for _, l := range found {
		if blocked, ok := waiting[l.File]; ok {
			runs = append(runs, blocked)
			if blocked.Error != "" {
				failed = append(failed, l.File+": "+blocked.Error)
			}
			continue
		}
		run, err := dispatchOne(api, repo, ref, head, l.File, now(), poll)
		if err != nil {
			run = Run{File: l.File, ID: run.ID, URL: run.URL, Error: err.Error()}
			failed = append(failed, fmt.Sprintf("%s: %v", l.File, err))
		}
		runs = append(runs, run)
	}
	if len(failed) > 0 {
		return runs, fmt.Errorf("dispatch on %s: %s", ref, strings.Join(failed, "; "))
	}
	return runs, nil
}

func dispatchOne(api API, repo, ref, head, file string, started time.Time, poll func()) (Run, error) {
	path := "repos/" + repo + "/actions/workflows/" + url.PathEscape(file) + "/dispatches"
	body, _ := json.Marshal(map[string]any{"ref": ref, "return_run_details": true})
	raw, err := api.Post(path, body)
	if err != nil && strings.Contains(err.Error(), "return_run_details") {
		body, _ = json.Marshal(map[string]any{"ref": ref})
		raw, err = api.Post(path, body)
	}
	if err != nil {
		return Run{}, err
	}
	var details struct {
		ID      int64  `json:"workflow_run_id"`
		HTMLURL string `json:"html_url"`
	}
	if len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &details) == nil && details.ID > 0 {
		return Run{File: file, ID: details.ID, URL: details.HTMLURL}, nil
	}
	// No run id came back: find the dispatch run on ref created since the dispatch.
	list := "repos/" + repo + "/actions/workflows/" + url.PathEscape(file) + "/runs?event=workflow_dispatch&per_page=10&branch=" +
		url.QueryEscape(ref)
	for range 20 {
		poll()
		var runs struct {
			Runs []struct {
				ID        int64     `json:"id"`
				HeadSHA   string    `json:"head_sha"`
				HTMLURL   string    `json:"html_url"`
				CreatedAt time.Time `json:"created_at"`
			} `json:"workflow_runs"`
		}
		if err := getJSON(api, list, &runs); err != nil {
			return Run{}, err
		}
		for _, r := range runs.Runs {
			if r.HeadSHA == head && !r.CreatedAt.Before(started.Add(-10*time.Second)) {
				return Run{File: file, ID: r.ID, URL: r.HTMLURL}, nil
			}
		}
	}
	return Run{}, errors.New("dispatched, but its run id didn't appear")
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
