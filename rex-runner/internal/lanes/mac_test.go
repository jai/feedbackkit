package lanes

import (
	"fmt"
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
		{"queued builder", "queued", "workflow_dispatch", "ci/other", "xcode-27", "run 42"},
		{"running builder", "in_progress", "workflow_dispatch", "feature", "macos-latest", "run 42"},
		{"waiting release", "waiting", "push", "rc-ios-v1", "macos-15", "run 42"},
		{"queued release", "queued", "push", "release-v1", "xcode-27", "run 42"},
		{"main dispatch", "queued", "workflow_dispatch", "main", "xcode-27", ""},
		{"main push", "queued", "push", "main", "xcode-27", ""},
		{"Linux builder", "queued", "workflow_dispatch", "ci/other", "ubuntu-latest", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake("main")
			base := f.commit("main", map[string]string{".github/workflows/check.yml": macWorkflow212})
			head := f.commit("ci/new", map[string]string{".github/workflows/check.yml": macWorkflow212, "file": "change"}, base)
			other := f.commit(tc.ref, map[string]string{".github/workflows/other.yml": "on: push\njobs:\n  check:\n    runs-on: " + tc.runner})
			f.runs["repos/o/r/actions/runs?status="+tc.status+"&per_page=100&page=1"] = fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":42,"event":%q,"head_branch":%q,"head_sha":%q,"path":".github/workflows/other.yml","status":%q,"created_at":"2026-01-01T00:00:00Z"}]}`, tc.event, tc.ref, other, tc.status)
			for _, status := range []string{"queued", "waiting", "in_progress"} {
				path := "repos/o/r/actions/runs?status="+status+"&per_page=100&page=1"
				if f.runs[path] == "" {
					f.runs[path] = `{"total_count":0,"workflow_runs":[]}`
				}
			}
			f.postResp = func(string, []byte) ([]byte, error) {
				return []byte(`{"workflow_run_id":99}`), nil
			}
			result, err := Read(f, f.repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Dispatch(f, f.repo, "ci/new", head, result.Lanes, time.Now, func(){})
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
