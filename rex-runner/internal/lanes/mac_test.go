package lanes

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const macWorkflow106 = `on: [push, workflow_dispatch]
jobs:
  check:
    runs-on: [self-hosted, xcode-27]
`

func emptyQueue106(f *fakeGitHub) {
	for _, status := range []string{"queued", "waiting", "requested", "pending", "in_progress"} {
		f.runs["repos/o/r/actions/runs?status="+status+"&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
	}
}

func TestFeedbackKit106DispatchMacBudget(t *testing.T) {
	for _, tc := range []struct {
		name, status, event, ref, runner, refusal string
	}{
		{"pending builder", "pending", "workflow_dispatch", "feature", "macos-latest", "run 42"},
		{"published release", "queued", "release", "v1.2.3", "xcode-27", "run 42"},
		{"requested release", "requested", "push", "rc-ios-v1", "macos-latest", "run 42"},
		{"unresolved queued builder", "queued", "workflow_dispatch", "ci/unknown", "${{ inputs.os }}", "run 42"},
		{"queued builder", "queued", "workflow_dispatch", "ci/other", "xcode-27", "run 42"},
		{"resolved Mac builder", "in_progress", "workflow_dispatch", "ci/mac", "${{ inputs.runner }}", "run 42"},
		{"dynamic runner after Linux prerequisite", "in_progress", "workflow_dispatch", "ci/linux", "ubuntu-24.04\n  build:\n    needs: check\n    runs-on: ${{ inputs.runner }}", "run 42"},
		{"Mac job after Linux prerequisite", "in_progress", "workflow_dispatch", "ci/prerequisite", "ubuntu-latest\n  build:\n    needs: check\n    runs-on: xcode-27", "run 42"},
		{"running builder", "in_progress", "workflow_dispatch", "feature", "macos-latest", "run 42"},
		{"waiting release", "waiting", "push", "rc-ios-v1", "macos-15", "run 42"},
		{"deleted release tag", "queued", "push", "rc-deleted", "xcode-27", "run 42"},
		{"branch push with release name", "queued", "push", "release/feature", "macos-latest", ""},
		{"queued release", "queued", "push", "release-v1", "xcode-27", "run 42"},
		{"version tag", "queued", "push", "v1.2.3", "macos-latest", "run 42"},
		{"release before its Mac jobs appear", "in_progress", "push", "rc-before-build", "macos-15", "run 42"},
		{"running release with queued Mac job", "in_progress", "push", "rc-ios-v1", "macos-15", "run 42"},
		{"main dispatch", "queued", "workflow_dispatch", "main", "xcode-27", ""},
		{"main push", "queued", "push", "main", "xcode-27", ""},
		{"Linux builder", "queued", "workflow_dispatch", "ci/other", "ubuntu-latest", ""},
		{"live labels override a Linux estimate", "in_progress", "workflow_dispatch", "ci/labels", "ubuntu-latest", "run 42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake("main")
			base := f.commit("main", map[string]string{".github/workflows/check.yml": macWorkflow106})
			head := f.commit("ci/new", map[string]string{".github/workflows/check.yml": macWorkflow106, "file": "change"}, base)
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
			f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = `{"total_count":2,"jobs":[{"status":"in_progress","labels":["ubuntu-latest"]},{"status":"queued","labels":["xcode-27"]}]}`
			if tc.ref == "rc-before-build" || tc.ref == "ci/linux" || tc.ref == "ci/prerequisite" || tc.name == "Linux builder" {
				f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = `{"total_count":1,"jobs":[{"status":"in_progress","labels":["ubuntu-latest"]}]}`
			}
			f.postResp = func(string, []byte) ([]byte, error) {
				return []byte(`{"workflow_run_id":99}`), nil
			}
			result, err := Read(f, f.repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Dispatch(f, f.repo, "ci/new", head, result.Lanes, MacPool{Fallback: 2}, time.Now, func() {})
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

func TestFeedbackKit106MacLabels(t *testing.T) {
	for _, tc := range []struct {
		runner string
		mac    bool
	}{
		{"macOS-15", true},
		{"[self-hosted, Xcode-27]", true},
		{"{group: build, labels: [self-hosted, macOS]}", true},
		{"${{ inputs.runner }}", true},
		{"${{ vars.runner }}", true},
		{"${{ matrix.os.label }}", true},
		{"${{ fromJSON(inputs.labels) }}", true},
		{"${{ inputs.fast && 'ubuntu-latest' || 'macos-15' }}", true},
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

func TestFeedbackKit106DispatchOneMacLaneAndListTheRest(t *testing.T) {
	f := newFake("main")
	head := f.commit("ci/new", map[string]string{
		".github/workflows/a.yml":     macWorkflow106,
		".github/workflows/b.yml":     macWorkflow106,
		".github/workflows/linux.yml": strings.Replace(macWorkflow106, "xcode-27", "ubuntu-latest", 1),
	})
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	emptyQueue106(f)
	f.postResp = func(string, []byte) ([]byte, error) { return []byte(`{"workflow_run_id":99}`), nil }
	runs, err := Dispatch(f, f.repo, "ci/new", head, result.Lanes, MacPool{Fallback: 2}, time.Now, func() {})
	if err != nil || len(f.posts) != 2 || len(runs) != 3 || runs[1].File != "b.yml" || runs[1].ID != 0 || !runs[1].Waiting || runs[1].Error != "" {
		t.Fatalf("want a.yml and linux.yml dispatched, b.yml waiting, got %+v, %v, %v", runs, err, f.posts)
	}
	if !strings.Contains(f.posts[0], "/a.yml/") || !strings.Contains(f.posts[1], "/linux.yml/") {
		t.Fatalf("wrong workflows: %v", f.posts)
	}
}

func queuedJobs212() string {
	var jobs strings.Builder
	for id := 1; id < 100; id++ {
		fmt.Fprintf(&jobs, `{"id":%d,"status":"queued"},`, id)
	}
	return jobs.String()
}

func TestFeedbackKit106Guard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		release bool
		newest  string
		want    []int64
	}{
		{"keep oldest", false, "", []int64{3, 2}},
		{"unresolved runner with Linux jobs", false, "dynamic linux", []int64{2}},
		{"unresolved runner without labels", false, "dynamic unknown", []int64{2}},
		{"unresolved runner with Mac jobs", false, "dynamic mac", []int64{3, 2}},
		{"release takes priority", true, "", []int64{3, 2, 1}},
		{"queued run with running matrix job", false, "running job", []int64{2, 1}},
		{"job starts after listing", false, "started", []int64{2, 1}},
		{"release with running matrix job", true, "running job", []int64{2, 1}},
		{"deleted branch", false, "deleted", []int64{2}},
		{"same-named tag", false, "tag", []int64{2}},
		{"completed matrix job", false, "completed job", []int64{2, 1}},
		{"in progress builder", false, "in_progress", []int64{2, 1}},
		{"duplicate job across pages", false, "duplicate", nil},
		{"started on second job page", false, "second page", []int64{2, 1}},
		{"pending builder", false, "pending", []int64{2}},
		{"waiting builder", false, "waiting", []int64{2}},
		{"zero jobs", false, "empty", []int64{2}},
		{"zero jobs with release", true, "empty", []int64{2, 1}},
		{"failed cancel leaves older runs alone", false, "timeout", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake("main")
			sha := f.commit("head", map[string]string{
				".github/workflows/check.yml":   macWorkflow106,
				".github/workflows/dynamic.yml": strings.Replace(macWorkflow106, "[self-hosted, xcode-27]", "${{ inputs.os }}", 1),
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
				if id == 3 && strings.HasPrefix(tc.newest, "dynamic ") {
					run = strings.Replace(run, "check.yml", "dynamic.yml", 1)
				}
				queued = append(queued, run)
				path := fmt.Sprintf("repos/o/r/actions/runs/%d", id)
				f.runs[path] = run
				if tc.newest == "started" && id == 3 {
					f.runs[path] = strings.Replace(run, `"queued"`, `"in_progress"`, 1)
				}
				f.runs["repos/o/r/git/matching-refs/tags/"+url.PathEscape(branch)] = "[]"
				f.runs["repos/o/r/git/matching-refs/heads/"+url.PathEscape(branch)] = fmt.Sprintf(`[{"ref":"refs/heads/%s"}]`, branch)
				if tc.newest == "deleted" && id == 3 {
					f.runs["repos/o/r/git/matching-refs/heads/"+url.PathEscape(branch)] = "[]"
				}
				jobs := `{"total_count":1,"jobs":[{"status":"queued","labels":["xcode-27"]}]}`
				if id == 3 && tc.newest == "dynamic unknown" {
					jobs = `{"total_count":1,"jobs":[{"status":"queued"}]}`
				}
				if id == 3 && tc.newest == "dynamic linux" {
					jobs = `{"total_count":1,"jobs":[{"status":"queued","labels":["ubuntu-latest"]}]}`
				}
				if id == 3 && tc.newest == "dynamic mac" {
					jobs = `{"total_count":1,"jobs":[{"status":"queued","labels":["self-hosted","xcode-27"]}]}`
				}
				if tc.newest == "tag" && id == 3 {
					f.runs["repos/o/r/git/matching-refs/tags/"+url.PathEscape(branch)] = `[{"ref":"refs/tags/ci/3"}]`
				}
				if tc.newest == "completed job" && id == 3 {
					jobs = `{"total_count":2,"jobs":[{"status":"queued","labels":["xcode-27"]},{"status":"completed"}]}`
				}
				if tc.newest == "running job" && id == 3 {
					jobs = `{"total_count":2,"jobs":[{"status":"queued","labels":["xcode-27"]},{"status":"in_progress","labels":["xcode-27"]}]}`
				}
				if tc.newest == "duplicate" && id == 3 {
					jobs = `{"total_count":101,"jobs":[` + queuedJobs212() + `{"id":100,"status":"queued"}]}`
					f.runs[path+"/jobs?per_page=100&page=2"] = `{"total_count":101,"jobs":[{"id":100,"status":"queued"}]}`
				}
				if tc.newest == "second page" && id == 3 {
					jobs = `{"total_count":101,"jobs":[` + queuedJobs212() + `{"id":100,"status":"queued"}]}`
					f.runs[path+"/jobs?per_page=100&page=2"] = `{"total_count":101,"jobs":[{"id":101,"status":"in_progress","labels":["xcode-27"]}]}`
				}
				if tc.newest == "empty" && id == 3 {
					jobs = `{"total_count":0,"jobs":[]}`
				}
				f.runs[path+"/jobs?per_page=100&page=1"] = jobs
			}
			emptyQueue106(f)
			if tc.release {
				f.runs["repos/o/r/git/matching-refs/tags/rc-ios-v1"] = `[{"ref":"refs/tags/rc-ios-v1"}]`
				f.runs["repos/o/r/actions/runs?status=waiting&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":7,"created_at":"2026-01-01T00:00:07Z","event":"push","head_branch":"rc-ios-v1","head_sha":%q,"path":".github/workflows/release.yml","status":"waiting"}]}`, sha)
			}
			switch tc.newest {
			case "in_progress", "waiting", "pending":
				f.runs["repos/o/r/actions/runs?status="+tc.newest+"&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[%s]}`, strings.Replace(queued[2], `"queued"`, fmt.Sprintf("%q", tc.newest), 1))
				queued = slices.Delete(queued, 2, 3)
			}
			f.runs["repos/o/r/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, len(queued), strings.Join(queued, ","))
			if tc.want == nil {
				f.postResp = func(string, []byte) ([]byte, error) { return nil, fmt.Errorf("timeout") }
			}
			var got []int64
			err := GuardMac(f, []string{f.repo}, MacPool{Fallback: 2}, func(c Cancellation) {
				got = append(got, c.ID)
				if c.Branch != fmt.Sprintf("ci/%d", c.ID) || c.Reason == "" {
					t.Errorf("incomplete notice: %+v", c)
				}
			})
			if tc.newest == "duplicate" {
				if err == nil || len(f.posts) != 0 {
					t.Fatalf("duplicate listing should protect the queue: %v, %v", f.posts, err)
				}
				return
			}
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

func TestFeedbackKit106MatrixAndReusableWorkflows(t *testing.T) {
	for _, tc := range []struct {
		job string
		mac bool
	}{
		{"strategy: {matrix: {os: [ubuntu-latest, macos-15]}}\n    runs-on: ${{ matrix.os }}", true},
		{"strategy: {matrix: {os: [ubuntu-latest, windows-latest]}}\n    runs-on: ${{ matrix.os }}", false},
		{"strategy: {matrix: {include: [{os: ubuntu-latest}, {os: xcode-27}]}}\n    runs-on: ${{ matrix.os }}", true},
		{"strategy: {matrix: {include: [{os: ubuntu-latest}]}}\n    runs-on: ${{ matrix.os }}", false},
		{"uses: org/common/.github/workflows/check.yml@main", true},
	} {
		t.Run(tc.job, func(t *testing.T) {
			lanes, err := Lanes(map[string]string{"check.yml": "on: push\njobs:\n  test:\n    " + tc.job}, nil, "main")
			if err != nil || len(lanes) != 1 || lanes[0].Mac != tc.mac {
				t.Fatalf("want Mac=%t, got %+v, %v", tc.mac, lanes, err)
			}
		})
	}
}

func TestFeedbackKit106MatchingRefsSlashBranch(t *testing.T) {
	f := newFake("main")
	f.runs["repos/o/r/git/matching-refs/heads/ci%2Fx"] = `[{"ref":"refs/heads/ci/x-extra"},{"ref":"refs/heads/ci/x"}]`
	ok, err := hasRef(f, f.repo, "heads", "ci/x")
	if err != nil || !ok {
		t.Fatalf("expected exact slash branch: %v, %v", ok, err)
	}
	f.runs["repos/o/r/git/matching-refs/heads/ci%2Fx"] = `[{"ref":"refs/heads/ci/x-extra"}]`
	ok, err = hasRef(f, f.repo, "heads", "ci/x")
	if err != nil || ok {
		t.Fatalf("prefix is not a match: %v, %v", ok, err)
	}
}

func TestRunnerMacBudgetStopsAtTheTenPageCap(t *testing.T) {
	const path = "repos/o/r/actions/runs?status=queued&per_page=100&page="
	full := strings.Repeat(`{"event":"push","head_branch":"main"},`, 99) + `{"event":"push","head_branch":"main"}`
	f := newFake("main")
	emptyQueue106(f)
	for page := 1; page <= 10; page++ {
		f.runs[path+fmt.Sprint(page)] = `{"total_count":1000,"workflow_runs":[` + full + `]}`
	}
	if _, err := listMacCandidates(f, f.repo); err == nil || !strings.Contains(err.Error(), "incomplete queued run listing") {
		t.Fatalf("ten full pages: %v", err)
	}
	f.runs[path+"10"] = `{"total_count":1000,"workflow_runs":[{"event":"push","head_branch":"main"}]}`
	if _, err := listMacCandidates(f, f.repo); err != nil {
		t.Fatalf("a short tenth page is the end: %v", err)
	}
}

func TestRunnerMacPoolToleratesALaggingRunnerCount(t *testing.T) {
	f := newFake("main")
	f.runs["repos/o/r/actions/runners?per_page=100&page=1"] = strings.Replace(pool212, `"total_count":5`, `"total_count":6`, 1)
	if runners, reason := macPool(f, f.repo); reason != "" || len(runners) != 3 {
		t.Fatalf("a short page is the end: %v %q", runners, reason)
	}
	f.runs["repos/o/r/actions/runners?per_page=100&page=1"] = strings.Replace(pool212, `"total_count":5`, `"total_count":4`, 1)
	if runners, reason := macPool(f, f.repo); reason != "" || len(runners) != 3 {
		t.Fatalf("a count below the list: %v %q", runners, reason)
	}
}

func TestFeedbackKit106DispatchQueuePagesAndErrors(t *testing.T) {
	const path = "repos/o/r/actions/runs?status=queued&per_page=100&page="
	full := strings.Repeat(`{"event":"push","head_branch":"main"},`, 99) + `{"event":"push","head_branch":"main"}`
	for _, tc := range []struct {
		name, first, second string
		blocked             bool
	}{
		{"exact page", `{"total_count":100,"workflow_runs":[` + full + `]}`, `{"total_count":100,"workflow_runs":[]}`, false},
		{"second page", `{"total_count":101,"workflow_runs":[` + full + `]}`, `{"total_count":101,"workflow_runs":[{"event":"push","head_branch":"main"}]}`, false},
		// GitHub's total_count for a status-filtered list lags while runs change state: a short page is the end.
		{"lagging total, short page", `{"total_count":2,"workflow_runs":[{"event":"push","head_branch":"main"}]}`, "", false},
		{"lagging total, empty page", `{"total_count":2,"workflow_runs":[]}`, "", false},
		{"lagging total, second page", `{"total_count":100,"workflow_runs":[` + full + `]}`, `{"total_count":100,"workflow_runs":[{"event":"push","head_branch":"main"}]}`, false},
		{"truncated listing", `{"total_count":1000,"workflow_runs":[` + full + `]}`, "", true},
		{"missing page", `{"total_count":101,"workflow_runs":[` + full + `]}`, "", true},
		{"API failure", "", "", true},
		{"invalid response", "{", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake("main")
			head := f.commit("ci/x", map[string]string{".github/workflows/test.yml": macWorkflow106})
			emptyQueue106(f)
			delete(f.runs, path+"1")
			if tc.first != "" {
				f.runs[path+"1"] = tc.first
			}
			if tc.second != "" {
				f.runs[path+"2"] = tc.second
			}
			f.postResp = func(string, []byte) ([]byte, error) { return []byte(`{"workflow_run_id":88}`), nil }
			_, err := Dispatch(f, f.repo, "ci/x", head, []Lane{{File: "test.yml", Mac: true, Dispatch: true}}, MacPool{Fallback: 2}, time.Now, func() {})
			if tc.blocked && (err == nil || len(f.posts) != 0) || !tc.blocked && (err != nil || len(f.posts) != 1) {
				t.Fatalf("blocked=%t, posts=%v, err=%v", tc.blocked, f.posts, err)
			}
		})
	}
}

const ui212 = `on: [push, workflow_dispatch]
jobs:
  check:
    runs-on: xcode-27
    strategy:
      matrix:
        device: [phone, tablet]
`

const pool212 = `{"total_count":5,"runners":[
	{"id":1,"status":"online","busy":true,"labels":[{"name":"xcode-27"},{"name":"self-hosted"},{"name":"macOS"}]},
	{"id":2,"status":"online","labels":[{"name":"Xcode-27"}]},
	{"id":3,"status":"online","labels":[{"name":"xcode-27"}]},
	{"id":4,"status":"offline","labels":[{"name":"xcode-27"}]},
	{"id":5,"status":"online","labels":[{"name":"linux"}]}
]}`

func macQueue212(t *testing.T, pool string) (*fakeGitHub, Result) {
	t.Helper()
	f := newFake("main")
	head := f.commit("ci/new", map[string]string{
		".github/workflows/test-ui-ios.yml":   ui212,
		".github/workflows/test-unit-ios.yml": macWorkflow106,
		".github/workflows/lint-ios.yml":      macWorkflow106,
	})
	for path, text := range f.commits[head].files {
		f.runs["repos/o/r/contents/"+path+"?ref="+head] = text
	}
	emptyQueue106(f)
	if pool != "" {
		f.runs["repos/o/r/actions/runners?per_page=100&page=1"] = pool
	}
	f.postResp = func(string, []byte) ([]byte, error) { return []byte(`{"workflow_run_id":99}`), nil }
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	return f, result
}

func TestPRHub212DispatchBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, pool string
		want       []string
	}{
		{"fallback", "", []string{"lint-ios.yml", "test-unit-ios.yml"}},
		{"three runners", pool212, []string{"lint-ios.yml", "test-unit-ios.yml"}},
		{"empty pool uses fallback", `{"total_count":0,"runners":[]}`, []string{"lint-ios.yml", "test-unit-ios.yml"}},
		{"one runner", `{"total_count":1,"runners":[{"id":1,"status":"online","labels":[{"name":"xcode-27"}]}]}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, tc.pool)
			runs, err := Dispatch(f, f.repo, "ci/new", result.Head, result.Lanes, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {})
			var got []string
			for _, run := range runs {
				if !run.Waiting {
					got = append(got, run.File)
				}
			}
			if !slices.Equal(got, tc.want) || len(f.posts) != len(tc.want) || (err != nil) != (len(tc.want) == 0) {
				t.Fatalf("want %v, got %v, posts %v, err %v", tc.want, got, f.posts, err)
			}
		})
	}
}

func TestPRHub212ConfiguredPool(t *testing.T) {
	for _, tc := range []struct {
		name, pool     string
		fallback, want int
	}{
		{"fallback two runners", "", 2, 1},
		{"fallback four runners", "", 4, 2},
		{"live overrides fallback", pool212, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, tc.pool)
			// Exercise the pool limit with single-job lanes. A wide matrix has
			// its own permanent refusal in TestPRHub212NeverFits.
			short := []Lane{result.Lanes[0], result.Lanes[2]}
			_, err := Dispatch(f, f.repo, "ci/new", result.Head, short, MacPool{Fallback: tc.fallback}, time.Now, func() {})
			if err != nil || len(f.posts) != tc.want {
				t.Fatalf("want %d dispatches, got %v, %v", tc.want, f.posts, err)
			}
		})
	}
}

func TestPRHub212ActiveMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, pool, jobs string
		allow            bool
	}{
		{"fallback matrix blocks short", "", `[{"status":"in_progress","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]`, false},
		{"fallback one finished", "", `[{"status":"completed","labels":["xcode-27"]},{"status":"in_progress","labels":["xcode-27"]}]`, true},
		{"both devices", pool212, `[{"status":"in_progress","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]`, false},
		{"one finished", pool212, `[{"status":"completed","labels":["xcode-27"]},{"status":"in_progress","labels":["xcode-27"]}]`, true},
		{"one queued and one finished", pool212, `[{"status":"queued","labels":["xcode-27"]},{"status":"completed","labels":["xcode-27"]}]`, true},
		{"jobs not listed yet", pool212, `[]`, false},
		{"partial matrix", pool212, `[{"status":"in_progress","labels":["xcode-27"]}]`, false},
		{"unlabeled completion", pool212, `[{"status":"completed"},{"status":"in_progress","labels":["xcode-27"]}]`, false},
		{"one finished before next appears", pool212, `[{"status":"completed","labels":["xcode-27"]}]`, true},
		{"both finished", pool212, `[{"status":"completed","labels":["xcode-27"]},{"status":"completed","labels":["xcode-27"]}]`, true},
		{"other pool cannot free a slot", pool212, `[{"status":"completed","labels":["macos-15"]}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, tc.pool)
			f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":"workflow_dispatch","head_branch":"ci/other","head_sha":%q,"path":".github/workflows/test-ui-ios.yml","status":"in_progress","created_at":"2026-01-01T00:00:00Z"}]}`, result.Head)
			f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = fmt.Sprintf(`{"total_count":%d,"jobs":%s}`, strings.Count(tc.jobs, "status"), tc.jobs)
			_, err := Dispatch(f, f.repo, "ci/new", result.Head, result.Lanes[:1], MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {})
			if (err == nil) != tc.allow || (len(f.posts) == 1) != tc.allow {
				t.Fatalf("allow %t, got %v, posts %v", tc.allow, err, f.posts)
			}
		})
	}
}

func TestPRHub212GuardBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, pool string
		want       []int64
	}{
		{"fallback matrix fills budget", "", []int64{3, 2}},
		{"matrix fills live budget", pool212, []int64{3, 2}},
		{"restart does not shrink guard budget", `{"total_count":1,"runners":[{"id":1,"status":"online","labels":[{"name":"xcode-27"}]}]}`, []int64{3, 2}},
		{"duplicate UI keeps short", pool212, []int64{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, tc.pool)
			var queued []string
			files := []string{"test-ui-ios.yml", "lint-ios.yml", "test-unit-ios.yml"}
			if tc.name == "duplicate UI keeps short" {
				f.runs["repos/o/r/contents/.github/workflows/test-ui-ios.yml?ref="+result.Head] = macWorkflow106
				files[1] = files[0]
			}
			for i, file := range files {
				id := i + 1
				run := fmt.Sprintf(`{"id":%d,"event":"workflow_dispatch","head_branch":"ci/%d","head_sha":%q,"path":".github/workflows/%s","status":"queued","created_at":"2026-01-01T00:00:0%dZ"}`, id, id, result.Head, file, id)
				queued = append(queued, run)
				path := fmt.Sprintf("repos/o/r/actions/runs/%d", id)
				f.runs[path] = run
				f.runs[path+"/jobs?per_page=100&page=1"] = `{"total_count":1,"jobs":[{"status":"queued","labels":["xcode-27"]}]}`
				if id == 1 && tc.name != "duplicate UI keeps short" {
					f.runs[path+"/jobs?per_page=100&page=1"] = `{"total_count":2,"jobs":[{"status":"queued","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]}`
				}
				f.runs[fmt.Sprintf("repos/o/r/git/matching-refs/heads/ci%%2F%d", id)] = fmt.Sprintf(`[{"ref":"refs/heads/ci/%d"}]`, id)
				f.runs[fmt.Sprintf("repos/o/r/git/matching-refs/tags/ci%%2F%d", id)] = "[]"
			}
			f.runs["repos/o/r/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":3,"workflow_runs":[%s]}`, strings.Join(queued, ","))
			var got []int64
			err := GuardMac(f, []string{f.repo}, MacPool{Fallback: DefaultMacPoolSize}, func(c Cancellation) { got = append(got, c.ID) })
			if err != nil || !slices.Equal(got, tc.want) || len(f.posts) != len(tc.want) {
				t.Fatalf("want cancellations %v, got %v, posts %v, err %v", tc.want, got, f.posts, err)
			}
		})
	}
}

func TestPRHub212UIRunLimit(t *testing.T) {
	f, result := macQueue212(t, pool212)
	head := f.commit("ci/new", map[string]string{
		".github/workflows/test-ui-ios.yml":   macWorkflow106,
		".github/workflows/test-ui-mac.yml":   macWorkflow106,
		".github/workflows/test-unit-ios.yml": macWorkflow106,
	})
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := Dispatch(f, f.repo, "ci/new", head, result.Lanes, MacPool{Fallback: DefaultMacPoolSize}, time.Now, func() {})
	if err != nil || len(runs) != 3 || runs[0].Waiting || !runs[1].Waiting || runs[2].Waiting || len(f.posts) != 2 {
		t.Fatalf("want one UI and one short lane, got %v, posts %v, err %v", runs, f.posts, err)
	}
}

func TestPRHub212WorkflowWidth(t *testing.T) {
	for _, tc := range []struct {
		name, workflow string
		want           int
	}{
		{"include enriches existing rows", "jobs:\n  test:\n    runs-on: xcode-27\n    strategy:\n      matrix:\n        device: [phone, tablet]\n        include: [{device: phone, extra: true}]", 2},
		{"exclude removes a row", "jobs:\n  test:\n    runs-on: xcode-27\n    strategy:\n      matrix:\n        device: [phone, tablet]\n        exclude: [{device: phone}]", 1},
		{"include adds a row", "jobs:\n  test:\n    runs-on: xcode-27\n    strategy:\n      matrix:\n        device: [phone, tablet]\n        include: [{device: desktop}]", 3},
		{"mixed platforms", "jobs:\n  test:\n    runs-on: ${{ matrix.os }}\n    strategy:\n      matrix:\n        os: [ubuntu-latest, xcode-27]\n        device: [phone, tablet]", 2},
		{"repeated callee", "jobs:\n  first:\n    uses: ./.github/workflows/ui.yml\n  second:\n    uses: ./.github/workflows/ui.yml", 4},
		{"remote plus matrix", ui212 + "  lint:\n    uses: org/tools/.github/workflows/lint.yml@main", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work, err := needsMac(map[string]string{"main.yml": tc.workflow, "ui.yml": ui212}, "main.yml", nil)
			if err != nil || work.jobs != tc.want {
				t.Fatalf("want %d known Mac jobs, got %+v, %v", tc.want, work, err)
			}
		})
	}
}

func TestPRHub212NeverFits(t *testing.T) {
	f, result := macQueue212(t, "")
	_, err := Dispatch(f, f.repo, "ci/new", result.Head, result.Lanes[1:2], MacPool{Fallback: 2}, time.Now, func() {})
	if err == nil || !strings.Contains(err.Error(), "needs 2 Mac jobs; budget P-1=1; can never fit") || len(f.posts) != 0 {
		t.Fatalf("expected permanent refusal, got %v, posts %v", err, f.posts)
	}
}

func TestPRHub212UnresolvedMatrixRunsAlone(t *testing.T) {
	f, _ := macQueue212(t, "")
	head := f.commit("ci/new", map[string]string{
		".github/workflows/test-ui-ios.yml":   strings.Replace(ui212, "[phone, tablet]", "${{ fromJSON(inputs.devices) }}", 1),
		".github/workflows/test-unit-ios.yml": macWorkflow106,
	})
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := Dispatch(f, f.repo, "ci/new", head, result.Lanes, MacPool{Fallback: 3}, time.Now, func() {})
	if err != nil || len(runs) != 2 || runs[0].Waiting || !runs[1].Waiting || len(f.posts) != 1 {
		t.Fatalf("dynamic matrix must run alone: %v, %v, %v", runs, f.posts, err)
	}
}

func TestPRHub212ReusableUICap(t *testing.T) {
	f, _ := macQueue212(t, "")
	head := f.commit("ci/new", map[string]string{
		".github/workflows/TEST-UI-ios.yml": macWorkflow106,
		".github/workflows/build.yml":       "on: [push, workflow_dispatch]\njobs:\n  ui:\n    uses: ./.github/workflows/TEST-UI-ios.yml",
	})
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Dispatch(f, f.repo, "ci/new", head, result.Lanes, MacPool{Fallback: 3}, time.Now, func() {})
	if err != nil || len(f.posts) != 1 {
		t.Fatalf("want one UI run, got %v, %v", f.posts, err)
	}
}

type forbiddenPool212 struct{ *fakeGitHub }

func (f forbiddenPool212) Get(path, accept string) ([]byte, error) {
	if strings.Contains(path, "/actions/runners?") {
		return nil, fmt.Errorf("HTTP 403: forbidden")
	}
	return f.fakeGitHub.Get(path, accept)
}

func TestPRHub212ForbiddenPool(t *testing.T) {
	f, result := macQueue212(t, "")
	api := forbiddenPool212{f}
	if _, reason := macPool(api, f.repo); !strings.Contains(reason, "HTTP 403") || !strings.Contains(reason, "Administration (read)") {
		t.Fatalf("want an HTTP 403 reason that names the permission, got %q", reason)
	}
	_, err := Dispatch(api, f.repo, "ci/new", result.Head, result.Lanes, MacPool{Fallback: 3}, time.Now, func() {})
	if err != nil || len(f.posts) != 2 || strings.Contains(strings.Join(f.posts, " "), "test-ui") {
		t.Fatalf("expected only two short jobs: %v, %v", f.posts, err)
	}
}

func TestPRHub212LoneOversizedRun(t *testing.T) {
	for _, tc := range []struct {
		name, devices string
		cancel        bool
	}{
		{"known", "[phone, tablet, desktop]", true},
		{"unknown", "${{ fromJSON(inputs.devices) }}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, "")
			f.runs["repos/o/r/contents/.github/workflows/test-ui-ios.yml?ref="+result.Head] = strings.Replace(ui212, "[phone, tablet]", tc.devices, 1)
			f.runs["repos/o/r/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":1,"event":"workflow_dispatch","head_branch":"ci/one","head_sha":%q,"status":"queued","created_at":"2026-01-01T00:00:01Z","path":".github/workflows/test-ui-ios.yml"}]}`, result.Head)
			f.runs["repos/o/r/actions/runs/1/jobs?per_page=100&page=1"] = `{"total_count":3,"jobs":[{"status":"queued","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]}`
			f.runs["repos/o/r/actions/runs/1"] = fmt.Sprintf(`{"id":1,"event":"workflow_dispatch","head_branch":"ci/one","head_sha":%q,"status":"queued"}`, result.Head)
			f.runs["repos/o/r/git/matching-refs/heads/ci%2Fone"] = `[{"ref":"refs/heads/ci/one"}]`
			f.runs["repos/o/r/git/matching-refs/tags/ci%2Fone"] = "[]"
			var reason string
			err := GuardMac(f, []string{f.repo}, MacPool{Fallback: 3}, func(c Cancellation) { reason = c.Reason })
			if err != nil || (len(f.posts) == 1) != tc.cancel || (tc.cancel && !strings.Contains(reason, "needs 3 Mac jobs")) {
				t.Fatalf("cancel %t, got %v, %v, %v", tc.cancel, f.posts, reason, err)
			}
		})
	}
}

func TestPRHub212SharedPool(t *testing.T) {
	for _, tc := range []struct {
		name, event, file string
		want              string
	}{
		{"other matrix", "workflow_dispatch", "test-ui-ios.yml", "run 72"},
		{"other UI", "workflow_dispatch", "test-ui-mac.yml", "one builder UI"},
		{"other release", "release", "release.yml", "release needs a Mac"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, "")
			f.runs["repos/o/other"] = `{"default_branch":"main"}`
			for _, status := range []string{"queued", "waiting", "requested", "pending", "in_progress"} {
				f.runs["repos/o/other/actions/runs?status="+status+"&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
			}
			f.runs["repos/o/other/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":72,"event":%q,"head_branch":"ci/other","head_sha":%q,"path":".github/workflows/%s","status":"queued","created_at":"2026-01-01T00:00:00Z"}]}`, tc.event, result.Head, tc.file)
			workflow := macWorkflow106
			if tc.file == "test-ui-ios.yml" {
				workflow = ui212
			}
			f.runs["repos/o/other/contents/.github/workflows/"+tc.file+"?ref="+result.Head] = workflow
			f.runs["repos/o/other/actions/runs/72/jobs?per_page=100&page=1"] = `{"total_count":1,"jobs":[{"status":"queued","labels":["xcode-27"]}]}`
			if tc.file == "test-ui-ios.yml" {
				f.runs["repos/o/other/actions/runs/72/jobs?per_page=100&page=1"] = `{"total_count":2,"jobs":[{"status":"queued","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]}`
			}
			lane := result.Lanes[:1]
			if tc.name == "other UI" {
				lane = []Lane{{File: "test-ui-new.yml", Mac: true, Dispatch: true, work: macWork{jobs: 1}}}
			}
			_, err := Dispatch(f, f.repo, "ci/new", result.Head, lane, MacPool{Fallback: 3, Repos: []string{"o/r", "o/other"}}, time.Now, func() {})
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(f.posts) != 0 {
				t.Fatalf("want refusal %q, got %v, posts %v", tc.want, err, f.posts)
			}
			f.runs["repos/o/r/actions/runs?status=queued&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":73,"event":"workflow_dispatch","head_branch":"ci/new","head_sha":%q,"status":"queued","created_at":"2026-01-01T00:00:01Z","path":".github/workflows/test-unit-ios.yml"}]}`, result.Head)
			f.runs["repos/o/r/actions/runs/73/jobs?per_page=100&page=1"] = `{"total_count":1,"jobs":[{"status":"queued","labels":["xcode-27"]}]}`
			f.runs["repos/o/r/actions/runs/73"] = fmt.Sprintf(`{"id":73,"event":"workflow_dispatch","head_branch":"ci/new","head_sha":%q,"status":"queued"}`, result.Head)
			f.runs["repos/o/r/git/matching-refs/heads/ci%2Fnew"] = `[{"ref":"refs/heads/ci/new"}]`
			f.runs["repos/o/r/git/matching-refs/tags/ci%2Fnew"] = "[]"
			err = GuardMac(f, []string{f.repo}, MacPool{Fallback: 3, Repos: []string{"o/r", "o/other"}}, func(Cancellation) {})
			want := 1
			if tc.name == "other UI" {
				want = 0
			}
			if err != nil || len(f.posts) != want || (want == 1 && !strings.Contains(f.posts[0], "/o/r/actions/runs/73/cancel")) {
				t.Fatalf("shared guard: %v, %v", f.posts, err)
			}
		})
	}
}

func TestPRHub212LiveDipAndLinux(t *testing.T) {
	const liveTwo = `{"total_count":2,"runners":[{"id":1,"status":"online","labels":[{"name":"xcode-27"}]},{"id":2,"status":"online","labels":[{"name":"xcode-27"}]}]}`
	for _, tc := range []struct {
		name, pool string
		fallback   int
		permanent  bool
	}{
		{"temporary dip", liveTwo, 3, false},
		{"permanent width", "", 2, true},
		{"live exceeds fallback", pool212, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, tc.pool)
			lanes := []Lane{result.Lanes[1], {File: "linux.yml", Dispatch: true}}
			runs, err := Dispatch(f, f.repo, "ci/new", result.Head, lanes, MacPool{Fallback: tc.fallback}, time.Now, func() {})
			if !strings.Contains(strings.Join(f.posts, " "), "/linux.yml/") || strings.Contains(fmt.Sprint(err), "can never fit") != tc.permanent {
				t.Fatalf("Linux must run, permanent=%t: %v %v %v", tc.permanent, runs, f.posts, err)
			}
			if tc.name == "temporary dip" && (len(runs) != 2 || !runs[0].Waiting || len(f.posts) != 1) {
				t.Fatalf("temporary dip should defer UI: %v, %v", runs, f.posts)
			}
		})
	}
}

func TestPRHub212MissingMember(t *testing.T) {
	f, result := macQueue212(t, "")
	pool := MacPool{Fallback: 3, Repos: []string{"o/r", "o/missing"}}
	_, err := Dispatch(f, f.repo, "ci/new", result.Head, result.Lanes, pool, time.Now, func() {})
	if err == nil || !strings.Contains(err.Error(), "pool member o/missing") || len(f.posts) != 0 {
		t.Fatalf("member failure must be identified before posting: %v, %v", err, f.posts)
	}
	err = GuardMac(f, []string{f.repo}, pool, func(Cancellation) {})
	if err == nil || !strings.Contains(err.Error(), "pool member o/missing") || len(f.posts) != 0 {
		t.Fatalf("guard must identify the failed member and skip cancellation: %v, %v", err, f.posts)
	}
}

const lintIOS212 = `on: [push, workflow_dispatch]
jobs:
  apple-lint:
    uses: org/apple-lint/.github/workflows/lint.yml@v1.2.0
  lint-ios:
    runs-on: ubuntu-24.04
  build-ios:
    runs-on: [self-hosted, xcode-27]
`

func TestPRHub212RemoteWorkflow(t *testing.T) {
	for _, tc := range []struct {
		ref, runner string
		jobs        int
		unresolved  bool
	}{
		{"v1.2.0", "ubuntu-24.04", 0, false},
		{hash("pinned"), "[self-hosted, xcode-27]", 1, false},
		{"v2", "", 0, true},
		{"main", "ubuntu-24.04", 0, true},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			f := newFake("main")
			caller := strings.Split(lintIOS212, "  lint-ios:")[0]
			head := f.commit("ci/new", map[string]string{
				".github/workflows/caller.yml": strings.ReplaceAll(strings.Replace(caller, "v1.2.0", tc.ref, 1), "org/apple-lint", "org/checks"),
			})
			f.runs["repos/org/checks/git/matching-refs/tags/"+tc.ref] = fmt.Sprintf(`[{"ref":"refs/tags/%s"}]`, tc.ref)
			f.runs["repos/org/checks/git/matching-refs/heads/"+tc.ref] = "[]"
			if tc.ref == "main" {
				f.runs["repos/org/checks/git/matching-refs/tags/main"] = "[]"
				f.runs["repos/org/checks/git/matching-refs/heads/main"] = `[{"ref":"refs/heads/main"}]`
			}
			ref := tc.ref
			if !fullSHA.MatchString(ref) {
				ref = "refs%2Ftags%2F" + ref
			}
			path := "repos/org/checks/contents/.github/workflows/lint.yml?ref=" + ref
			key := remoteWorkflow{"org/checks", "lint.yml", tc.ref}.key()
			t.Cleanup(func() { remoteFiles.Delete(key) })
			if tc.runner != "" {
				f.runs[path] = "on: workflow_call\njobs:\n  lint:\n    runs-on: " + tc.runner
			}
			for range 2 {
				result, err := Read(f, f.repo, head, head)
				if err != nil || len(result.Lanes) != 1 {
					t.Fatalf("read: %v, %v", result, err)
				}
				lane := result.Lanes[0]
				if lane.work.jobs != tc.jobs || lane.work.unresolved != tc.unresolved || lane.Mac != (tc.jobs > 0 || tc.unresolved) {
					t.Fatalf("want jobs=%d unresolved=%t, got %+v", tc.jobs, tc.unresolved, lane)
				}
			}
			if !tc.unresolved && strings.Count(strings.Join(f.gets, "\n"), path) != 1 {
				t.Fatalf("expected one fetch of %s", path)
			}
			if tc.ref == "main" && slices.Contains(f.gets, path) {
				t.Fatal("read a moving branch")
			}
			if tc.ref == "v2" && !slices.Contains(f.gets, path) {
				t.Fatal("missing callee was never requested")
			}
		})
	}
}

func TestPRHub212RemoteLocalCalls(t *testing.T) {
	f := newFake("main")
	ref := hash("nested")
	parent := "org/nested/.github/workflows/parent.yml@" + ref
	files := map[string]string{
		"caller.yml": "jobs:\n  call:\n    uses: " + parent + "\n    strategy: {matrix: {device: [phone, tablet]}}",
		"child.yml":  "jobs:\n  lint:\n    runs-on: ubuntu-24.04",
	}
	base := "repos/org/nested/contents/.github/workflows/"
	f.runs[base+"parent.yml?ref="+ref] = "jobs:\n  call:\n    uses: ./.github/workflows/child.yml"
	f.runs[base+"child.yml?ref="+ref] = macWorkflow106
	work, err := needsMac(files, "caller.yml", f)
	if err != nil || work.jobs != 2 || work.unresolved {
		t.Fatalf("remote local call should use its own child twice: %+v, %v", work, err)
	}
	cycle := hash("cycle")
	f.runs[base+"parent.yml?ref="+cycle] = "jobs:\n  call:\n    uses: ./.github/workflows/parent.yml"
	files["caller.yml"] = strings.Replace(files["caller.yml"], ref, cycle, 1)
	if _, err := needsMac(files, "caller.yml", f); err == nil || !strings.Contains(err.Error(), "recursive reusable workflow") {
		t.Fatalf("want cycle error, got %v", err)
	}
}

const appleLint212 = `on:
  workflow_call:
    inputs:
      runs-on:
        type: string
        default: '"ubuntu-24.04"'
jobs:
  lint:
    runs-on: ${{ fromJSON(inputs.runs-on) }}
`

func TestPRHub212LintIOSSharesPool(t *testing.T) {
	f, _ := macQueue212(t, pool212)
	head := f.commit("ci/new", map[string]string{
		".github/workflows/lint-ios.yml":      lintIOS212,
		".github/workflows/test-unit-ios.yml": macWorkflow106,
	})
	f.runs["repos/org/apple-lint/git/matching-refs/tags/v1.2.0"] = `[{"ref":"refs/tags/v1.2.0"}]`
	f.runs["repos/org/apple-lint/git/matching-refs/heads/v1.2.0"] = "[]"
	f.runs["repos/org/apple-lint/contents/.github/workflows/lint.yml?ref=refs%2Ftags%2Fv1.2.0"] = appleLint212
	result, err := Read(f, f.repo, head, head)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := Dispatch(f, f.repo, "ci/new", head, result.Lanes, MacPool{Fallback: 3}, time.Now, func() {})
	if err != nil || len(f.posts) != 2 {
		t.Fatalf("want both lanes admitted, got %v, posts %v, err %v", runs, f.posts, err)
	}
	for _, input := range []string{`'["self-hosted","xcode-27"]'`, "${{ inputs.runner }}"} {
		caller := strings.Replace(lintIOS212, "  lint-ios:", "    with:\n      runs-on: "+input+"\n  lint-ios:", 1)
		head := f.commit("ci/override", map[string]string{".github/workflows/lint-ios.yml": caller})
		result, err := Read(f, f.repo, head, head)
		if err != nil {
			t.Fatal(err)
		}
		work := result.Lanes[0].work
		if work.unresolved != strings.Contains(input, "${{") || work.reservation(2) != 2 {
			t.Errorf("override %s: %+v", input, work)
		}
	}
}

func TestPRHub212UnresolvedWidthReservesPool(t *testing.T) {
	f, result := macQueue212(t, pool212)
	f.runs["repos/o/r/contents/.github/workflows/lint-ios.yml?ref="+result.Head] = strings.Replace(lintIOS212, "v1.2.0", "main", 1)
	f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":"workflow_dispatch","head_branch":"ci/other","head_sha":%q,"path":".github/workflows/lint-ios.yml","status":"in_progress","created_at":"2026-01-01T00:00:00Z"}]}`, result.Head)
	for _, tc := range []struct {
		jobs string
		want int
	}{
		{`[]`, 2},
		{`[{"status":"queued","labels":["self-hosted","Xcode-27"]},{"status":"completed","labels":["xcode-27"]}]`, 2},
		{`[{"status":"completed","labels":["xcode-27"]},{"status":"in_progress","labels":["ubuntu-24.04"]}]`, 2},
	} {
		f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = fmt.Sprintf(`{"total_count":%d,"jobs":%s}`, strings.Count(tc.jobs, "status"), tc.jobs)
		budget, err := readMacBudget(f, f.repo, MacPool{Fallback: 3}, false)
		if err != nil || budget.usage().jobs != tc.want {
			t.Errorf("jobs %s: want %d slots, got %+v, %v", tc.jobs, tc.want, budget.usage(), err)
		}
		if tc.jobs == "[]" {
			runs, err := Dispatch(f, f.repo, "ci/new", result.Head, result.Lanes[:1], MacPool{Fallback: 3}, time.Now, func() {})
			if err == nil || len(runs) != 1 || !runs[0].Waiting || !strings.Contains(runs[0].Reason, "run 42 lint-ios.yml counts 2 (unresolved remote callee)") {
				t.Errorf("expected the blocking run and reservation: %v, %v", runs, err)
			}
		}
	}
}

func TestPRHub212DynamicWidthAfterPrerequisite(t *testing.T) {
	for _, tc := range []struct {
		name, workflow, jobs string
	}{
		{"dynamic runs-on", "jobs:\n  check:\n    runs-on: ubuntu-24.04\n  build:\n    needs: check\n    runs-on: ${{ inputs.runner }}", `[{"status":"in_progress","labels":["ubuntu-24.04"]}]`},
		{"dynamic matrix", strings.Replace(ui212, "[phone, tablet]", "${{ fromJSON(inputs.devices) }}", 1), `[{"status":"in_progress","labels":["xcode-27"]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, pool212)
			f.runs["repos/o/r/contents/.github/workflows/lint-ios.yml?ref="+result.Head] = tc.workflow
			f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":"workflow_dispatch","head_branch":"ci/other","head_sha":%q,"path":".github/workflows/lint-ios.yml","status":"in_progress","created_at":"2026-01-01T00:00:00Z"}]}`, result.Head)
			f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"jobs":%s}`, tc.jobs)
			budget, err := readMacBudget(f, f.repo, MacPool{Fallback: 3}, false)
			if err != nil || budget.usage().jobs != 2 {
				t.Fatalf("expected all P-1 slots reserved, got %+v, %v", budget.usage(), err)
			}
		})
	}
}

func TestPRHub212PoolJobLabelsAndStates(t *testing.T) {
	const pool = `{"total_count":3,"runners":[
		{"id":1,"status":"online","labels":[{"name":"xcode-27"},{"name":"self-hosted"},{"name":"macOS"},{"name":"arm64"}]},
		{"id":2,"status":"online","labels":[{"name":"xcode-27"},{"name":"self-hosted"},{"name":"macOS"},{"name":"intel"}]},
		{"id":3,"status":"online","labels":[{"name":"xcode-27"},{"name":"custom"}]}
	]}`
	for _, tc := range []struct {
		name, pool, jobs string
		want             int
	}{
		{"subset", pool, `[{"status":"queued","labels":["self-hosted","macos"]}]`, 1},
		{"custom label", pool, `[{"status":"in_progress","labels":["custom"]}]`, 1},
		{"labels split across runners", pool, `[{"status":"queued","labels":["macOS","custom"]}]`, 0},
		{"non-pool labels", pool, `[{"status":"queued","labels":["ubuntu-24.04"]}]`, 0},
		{"fallback Mac label", "", `[{"status":"queued","labels":["self-hosted","macOS"]}]`, 1},
		{"waiting approval", pool, `[{"status":"waiting","labels":["xcode-27"]}]`, 1},
		{"pending", pool, `[{"status":"pending","labels":["xcode-27"]}]`, 1},
		{"requested", pool, `[{"status":"requested","labels":["xcode-27"]}]`, 1},
		{"completed subset", pool, `[{"status":"completed","labels":["self-hosted","MACOS"]}]`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, result := macQueue212(t, tc.pool)
			path := "repos/o/r/contents/.github/workflows/lint-ios.yml?ref=" + result.Head
			if tc.name != "completed subset" {
				f.runs[path] = "jobs:\n  check:\n    runs-on: ubuntu-24.04"
			}
			f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":"workflow_dispatch","head_branch":"ci/other","head_sha":%q,"path":".github/workflows/lint-ios.yml","status":"in_progress","created_at":"2026-01-01T00:00:00Z"}]}`, result.Head)
			f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"jobs":%s}`, tc.jobs)
			budget, err := readMacBudget(f, f.repo, MacPool{Fallback: 3}, false)
			if err != nil || budget.usage().jobs != tc.want {
				t.Fatalf("want %d slots, got %+v, %v", tc.want, budget.usage(), err)
			}
		})
	}
}

func TestPRHub212MalformedCalleeAndFailedReads(t *testing.T) {
	f := newFake("main")
	ref := hash("malformed")
	path := "repos/org/checks/contents/.github/workflows/lint.yml?ref=" + ref
	f.runs[path] = "jobs: ["
	caller := "on: [push, workflow_dispatch]\njobs:\n  lint:\n    uses: org/checks/.github/workflows/lint.yml@"
	head := f.commit("ci/new", map[string]string{
		".github/workflows/broken.yml":  caller + ref,
		".github/workflows/missing.yml": caller + hash("missing"),
		".github/workflows/linux.yml":   "on: push\njobs:\n  check:\n    runs-on: ubuntu-24.04",
	})
	result, err := Read(f, f.repo, head, head)
	if err != nil || len(result.Lanes) != 3 || !result.Lanes[0].work.unresolved || result.Lanes[1].Mac || !result.Lanes[2].work.unresolved {
		t.Fatalf("want only broken and missing unresolved: %+v, %v", result.Lanes, err)
	}
	missing := strings.Replace(path, ref, hash("missing"), 1)
	if strings.Count(strings.Join(f.gets, "\n"), missing) != 1 {
		t.Fatalf("expected one failed fetch in a pass, got %v", f.gets)
	}
}

func TestPRHub212OnePoolScanPerTick(t *testing.T) {
	f, result := macQueue212(t, pool212)
	members := []string{"o/r", "o/a", "o/b", "o/c"}
	for _, repo := range members[1:] {
		f.runs["repos/"+repo] = `{"default_branch":"main"}`
		for _, status := range []string{"queued", "waiting", "requested", "pending", "in_progress"} {
			f.runs["repos/"+repo+"/actions/runs?status="+status+"&per_page=100&page=1"] = `{"total_count":0,"workflow_runs":[]}`
		}
	}
	for _, guarded := range [][]string{members[:1], members} {
		f.gets = nil
		active, err := PollMac(f, guarded, MacPool{Fallback: 3, Repos: members}, func(Cancellation) {})
		if err != nil || active || len(f.gets) != 20 || len(f.posts) != 0 {
			t.Fatalf("%d guarded repos: want 20 GitHub GETs and no POSTs, got %d %v %v", len(guarded), len(f.gets), f.posts, err)
		}
		t.Logf("%d guarded repos: %d GETs per tick", len(guarded), len(f.gets))
	}

	f.runs["repos/o/r/actions/runs?status=in_progress&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":"workflow_dispatch","head_branch":"ci/other","head_sha":%q,"path":".github/workflows/test-unit-ios.yml","status":"in_progress","created_at":"2026-01-01T00:00:00Z"}]}`, result.Head)
	f.runs["repos/o/r/actions/runs/42/jobs?per_page=100&page=1"] = `{"total_count":1,"jobs":[{"status":"in_progress","labels":["xcode-27"]}]}`
	f.gets = nil
	active, err := PollMac(f, members[:1], MacPool{Fallback: 3, Repos: members}, func(Cancellation) {})
	t.Logf("one active builder: %d GETs per tick", len(f.gets))
	if err != nil || !active || len(f.gets) != 24 || len(f.posts) != 0 {
		t.Fatalf("want 24 GETs and no POSTs, got %d %v %v", len(f.gets), f.posts, err)
	}
}
