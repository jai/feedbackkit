package lanes

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const macWorkflow212 = `on: [push, workflow_dispatch]
jobs:
  check:
    runs-on: [self-hosted, xcode-27]
`

func TestPRHub212DispatchMacBudget(t *testing.T) {
	for _, tc := range []struct {
		name, status, event, ref, runner, refusal string
	}{
		{"pending builder", "pending", "workflow_dispatch", "feature", "macos-latest", "run 42"},
		{"requested release", "requested", "push", "rc-ios-v1", "macos-latest", "run 42"},
		{"queued builder", "queued", "workflow_dispatch", "ci/other", "xcode-27", "run 42"},
		{"running builder", "in_progress", "workflow_dispatch", "feature", "macos-latest", "run 42"},
		{"waiting release", "waiting", "push", "rc-ios-v1", "macos-15", "run 42"},
		{"deleted release tag", "queued", "push", "rc-deleted", "xcode-27", "run 42"},
		{"branch push with release name", "queued", "push", "release/feature", "macos-latest", ""},
		{"queued release", "queued", "push", "release-v1", "xcode-27", "run 42"},
		{"version tag", "queued", "push", "v1.2.3", "macos-latest", "run 42"},
		{"running release with queued Mac job", "in_progress", "push", "rc-ios-v1", "macos-15", "run 42"},
		{"main dispatch", "queued", "workflow_dispatch", "main", "xcode-27", ""},
		{"main push", "queued", "push", "main", "xcode-27", ""},
		{"Linux builder", "queued", "workflow_dispatch", "ci/other", "ubuntu-latest", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake("main")
			base := f.commit("main", map[string]string{".github/workflows/check.yml": macWorkflow212})
			head := f.commit("ci/new", map[string]string{".github/workflows/check.yml": macWorkflow212, "file": "change"}, base)
			other := f.commit("other", map[string]string{".github/workflows/other.yml": "on: push\njobs:\n  check:\n    runs-on: " + tc.runner})
			f.runs["repos/o/r/actions/runs?status="+tc.status+"&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":%q,"head_branch":%q,"head_sha":%q,"path":".github/workflows/other.yml","status":%q,"created_at":"2026-01-01T00:00:00Z"}]}`, tc.event, tc.ref, other, tc.status)
			for _, status := range []string{"queued", "waiting", "requested", "pending", "in_progress"} {
				path := "repos/o/r/actions/runs?status=" + status + "&per_page=100&page=1"
				if f.runs[path] == "" {
					f.runs[path] = `{"total_count":0,"workflow_runs":[]}`
				}
			}
			f.runs["repos/o/r/git/matching-refs/tags/"+url.PathEscape(tc.ref)] = fmt.Sprintf(`[{"ref":"refs/tags/%s"}]`, tc.ref)
			if tc.ref == "release/feature" || tc.ref == "rc-deleted" {
				f.runs["repos/o/r/git/matching-refs/tags/"+url.PathEscape(tc.ref)] = "[]"
				f.runs["repos/o/r/git/matching-refs/heads/"+url.PathEscape(tc.ref)] = "[]"
			}
			if tc.ref == "release/feature" {
				f.runs["repos/o/r/git/matching-refs/heads/"+url.PathEscape(tc.ref)] = `[{"ref":"refs/heads/release/feature"}]`
			}
			f.runs["repos/o/r/contents/.github/workflows/other.yml?ref="+other] = f.commits[other].files[".github/workflows/other.yml"]
			f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = `{"total_count":2,"jobs":[{"status":"in_progress","labels":["ubuntu-latest"]},{"status":"queued","labels":["macos-15"]}]}`
			f.postResp = func(string, []byte) ([]byte, error) {
				return []byte(`{"workflow_run_id":99}`), nil
			}
			result, err := Read(f, f.repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Dispatch(f, f.repo, "ci/new", head, result.Lanes, time.Now, func() {})
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) || len(f.posts) != 0 {
					t.Fatalf("want refusal naming %s before any dispatch, got %v, posts %v", tc.refusal, err, f.posts)
				}
			} else if err != nil || len(f.posts) != 1 {
				t.Fatalf("want one dispatch, got %v, posts %v", err, f.posts)
			}
		})
	}
}

func TestPRHub212MacLabels(t *testing.T) {
	for _, tc := range []struct {
		runner string
		mac    bool
	}{
		{"macOS-15", true},
		{"[self-hosted, Xcode-27]", true},
		{"{group: build, labels: [self-hosted, macOS]}", true},
		{"ubuntu-latest", false},
		{"[linux, no-macos]", false},
		{"windows-latest", false},
	} {
		t.Run(tc.runner, func(t *testing.T) {
			text := "on: push\njobs:\n  check:\n    runs-on: " + tc.runner + "\n    steps:\n      - run: echo macos-latest"
			found, err := Lanes(map[string]string{"check.yml": text}, nil, "main")
			if err != nil || len(found) != 1 || found[0].Mac != tc.mac {
				t.Fatalf("want Mac=%t, got %+v, %v", tc.mac, found, err)
			}
		})
	}
}

func TestPRHub212RefuseTwoMacLanesBeforeAnyPost(t *testing.T) {
	f := newFake("main")
	head := f.commit("ci/new", map[string]string{
		".github/workflows/a.yml":     macWorkflow212,
		".github/workflows/b.yml":     macWorkflow212,
		".github/workflows/linux.yml": strings.Replace(macWorkflow212, "xcode-27", "ubuntu-latest", 1),
	})
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Dispatch(f, f.repo, "ci/new", head, result.Lanes, time.Now, func() {})
	if err == nil || !strings.Contains(err.Error(), "Mac") || len(f.posts) != 0 {
		t.Fatalf("want a Mac budget refusal before any POST, got %v, %v", err, f.posts)
	}
}

func TestPRHub212Guard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		release bool
		started bool
		changed bool
		want    []int64
	}{
		{"keep oldest", false, false, false, []int64{3, 2}},
		{"release takes priority", true, false, false, []int64{3, 2, 1}},
		{"queued run with running matrix job", false, true, false, []int64{2, 1}},
		{"job starts after listing", false, false, true, []int64{2, 1}},
		{"release with running matrix job", true, true, false, []int64{2, 1}},
		{"deleted branch", false, false, false, []int64{2, 1}},
		{"same-named tag", false, false, false, []int64{2, 1}},
		{"completed matrix job", false, false, false, []int64{2, 1}},
		{"in progress builder", false, false, false, []int64{2, 1}},
		{"failed cancel leaves older runs alone", false, false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake("main")
			sha := f.commit("head", map[string]string{
				".github/workflows/check.yml":   macWorkflow212,
				".github/workflows/release.yml": "on: push\njobs:\n  checks:\n    uses: ./.github/workflows/check.yml",
			})
			for path, text := range f.commits[sha].files {
				f.runs["repos/o/r/contents/"+path+"?ref="+sha] = text
			}
			var queued []string
			for _, id := range []int{2, 1, 3, 4, 5, 6} {
				event, branch := "workflow_dispatch", fmt.Sprintf("ci/%d", id)
				switch id {
				case 4:
					branch = "main"
				case 5:
					event, branch = "push", "main"
				case 6:
					event, branch = "push", "other-tag"
				}
				run := fmt.Sprintf(`{"id":%d,"event":%q,"head_branch":%q,"head_sha":%q,"status":"queued","created_at":"2026-01-01T00:00:0%dZ","path":".github/workflows/check.yml"}`, id, event, branch, sha, id)
				queued = append(queued, run)
				path := fmt.Sprintf("repos/o/r/actions/runs/%d", id)
				f.runs[path] = run
				if tc.changed && id == 3 {
					f.runs[path] = strings.Replace(run, `"queued"`, `"in_progress"`, 1)
				}
				f.runs["repos/o/r/git/matching-refs/tags/"+url.PathEscape(branch)] = "[]"
				f.runs["repos/o/r/git/matching-refs/heads/"+url.PathEscape(branch)] = fmt.Sprintf(`[{"ref":"refs/heads/%s"}]`, branch)
				if tc.name == "deleted branch" && id == 3 {
					f.runs["repos/o/r/git/matching-refs/heads/"+url.PathEscape(branch)] = "[]"
				}
				jobs := `{"total_count":2,"jobs":[{"status":"queued"},{"status":"queued"}]}`
				if tc.name == "same-named tag" && id == 3 {
					f.runs["repos/o/r/git/matching-refs/tags/"+url.PathEscape(branch)] = `[{"ref":"refs/tags/ci/3"}]`
				}
				if tc.name == "completed matrix job" && id == 3 {
					jobs = `{"total_count":2,"jobs":[{"status":"queued"},{"status":"completed"}]}`
				}
				if tc.started && id == 3 {
					jobs = `{"total_count":2,"jobs":[{"status":"queued"},{"status":"in_progress"}]}`
				}
				f.runs[path+"/jobs?per_page=100&page=1"] = jobs
			}
			f.runs["repos/o/r/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":6,"workflow_runs":[%s]}`, strings.Join(queued, ","))
			f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
			if tc.name == "in progress builder" {
				f.runs["repos/o/r/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":5,"workflow_runs":[%s]}`, strings.Join(slices.Delete(slices.Clone(queued), 2, 3), ","))
				f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[%s]}`, strings.Replace(queued[2], `"queued"`, `"in_progress"`, 1))
			}
			waiting := `{"total_count":0,"workflow_runs":[]}`
			if tc.release {
				f.runs["repos/o/r/git/matching-refs/tags/rc-ios-v1"] = `[{"ref":"refs/tags/rc-ios-v1"}]`
				waiting = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":7,"created_at":"2026-01-01T00:00:07Z","event":"push","head_branch":"rc-ios-v1","head_sha":%q,"path":".github/workflows/release.yml","status":"waiting"}]}`, sha)
			}
			f.runs["repos/o/r/actions/runs?status=waiting&per_page=100&page=1"] = waiting
			for _, status := range []string{"requested", "pending"} {
				f.runs["repos/o/r/actions/runs?status="+status+"&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
			}
			if tc.want == nil {
				f.postResp = func(string, []byte) ([]byte, error) { return nil, fmt.Errorf("timeout") }
			}
			var got []int64
			err := GuardMac(f, f.repo, func(c Cancellation) {
				got = append(got, c.ID)
				if c.Branch != fmt.Sprintf("ci/%d", c.ID) || c.Reason == "" {
					t.Errorf("incomplete notice: %+v", c)
				}
			})
			if tc.want == nil {
				if err == nil || len(f.posts) != 1 || !strings.Contains(f.posts[0], "/3/cancel") || len(got) != 0 {
					t.Fatalf("want only the failed request, got %v, %v, %v", f.posts, got, err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) || len(f.posts) != len(tc.want) {
				t.Fatalf("want cancellations %v, got %v, posts %v, err %v", tc.want, got, f.posts, err)
			}
			for i, id := range tc.want {
				if !strings.HasPrefix(f.posts[i], fmt.Sprintf("repos/o/r/actions/runs/%d/cancel ", id)) {
					t.Errorf("unexpected POST %s", f.posts[i])
				}
			}
		})
	}
}
