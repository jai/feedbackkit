// Package issuestest has stand-ins for GitHub and the judge, for tests of issue tracking.
package issuestest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
)

// GitHub keeps issues and commits in memory and records every write.
type GitHub struct {
	mu      sync.Mutex
	Repos   map[string]bool // repo -> private
	Issues  map[string]*FakeIssue
	Commits map[string]issues.CommitInfo  // "repo@sha"
	Refs    map[string][]issues.CommitRef // "repo#n"
	Branch  map[string][]string           // repo: the default branch's commit SHAs, oldest first
	// BranchErr fails BranchCommits; BranchCalls counts its calls.
	BranchErr   error
	BranchCalls int
	BranchSince time.Time // the since of the last call
	// FailOpenedAt fails OpenedAt; OpenedAtCalls counts its calls.
	FailOpenedAt  error
	OpenedAtCalls int
	Writes        []string
	FailList      error
	// FailCreate fails the next Create once.
	FailCreate error
	// FailClose fails the next SetState to "closed" once.
	FailClose error
	// Files are the files on each repo's default branch, "repo:path" -> content; FailFile fails File.
	Files    map[string]string
	FailFile error
	// OffBranch names the commits ("repo@sha") that are not on their repo's default branch: every other commit is,
	// in the order it was added. FailOnBranch fails OnBranch.
	OffBranch    map[string]bool
	FailOnBranch error
	// TagSHAs are each repo's tags: repo -> tag -> the commit it names. FailTags fails Tags; FailBetween fails Between.
	TagSHAs     map[string]map[string]string
	FailTags    error
	FailBetween error
	// ActiveRuns names the refs ("repo:ref") whose release run is in progress; FailRuns fails Runs.
	ActiveRuns map[string]bool
	FailRuns   error
	// RefRuns are more Actions runs per ref ("repo:ref"). FailTouching fails Touching.
	RefRuns      map[string][]Run
	FailTouching error
	// Abouts are the repos' descriptions; FailAbout fails Repo; RepoCalls counts its calls.
	Abouts    map[string]string
	FailAbout error
	RepoCalls int
	// CommitCalls counts Commit reads; TouchingCalls counts Touching calls.
	CommitCalls   int
	TouchingCalls int
	added         []string // "repo@sha", in the order added
	nextIssue     map[string]int
}

// FakeIssue is one issue as the fake keeps it.
type FakeIssue struct {
	issues.Issue
	Title         string
	Body          string
	Labels        []string
	Comments      []issues.IssueComment
	cycleComments int
	CreatedAt     time.Time
	// OpenedAt is the last reopen, when there was one.
	OpenedAt time.Time
}

// NewGitHub makes an empty fake with these repos (true: private).
func NewGitHub(repos map[string]bool) *GitHub {
	return &GitHub{Repos: repos, Issues: map[string]*FakeIssue{}, Commits: map[string]issues.CommitInfo{}, Refs: map[string][]issues.CommitRef{}, Branch: map[string][]string{}, Files: map[string]string{}, OffBranch: map[string]bool{}, TagSHAs: map[string]map[string]string{}, ActiveRuns: map[string]bool{}, RefRuns: map[string][]Run{}, nextIssue: map[string]int{}}
}

func key(repo string, n int) string { return fmt.Sprintf("%s#%d", repo, n) }

// Add puts an earlier issue in the fake.
func (g *GitHub) Add(repo string, n int, title, state, reason string, labels ...string) *FakeIssue {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := &FakeIssue{Issue: issues.Issue{Number: n, URL: issues.IssueURL(repo, n), State: state, StateReason: reason}, Title: title, Labels: labels}
	g.Issues[key(repo, n)] = i
	if n >= g.nextIssue[repo] {
		g.nextIssue[repo] = n
	}
	return i
}

// AddCommit puts a commit in the fake and, when its message names an issue, the issue's reference to it.
func (g *GitHub) AddCommit(c issues.CommitInfo, refsIssue string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Commits[c.Repo+"@"+c.SHA] = c
	g.added = append(g.added, c.Repo+"@"+c.SHA)
	if refsIssue != "" {
		g.Refs[refsIssue] = append(g.Refs[refsIssue], issues.CommitRef{Repo: c.Repo, SHA: c.SHA})
	}
}

// AddBranchCommit puts a commit on the repo's default branch, with no timeline reference to any issue.
func (g *GitHub) AddBranchCommit(c issues.CommitInfo) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Commits[c.Repo+"@"+c.SHA] = c
	g.added = append(g.added, c.Repo+"@"+c.SHA)
	g.Branch[c.Repo] = append(g.Branch[c.Repo], c.SHA)
}

func (g *GitHub) BranchCommits(repo string, since time.Time) ([]issues.CommitInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.BranchCalls++
	g.BranchSince = since
	if g.BranchErr != nil && !errors.Is(g.BranchErr, issues.ErrBranchTruncated) {
		return nil, g.BranchErr
	}
	var out []issues.CommitInfo
	for i := len(g.Branch[repo]) - 1; i >= 0; i-- {
		c := g.Commits[repo+"@"+g.Branch[repo][i]]
		if at, err := time.Parse(time.RFC3339, c.Date); err == nil && !at.Before(since) {
			c.Files = nil // the list gives no files
			out = append(out, c)
		}
	}
	return out, g.BranchErr // ErrBranchTruncated comes with the list
}

// Issue returns an issue the fake keeps.
func (g *GitHub) Issue(repo string, n int) *FakeIssue {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Issues[key(repo, n)]
}

func (g *GitHub) write(format string, a ...any) {
	g.Writes = append(g.Writes, fmt.Sprintf(format, a...))
}

func (g *GitHub) Private(repo string) (bool, error) {
	p, ok := g.Repos[repo]
	if !ok {
		return false, errors.New("no such repo")
	}
	return p, nil
}

func (g *GitHub) Repo(repo string) (issues.RepoInfo, error) {
	g.mu.Lock()
	g.RepoCalls++
	g.mu.Unlock()
	if g.FailAbout != nil {
		return issues.RepoInfo{}, g.FailAbout
	}
	p, ok := g.Repos[repo]
	if !ok {
		return issues.RepoInfo{}, errors.New("no such repo")
	}
	return issues.RepoInfo{Private: p, Description: g.Abouts[repo]}, nil
}

func (g *GitHub) DefaultBranch(repo string) (string, error) { return "main", nil }

func (g *GitHub) Candidates(repo string, since time.Time) ([]issues.Candidate, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailList != nil {
		return nil, g.FailList
	}
	var out []issues.Candidate
	for k, i := range g.Issues {
		if strings.HasPrefix(k, repo+"#") {
			out = append(out, issues.Candidate{Number: i.Number, Title: i.Title, Body: i.Body, State: i.State, StateReason: i.StateReason, CreatedAt: i.CreatedAt})
		}
	}
	return out, nil
}

func (g *GitHub) CreatedSince(repo string, since time.Time) ([]issues.Candidate, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []issues.Candidate
	for k, i := range g.Issues {
		if strings.HasPrefix(k, repo+"#") && !i.PullRequest && !i.CreatedAt.Before(since) {
			out = append(out, issues.Candidate{Number: i.Number, Title: i.Title, Body: i.Body, State: i.State, StateReason: i.StateReason, CreatedAt: i.CreatedAt})
		}
	}
	return out, nil
}

func (g *GitHub) Create(repo, title, body string, labels []string) (issues.Issue, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailCreate != nil {
		err := g.FailCreate
		g.FailCreate = nil
		return issues.Issue{}, err
	}
	g.nextIssue[repo]++
	n := g.nextIssue[repo]
	i := &FakeIssue{Issue: issues.Issue{Number: n, URL: issues.IssueURL(repo, n), State: "open"}, Title: title, Body: body, Labels: append([]string(nil), labels...), CreatedAt: time.Now().UTC()}
	g.Issues[key(repo, n)] = i
	g.write("create %s#%d", repo, n)
	return i.Issue, nil
}

func (g *GitHub) Get(repo string, n int) (issues.Issue, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	i, ok := g.Issues[key(repo, n)]
	if !ok {
		return issues.Issue{}, errors.New("no such issue")
	}
	out := i.Issue
	out.Title, out.Labels = i.Title, append([]string(nil), i.Labels...)
	return out, nil
}

func (g *GitHub) SetState(repo string, n int, state, reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	i, ok := g.Issues[key(repo, n)]
	if !ok {
		return errors.New("no such issue")
	}
	if state == "closed" && g.FailClose != nil {
		err := g.FailClose
		g.FailClose = nil
		return err
	}
	if state == "open" && i.State != "open" {
		i.OpenedAt = time.Now().UTC()
		i.cycleComments = len(i.Comments)
	}
	i.State, i.StateReason = state, reason
	g.write("state %s#%d %s %s", repo, n, state, reason)
	return nil
}

func (g *GitHub) AddLabels(repo string, n int, labels []string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := g.Issues[key(repo, n)]
	for _, l := range labels {
		if !slices.Contains(i.Labels, l) {
			i.Labels = append(i.Labels, l)
		}
	}
	g.write("label %s#%d +%s", repo, n, strings.Join(labels, ","))
	return nil
}

func (g *GitHub) RemoveLabel(repo string, n int, label string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := g.Issues[key(repo, n)]
	kept := i.Labels[:0]
	for _, l := range i.Labels {
		if l != label {
			kept = append(kept, l)
		}
	}
	i.Labels = kept
	g.write("label %s#%d -%s", repo, n, label)
	return nil
}

func (g *GitHub) Comment(repo string, n int, body string) error {
	return g.AddComment(repo, n, issues.IssueComment{Body: body, Author: "jai-agents[bot]", CreatedAt: time.Now().UTC()})
}

func (g *GitHub) AddComment(repo string, n int, comment issues.IssueComment) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := g.Issues[key(repo, n)]
	i.Comments = append(i.Comments, comment)
	g.write("comment %s#%d", repo, n)
	return nil
}

func (g *GitHub) CycleComments(repo string, n int) ([]issues.IssueComment, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	i, ok := g.Issues[key(repo, n)]
	if !ok {
		return nil, errors.New("no such issue")
	}
	return slices.Clone(i.Comments[i.cycleComments:]), nil
}

func (g *GitHub) OpenedAt(repo string, n int) (time.Time, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.OpenedAtCalls++
	if g.FailOpenedAt != nil {
		return time.Time{}, g.FailOpenedAt
	}
	i, ok := g.Issues[key(repo, n)]
	if !ok {
		return time.Time{}, errors.New("no such issue")
	}
	if !i.OpenedAt.IsZero() {
		return i.OpenedAt, nil
	}
	return i.CreatedAt, nil
}

func (g *GitHub) Referencing(repo string, n int) ([]issues.CommitRef, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]issues.CommitRef(nil), g.Refs[key(repo, n)]...), nil
}

func (g *GitHub) Commit(repo, sha string) (issues.CommitInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.CommitCalls++
	c, ok := g.Commits[repo+"@"+sha]
	if !ok {
		return issues.CommitInfo{}, errors.New("no such commit")
	}
	return c, nil
}

func (g *GitHub) File(repo, path string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailFile != nil {
		return nil, g.FailFile
	}
	content, ok := g.Files[repo+":"+path]
	if !ok {
		return nil, fmt.Errorf("%s has no %s: %w", repo, path, fs.ErrNotExist)
	}
	return []byte(content), nil
}

func (g *GitHub) OnBranch(repo, branch, sha string) (bool, int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailOnBranch != nil {
		return false, 0, g.FailOnBranch
	}
	if tagged, ok := g.TagSHAs[repo][sha]; ok {
		sha = tagged
	}
	key := repo + "@" + sha
	if g.OffBranch[key] || branch != "main" {
		return false, 0, nil
	}
	i := slices.Index(g.added, key)
	if i < 0 {
		return false, 0, nil
	}
	after := 0
	for _, k := range g.added[i+1:] {
		if strings.HasPrefix(k, repo+"@") && !g.OffBranch[k] {
			after++
		}
	}
	return true, after, nil
}

func (g *GitHub) Tags(repo string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailTags != nil {
		return nil, g.FailTags
	}
	var out []string
	for t := range g.TagSHAs[repo] {
		out = append(out, t)
	}
	slices.Sort(out)
	return out, nil
}

// Between takes the default branch to be every commit added and not OffBranch, in the order added.
func (g *GitHub) Between(repo, base, head string) ([]issues.CommitInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailBetween != nil {
		return nil, g.FailBetween
	}
	if head != "main" {
		return nil, fmt.Errorf("no branch %s", head)
	}
	start := 0
	if base != "" {
		sha, ok := g.TagSHAs[repo][base]
		if !ok {
			return nil, fmt.Errorf("no tag %s", base)
		}
		i := slices.Index(g.added, repo+"@"+sha)
		if i < 0 {
			return nil, fmt.Errorf("tag %s names no commit", base)
		}
		start = i + 1
	}
	var out []issues.CommitInfo
	for i := len(g.added) - 1; i >= start; i-- {
		k := g.added[i]
		if !strings.HasPrefix(k, repo+"@") || g.OffBranch[k] {
			continue
		}
		c := g.Commits[k]
		c.Files = nil
		out = append(out, c)
	}
	return out, nil
}

func (g *GitHub) Touching(repo, branch, path string, within func(sha string) bool) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.TouchingCalls++
	if g.FailTouching != nil {
		return nil, g.FailTouching
	}
	var out []string
	for i := len(g.added) - 1; i >= 0; i-- {
		k := g.added[i]
		if !strings.HasPrefix(k, repo+"@") || g.OffBranch[k] {
			continue
		}
		c := g.Commits[k]
		if !slices.ContainsFunc(c.Files, func(f issues.File) bool { return f.Name == path || strings.HasPrefix(f.Name, path+"/") }) {
			continue
		}
		if !within(c.SHA) {
			break
		}
		out = append(out, c.SHA)
	}
	return out, nil
}

func (g *GitHub) Runs(repo, ref string) ([]issues.WorkflowRun, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.FailRuns != nil {
		return nil, g.FailRuns
	}
	var out []issues.WorkflowRun
	if g.ActiveRuns[repo+":"+ref] {
		out = append(out, issues.WorkflowRun{Status: "in_progress", Attempt: 1, UpdatedAt: time.Now()})
	}
	return append(out, g.RefRuns[repo+":"+ref]...), nil
}

// Run is one GitHub Actions run of a ref.
type Run = issues.WorkflowRun

// Judge answers each prompt with the first answer whose key the prompt contains.
type Judge struct {
	mu      sync.Mutex
	Answers []Answer
	Prompts []string
	// Images are the images given with each prompt, in the same order.
	Images [][]string
	// FailWithImages, when set, is the answer to any prompt given with images (a judge that refuses them).
	FailWithImages error
}

// Answer is one canned answer: when the prompt contains When, say Say (or fail with Err).
type Answer struct {
	When string
	Say  string
	Err  error
}

func (j *Judge) Ask(_ context.Context, prompt string, images ...string) (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Prompts = append(j.Prompts, prompt)
	j.Images = append(j.Images, images)
	if j.FailWithImages != nil && len(images) > 0 {
		return "", j.FailWithImages
	}
	for _, a := range j.Answers {
		if strings.Contains(prompt, a.When) {
			return a.Say, a.Err
		}
	}
	return "", errors.New("the judge has no answer for this prompt")
}

// Bug is a classify answer for a bug with these fields.
func Bug(title, symptom, area string) Answer {
	return Answer{When: "You sort in-app feedback", Say: fmt.Sprintf("```json\n{\"kind\":\"bug\",\"confidence\":0.9,\"reason\":\"broken\",\"fields\":{\"title\":%q,\"symptom\":%q,\"expected\":\"It works.\",\"area\":%q,\"platform\":\"iPhone\"}}\n```", title, symptom, area)}
}

// Request is a classify answer for a request.
func Request() Answer {
	return Answer{When: "You sort in-app feedback", Say: `{"kind":"request","confidence":0.8,"reason":"new feature","fields":{"title":"","symptom":"","expected":""}}`}
}

// MatchAnswer is a match answer.
func MatchAnswer(n int, confidence float64) Answer {
	return Answer{When: "same bug as one of the earlier issues", Say: fmt.Sprintf(`{"match":%d,"confidence":%.2f,"reason":"same symptom"}`, n, confidence)}
}
