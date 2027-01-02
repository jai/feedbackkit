package issues

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// GitHub is what issue tracking needs from GitHub.
type GitHub interface {
	// Private says whether repo is private. Triage treats an error as public.
	Private(repo string) (bool, error)
	// Repo reads the repo once: whether it is private, and its description (what its app is, for the judge).
	Repo(repo string) (RepoInfo, error)
	DefaultBranch(repo string) (string, error)
	// Candidates are the repo's issues labeled feedback or bug, open and closed, updated since then, newest first.
	Candidates(repo string, since time.Time) ([]Candidate, error)
	Create(repo, title, body string, labels []string) (Issue, error)
	Get(repo string, number int) (Issue, error)
	// SetState opens or closes an issue; reason is GitHub's state_reason (completed, not_planned, reopened) or empty.
	SetState(repo string, number int, state, reason string) error
	AddLabels(repo string, number int, labels []string) error
	RemoveLabel(repo string, number int, label string) error
	Comment(repo string, number int, body string) error
	// CycleComments returns comments from the current issue cycle, after the last reopen.
	CycleComments(repo string, number int) ([]IssueComment, error)
	// CreatedSince lists every issue created at or after since, newest first. A list too long to read whole is an
	// error, never a partial list.
	CreatedSince(repo string, since time.Time) ([]Candidate, error)
	// OpenedAt is when the issue's current open spell began: its last reopen, else its creation.
	OpenedAt(repo string, number int) (time.Time, error)
	// Referencing lists the commits GitHub saw referencing the issue, in any repo. A timeline too long to read whole
	// is an error, never a partial list.
	Referencing(repo string, number int) ([]CommitRef, error)
	// BranchCommits lists the commits on the repo's default branch since then, newest first, with their messages
	// but not their files. A list too long to read whole comes back as its newest 3,000 with ErrBranchTruncated:
	// enough for the done gate, never for a close.
	BranchCommits(repo string, since time.Time) ([]CommitInfo, error)
	Commit(repo, sha string) (CommitInfo, error)
	// File reads the file at path on the repo's default branch. A file that is not there is an error that wraps
	// fs.ErrNotExist.
	File(repo, path string) ([]byte, error)
	// OnBranch says whether the commit is on the branch and, if so, how many of the branch's commits came after it.
	OnBranch(repo, branch, sha string) (on bool, after int, err error)
	// Tags lists the names of every tag in the repo.
	Tags(repo string) ([]string, error)
	// Between lists the commits on head that base does not have, newest first, with their messages and parents but
	// not their files; with no base, every commit on head. A list too long to read whole is an error.
	Between(repo, base, head string) ([]CommitInfo, error)
	// Touching lists the SHAs of the branch's commits that change the file or folder at path, newest first, up to the
	// first that within rejects. GitHub lists them in date order, so a merged-in commit older than one outside the
	// range can be missed: that only ever makes the release-clock check refuse. A list too long to read whole is an
	// error that wraps ErrTouchingTruncated.
	Touching(repo, branch, path string, within func(sha string) bool) ([]string, error)
	// Runs lists the latest GitHub Actions runs for the branch or tag.
	Runs(repo, ref string) ([]WorkflowRun, error)
}

// WorkflowRun is one GitHub Actions run: its status (queued, in_progress, completed, ...), its conclusion once
// completed, its attempt and when it last changed.
type WorkflowRun struct {
	Status, Conclusion string
	Attempt            int
	UpdatedAt          time.Time
}

// RetryWindow is how long after a first attempt fails the release clock's watchdog (every 20 minutes) still re-runs
// it.
const RetryWindow = 30 * time.Minute

// MayRelease says whether a candidate's release run can still release it: it is queued or in progress, or its first
// attempt failed, failed to start, was cancelled or timed out within RetryWindow, so the watchdog re-runs it.
func (r WorkflowRun) MayRelease(now time.Time) bool {
	if r.Status != "completed" {
		return true
	}
	switch r.Conclusion {
	case "failure", "cancelled", "timed_out", "startup_failure":
		return r.Attempt == 1 && now.Sub(r.UpdatedAt) < RetryWindow
	}
	return false
}

// ErrTouchingTruncated says Touching found more commits than it reads.
var ErrTouchingTruncated = errors.New("more commits change it than the check reads")

// Issue is one GitHub issue.
type Issue struct {
	Number      int
	URL         string
	State       string
	StateReason string
	Title       string
	Labels      []string
	// PullRequest says the number is a pull request, which GitHub's issues API also serves.
	PullRequest bool
}

// IssueComment is a comment from an issue timeline.
type IssueComment struct {
	Body      string
	Author    string
	CreatedAt time.Time
}

// CommitRef names a commit.
type CommitRef struct {
	Repo string
	SHA  string
}

// CommitInfo is a commit with its message and files.
type CommitInfo struct {
	Repo    string
	SHA     string
	Message string
	Date    string
	Files   []File
	// Parents are the commit's parents, when it was read whole (Commit): a merge has two or more.
	Parents []string
}

// File is one file a commit changed, with its diff.
type File struct {
	Name  string
	Patch string
}

// GHCallTimeout bounds one `gh api` call, its token included.
const GHCallTimeout = 20 * time.Second

// GH is GitHub through `gh api`. Do runs one call; GHDo is the real one.
type GH struct {
	Do func(repo, method, path string, body []byte) ([]byte, error)
}

// GHDo runs `gh api` as the jai-agents GitHub App for repo (`jai-agents-token`), else as gh's own sign-in.
func GHDo(repo, method, path string, body []byte) ([]byte, error) {
	// Each call is bounded, so a stalled gh or token helper never holds the runner's claim loop.
	ctx, cancel := context.WithTimeout(context.Background(), GHCallTimeout)
	defer cancel()
	gh := "/opt/homebrew/bin/gh"
	if _, err := os.Stat(gh); err != nil {
		gh = "gh"
	}
	args := []string{"api", "-X", method, path, "-H", "Accept: application/vnd.github+json"}
	if body != nil {
		args = append(args, "--input", "-")
	}
	cmd := exec.CommandContext(ctx, gh, args...)
	cmd.Env = os.Environ()
	if tok, err := exec.CommandContext(ctx, "jai-agents-token", repo).Output(); err == nil && len(bytes.TrimSpace(tok)) > 0 {
		cmd.Env = append(cmd.Env, "GH_TOKEN="+strings.TrimSpace(string(tok)))
	}
	if body != nil {
		cmd.Stdin = bytes.NewReader(body)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("gh api %s %s: %w: %s", method, path, err, clip(stderr.String(), 200))
	}
	return out, nil
}

func (g GH) call(repo, method, path string, body any, out any) error {
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		raw = b
	}
	res, err := g.Do(repo, method, path, raw)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(res)) == 0 {
		return nil
	}
	return json.Unmarshal(res, out)
}

func (g GH) Private(repo string) (bool, error) {
	var r struct {
		Private bool `json:"private"`
	}
	err := g.call(repo, "GET", "repos/"+repo, nil, &r)
	return r.Private, err
}

// RepoInfo is what one read of a repo says.
type RepoInfo struct {
	Private     bool   `json:"private"`
	Description string `json:"description"`
}

func (g GH) Repo(repo string) (RepoInfo, error) {
	var r RepoInfo
	err := g.call(repo, "GET", "repos/"+repo, nil, &r)
	return r, err
}

func (g GH) DefaultBranch(repo string) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.call(repo, "GET", "repos/"+repo, nil, &r); err != nil {
		return "", err
	}
	if r.DefaultBranch == "" {
		return "", fmt.Errorf("%s has no default branch", repo)
	}
	return r.DefaultBranch, nil
}

type ghIssue struct {
	Number      int       `json:"number"`
	HTMLURL     string    `json:"html_url"`
	Title       string    `json:"title"`
	Body        *string   `json:"body"`
	State       string    `json:"state"`
	StateReason *string   `json:"state_reason"`
	PullRequest any       `json:"pull_request"`
	CreatedAt   time.Time `json:"created_at"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (i ghIssue) issue() Issue {
	reason := ""
	if i.StateReason != nil {
		reason = *i.StateReason
	}
	var labels []string
	for _, l := range i.Labels {
		labels = append(labels, l.Name)
	}
	return Issue{Number: i.Number, URL: i.HTMLURL, State: i.State, StateReason: reason, Title: i.Title, Labels: labels, PullRequest: i.PullRequest != nil}
}

// maxCandidatePages bounds Candidates: 100 issues a page, per label.
const maxCandidatePages = 3

func (g GH) CreatedSince(repo string, since time.Time) ([]Candidate, error) {
	var out []Candidate
	for page := 1; page <= maxTimelinePages; page++ {
		q := url.Values{}
		q.Set("state", "all")
		q.Set("sort", "created")
		q.Set("direction", "desc")
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(page))
		var list []ghIssue
		if err := g.call(repo, "GET", "repos/"+repo+"/issues?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		for _, i := range list {
			if i.CreatedAt.Before(since) {
				return out, nil
			}
			if i.PullRequest != nil {
				continue
			}
			body := ""
			if i.Body != nil {
				body = *i.Body
			}
			it := i.issue()
			out = append(out, Candidate{Number: i.Number, Title: i.Title, Body: body, State: it.State, StateReason: it.StateReason, CreatedAt: i.CreatedAt})
		}
		if len(list) < 100 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("%s: more than %d pages of issues since %s", repo, maxTimelinePages, since.UTC().Format(time.RFC3339))
}

func (g GH) Candidates(repo string, since time.Time) ([]Candidate, error) {
	seen := map[int]bool{}
	var out []Candidate
	for _, label := range []string{"feedback", "bug"} {
		for page := 1; page <= maxCandidatePages; page++ {
			q := url.Values{}
			q.Set("state", "all")
			q.Set("labels", label)
			q.Set("since", since.UTC().Format(time.RFC3339))
			q.Set("sort", "updated")
			q.Set("direction", "desc")
			q.Set("per_page", "100")
			q.Set("page", strconv.Itoa(page))
			var list []ghIssue
			if err := g.call(repo, "GET", "repos/"+repo+"/issues?"+q.Encode(), nil, &list); err != nil {
				return nil, err
			}
			for _, i := range list {
				if i.PullRequest != nil || seen[i.Number] {
					continue
				}
				seen[i.Number] = true
				body := ""
				if i.Body != nil {
					body = *i.Body
				}
				it := i.issue()
				out = append(out, Candidate{Number: i.Number, Title: i.Title, Body: body, State: it.State, StateReason: it.StateReason, CreatedAt: i.CreatedAt})
			}
			if len(list) < 100 {
				break
			}
		}
	}
	return out, nil
}

func (g GH) Create(repo, title, body string, labels []string) (Issue, error) {
	var i ghIssue
	err := g.call(repo, "POST", "repos/"+repo+"/issues", map[string]any{"title": title, "body": body, "labels": labels}, &i)
	return i.issue(), err
}

func (g GH) Get(repo string, number int) (Issue, error) {
	var i ghIssue
	err := g.call(repo, "GET", fmt.Sprintf("repos/%s/issues/%d", repo, number), nil, &i)
	return i.issue(), err
}

func (g GH) SetState(repo string, number int, state, reason string) error {
	body := map[string]any{"state": state}
	if reason != "" {
		body["state_reason"] = reason
	}
	return g.call(repo, "PATCH", fmt.Sprintf("repos/%s/issues/%d", repo, number), body, nil)
}

func (g GH) AddLabels(repo string, number int, labels []string) error {
	return g.call(repo, "POST", fmt.Sprintf("repos/%s/issues/%d/labels", repo, number), map[string]any{"labels": labels}, nil)
}

func (g GH) RemoveLabel(repo string, number int, label string) error {
	return g.call(repo, "DELETE", fmt.Sprintf("repos/%s/issues/%d/labels/%s", repo, number, url.PathEscape(label)), nil, nil)
}

func (g GH) Comment(repo string, number int, body string) error {
	return g.call(repo, "POST", fmt.Sprintf("repos/%s/issues/%d/comments", repo, number), map[string]any{"body": body}, nil)
}

var apiCommitURL = regexp.MustCompile(`/repos/([\w.-]+/[\w.-]+)/commits/([0-9a-f]{40})`)

// maxTimelinePages bounds an issue's timeline: past it, the evidence is incomplete and callers must not decide on it.
const maxTimelinePages = 20

type timelineEvent struct {
	Event string `json:"event"`
	Body  string `json:"body"`
	User  struct {
		Login string `json:"login"`
	} `json:"user"`
	CommitID  string    `json:"commit_id"`
	CommitURL string    `json:"commit_url"`
	CreatedAt time.Time `json:"created_at"`
}

// timeline reads an issue's whole timeline.
func (g GH) timeline(repo string, number int) ([]timelineEvent, error) {
	var all []timelineEvent
	for page := 1; page <= maxTimelinePages; page++ {
		var events []timelineEvent
		path := fmt.Sprintf("repos/%s/issues/%d/timeline?per_page=100&page=%d", repo, number, page)
		if err := g.call(repo, "GET", path, nil, &events); err != nil {
			return nil, err
		}
		all = append(all, events...)
		if len(events) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s#%d: timeline longer than %d pages", repo, number, maxTimelinePages)
}

func (g GH) CycleComments(repo string, number int) ([]IssueComment, error) {
	events, err := g.timeline(repo, number)
	if err != nil {
		return nil, err
	}
	var comments []IssueComment
	for _, event := range events {
		switch event.Event {
		case "reopened":
			comments = nil
		case "commented":
			comments = append(comments, IssueComment{Body: event.Body, Author: event.User.Login, CreatedAt: event.CreatedAt})
		}
	}
	return comments, nil
}

func (g GH) OpenedAt(repo string, number int) (time.Time, error) {
	var i ghIssue
	if err := g.call(repo, "GET", fmt.Sprintf("repos/%s/issues/%d", repo, number), nil, &i); err != nil {
		return time.Time{}, err
	}
	events, err := g.timeline(repo, number)
	if err != nil {
		return time.Time{}, err
	}
	at := i.CreatedAt
	for _, e := range events {
		if e.Event == "reopened" && e.CreatedAt.After(at) {
			at = e.CreatedAt
		}
	}
	return at, nil
}

func (g GH) Referencing(repo string, number int) ([]CommitRef, error) {
	var out []CommitRef
	seen := map[string]bool{}
	events, err := g.timeline(repo, number)
	if err != nil {
		return nil, err
	}
	{
		for _, e := range events {
			if e.Event != "referenced" || e.CommitID == "" {
				continue
			}
			ref := CommitRef{Repo: repo, SHA: e.CommitID}
			if m := apiCommitURL.FindStringSubmatch(e.CommitURL); m != nil {
				ref.Repo = m[1]
			}
			if key := ref.Repo + "@" + ref.SHA; !seen[key] {
				seen[key] = true
				out = append(out, ref)
			}
		}
	}
	return out, nil
}

// maxBranchPages bounds BranchCommits to its newest 3,000 commits.
const maxBranchPages = 30

// ErrBranchTruncated says BranchCommits left older commits out.
var ErrBranchTruncated = errors.New("the default branch has more commits since then than can be read")

func (g GH) BranchCommits(repo string, since time.Time) ([]CommitInfo, error) {
	var out []CommitInfo
	for page := 1; page <= maxBranchPages; page++ {
		q := url.Values{}
		q.Set("since", since.UTC().Format(time.RFC3339))
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(page))
		var list []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message   string `json:"message"`
				Committer struct {
					Date string `json:"date"`
				} `json:"committer"`
			} `json:"commit"`
			Parents []struct {
				SHA string `json:"sha"`
			} `json:"parents"`
		}
		if err := g.call(repo, "GET", "repos/"+repo+"/commits?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		for _, c := range list {
			info := CommitInfo{Repo: repo, SHA: c.SHA, Message: c.Commit.Message, Date: c.Commit.Committer.Date}
			for _, p := range c.Parents {
				info.Parents = append(info.Parents, p.SHA)
			}
			out = append(out, info)
		}
		if len(list) < 100 {
			return out, nil
		}
	}
	return out, ErrBranchTruncated
}

func (g GH) Commit(repo, sha string) (CommitInfo, error) {
	var c struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message   string `json:"message"`
			Committer struct {
				Date string `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
		Files []struct {
			Filename string `json:"filename"`
			Patch    string `json:"patch"`
		} `json:"files"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := g.call(repo, "GET", "repos/"+repo+"/commits/"+sha, nil, &c); err != nil {
		return CommitInfo{}, err
	}
	info := CommitInfo{Repo: repo, SHA: c.SHA, Message: c.Commit.Message, Date: c.Commit.Committer.Date}
	for _, p := range c.Parents {
		info.Parents = append(info.Parents, p.SHA)
	}
	for _, f := range c.Files {
		info.Files = append(info.Files, File{Name: f.Filename, Patch: f.Patch})
	}
	return info, nil
}

func (g GH) File(repo, path string) ([]byte, error) {
	res, err := g.Do(repo, "GET", "repos/"+repo+"/contents/"+path, nil)
	if err != nil {
		// gh prints GitHub's error body, which carries the HTTP status.
		var e struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(res, &e) == nil && e.Status == "404" {
			return nil, fmt.Errorf("%s has no %s: %w", repo, path, fs.ErrNotExist)
		}
		return nil, err
	}
	var f struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(res, &f); err != nil {
		return nil, fmt.Errorf("%s's %s: %w", repo, path, err)
	}
	if f.Type != "file" || f.Encoding != "base64" {
		return nil, fmt.Errorf("%s's %s is a %s with %q content, not a file GitHub can serve whole", repo, path, f.Type, f.Encoding)
	}
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
}

func (g GH) OnBranch(repo, branch, sha string) (bool, int, error) {
	// The commit is on the branch when comparing the branch with it finds it behind or the same; behind_by counts the
	// branch's commits after it.
	var c struct {
		Status   string `json:"status"`
		BehindBy int    `json:"behind_by"`
	}
	if err := g.call(repo, "GET", "repos/"+repo+"/compare/"+branch+"..."+sha+"?per_page=1", nil, &c); err != nil {
		return false, 0, err
	}
	switch c.Status {
	case "identical", "behind":
		return true, c.BehindBy, nil
	case "ahead", "diverged":
		return false, 0, nil
	}
	return false, 0, fmt.Errorf("compare %s...%s in %s: unexpected status %q", branch, sha, repo, c.Status)
}

func (g GH) Tags(repo string) ([]string, error) {
	var refs []struct {
		Ref string `json:"ref"`
	}
	if err := g.call(repo, "GET", "repos/"+repo+"/git/matching-refs/tags/", nil, &refs); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, strings.TrimPrefix(r.Ref, "refs/tags/"))
	}
	return out, nil
}

// maxComparePages bounds Between to 3,000 commits.
const maxComparePages = 30

func (g GH) Between(repo, base, head string) ([]CommitInfo, error) {
	if base == "" {
		out, err := g.BranchCommits(repo, time.Time{})
		if err != nil {
			return nil, err
		}
		return out, nil
	}
	var out []CommitInfo
	for page := 1; page <= maxComparePages; page++ {
		var c struct {
			TotalCommits int `json:"total_commits"`
			Commits      []struct {
				SHA    string `json:"sha"`
				Commit struct {
					Message   string `json:"message"`
					Committer struct {
						Date string `json:"date"`
					} `json:"committer"`
				} `json:"commit"`
				Parents []struct {
					SHA string `json:"sha"`
				} `json:"parents"`
			} `json:"commits"`
		}
		path := fmt.Sprintf("repos/%s/compare/%s...%s?per_page=100&page=%d", repo, url.PathEscape(base), url.PathEscape(head), page)
		if err := g.call(repo, "GET", path, nil, &c); err != nil {
			return nil, err
		}
		for _, x := range c.Commits {
			info := CommitInfo{Repo: repo, SHA: x.SHA, Message: x.Commit.Message, Date: x.Commit.Committer.Date}
			for _, p := range x.Parents {
				info.Parents = append(info.Parents, p.SHA)
			}
			out = append(out, info)
		}
		if len(out) >= c.TotalCommits || len(c.Commits) == 0 {
			if len(out) < c.TotalCommits {
				return nil, fmt.Errorf("compare %s...%s in %s: read %d of %d commits", base, head, repo, len(out), c.TotalCommits)
			}
			slices.Reverse(out) // compare lists oldest first
			return out, nil
		}
	}
	return nil, fmt.Errorf("compare %s...%s in %s: more than %d commits", base, head, repo, maxComparePages*100)
}

// maxTouchingPages bounds Touching to 1,000 commits.
const maxTouchingPages = 10

func (g GH) Touching(repo, branch, path string, within func(sha string) bool) ([]string, error) {
	var out []string
	for page := 1; page <= maxTouchingPages; page++ {
		q := url.Values{}
		q.Set("sha", branch)
		q.Set("path", path)
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(page))
		var list []struct {
			SHA string `json:"sha"`
		}
		if err := g.call(repo, "GET", "repos/"+repo+"/commits?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		for _, c := range list {
			if !within(c.SHA) {
				return out, nil
			}
			out = append(out, c.SHA)
		}
		if len(list) < 100 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("%s's %s has more than %d commits that change %s: %w", repo, branch, maxTouchingPages*100, path, ErrTouchingTruncated)
}

func (g GH) Runs(repo, ref string) ([]WorkflowRun, error) {
	var runs struct {
		WorkflowRuns []struct {
			Status     string    `json:"status"`
			Conclusion string    `json:"conclusion"`
			Attempt    int       `json:"run_attempt"`
			UpdatedAt  time.Time `json:"updated_at"`
		} `json:"workflow_runs"`
	}
	if err := g.call(repo, "GET", "repos/"+repo+"/actions/runs?branch="+url.QueryEscape(ref)+"&per_page=5", nil, &runs); err != nil {
		return nil, err
	}
	out := make([]WorkflowRun, 0, len(runs.WorkflowRuns))
	for _, r := range runs.WorkflowRuns {
		out = append(out, WorkflowRun{Status: r.Status, Conclusion: r.Conclusion, Attempt: r.Attempt, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}
