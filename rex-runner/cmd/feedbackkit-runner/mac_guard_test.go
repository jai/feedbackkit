package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func TestFeedbackKit106GuardOptIn(t *testing.T) {
	repos, err := macGuardRepos("")
	if err != nil || len(repos) != 0 {
		t.Fatalf("default guard must be off: %v %v", repos, err)
	}
	repos, err = macGuardRepos("org/one, org/two,org/one")
	if err != nil || !slices.Equal(repos, []string{"org/one", "org/two"}) {
		t.Fatalf("unexpected guard scope: %v %v", repos, err)
	}
	if _, err := macGuardRepos("org/one,*"); err == nil {
		t.Fatal("wildcard must not enable cancellation")
	}
}

func TestFeedbackKit106NoticeWaitsForTheRightBuilder(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir()}
	m := state.RunManifest{Dir: t.TempDir(), ChatID: "builder", Repo: "org/app", Branch: "builder", Status: state.StatusActive, RexSessionID: "sess-1", RexBlockID: "blk-main"}
	if err := state.Save(m); err != nil {
		t.Fatal(err)
	}
	other := m
	other.Dir = t.TempDir()
	other.Repo = "org/other"
	c := lanes.Cancellation{ID: 42, Branch: "ci/builder-head", Reason: "release run 17 is queued"}
	if err := queueMacNotice(cfg, []state.RunManifest{other, m}, m.Repo, c); err != nil {
		t.Fatal(err)
	}
	if pendingCount(t, macNoticeQueue(other)) != 0 || pendingCount(t, macNoticeQueue(m)) != 1 {
		t.Fatal("notice must go to the matching builder only")
	}
	pane := &deliveryRex{foreground: claudeFG, lastExit: "null", status: []rex.ProgramStatusRecord{{ID: "agent", State: "working"}}}
	ctx := context.Background()
	if err := drainMacNotices(ctx, cfg, pane.client(), m); err != nil {
		t.Fatal(err)
	}
	if pane.enters != 0 || pendingCount(t, macNoticeQueue(m)) != 1 {
		t.Fatal("busy builder must keep the notice queued")
	}
	pane.status = nil
	pane.onSend = func() {
		pane.status = []rex.ProgramStatusRecord{{ID: "agent", State: "working", UpdatedAt: deliveryNow().Add(time.Second)}}
	}
	if err := drainMacNotices(ctx, cfg, pane.client(), m); err != nil {
		t.Fatal(err)
	}
	if pane.enters != 1 || len(pane.sends) != 1 || !strings.Contains(pane.sends[0], "run 42") || !strings.Contains(pane.sends[0], c.Reason) {
		t.Fatalf("missing builder notice: %v", pane.sends)
	}
}

func TestPRHub212PoolFlags(t *testing.T) {
	if _, err := parseMacPool(1, defaultMacPoolRepos); err == nil || !strings.Contains(err.Error(), "at least 2") {
		t.Fatalf("expected clear error for a one-runner pool: %v", err)
	}
	pool, err := parseMacPool(4, "org/one, org/two, ORG/one")
	if err != nil || pool.Fallback != 4 || !slices.Equal(pool.Repos, []string{"org/one", "org/two"}) {
		t.Fatalf("unexpected pool configuration: %+v, %v", pool, err)
	}
}

func TestPRHub212PoolClients(t *testing.T) {
	old := newLanesAPI
	t.Cleanup(func() { newLanesAPI = old })
	var opened []string
	newLanesAPI = func(_ context.Context, repo string) lanes.API {
		opened = append(opened, repo)
		return mapAPI{"repos/" + repo: repo}
	}
	api := &poolAPI{ctx: context.Background(), clients: make(map[string]lanes.API)}
	for _, repo := range []string{"org/one", "org/two", "org/one"} {
		raw, err := api.Get("repos/"+repo, "")
		if err != nil || string(raw) != repo {
			t.Fatalf("unexpected response for %s: %s %v", repo, raw, err)
		}
	}
	if !slices.Equal(opened, []string{"org/one", "org/two"}) {
		t.Fatalf("expected one client per repository: %v", opened)
	}
}

func TestPRHub212GuardBackoff(t *testing.T) {
	var schedule guardSchedule
	for _, step := range []struct {
		active bool
		want   time.Duration
	}{
		{false, time.Minute}, {false, 2 * time.Minute}, {false, 2 * time.Minute},
		{false, 2 * time.Minute}, {true, time.Minute}, {false, time.Minute}, {false, 2 * time.Minute},
	} {
		if got := schedule.next(step.active); got != step.want {
			t.Fatalf("active=%t: delay %v, want %v", step.active, got, step.want)
		}
	}
}

func TestPRHub212GuardConditionalLists(t *testing.T) {
	const empty = `{"total_count":0,"workflow_runs":[]}`
	const changed = `{"total_count":1,"workflow_runs":[{"id":42}]}`
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := "test"
		if calls >= 2 {
			token = "new"
		}
		if r.Header.Get("Authorization") != "Bearer "+token || r.UserAgent() != "feedbackkit-runner" {
			t.Error("missing app authentication or runner user agent")
		}
		status := r.URL.Query().Get("status")
		tag := `W/"` + status + `"`
		body := empty
		calls++
		if calls > 4 && status == "queued" {
			tag = `W/"updated"`
			body = changed
		}
		if match := r.Header.Get("If-None-Match"); match == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		} else if calls > 2 && match != `W/"`+status+`"` {
			t.Errorf("wrong validator: %q", match)
		}
		w.Header().Set("ETag", tag)
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	cache := newGuardLists(server.URL + "/")
	for pass, want := range []int{0, 2, 1, 2} {
		token := "test"
		if pass > 0 {
			token = "new"
		}
		api := &poolAPI{ctx: context.Background(), clients: map[string]lanes.API{"o/r": &ghLanesAPI{tok: token}}, lists: cache}
		for _, status := range []string{"queued", "waiting"} {
			path := "repos/o/r/actions/runs?status=" + status + "&per_page=100&page=1"
			got, err := api.Get(path, "")
			body := empty
			if pass >= 2 && status == "queued" {
				body = changed
			}
			if err != nil || string(got) != body {
				t.Fatalf("pass %d: %s, %v", pass, got, err)
			}
		}
		if api.gets != 2 || api.unchanged != want {
			t.Fatalf("pass %d: %d GETs, %d unchanged", pass, api.gets, api.unchanged)
		}
	}
}

func TestPRHub212GuardPollSchedule(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const repo = "o/r"
	old := newLanesAPI
	t.Cleanup(func() { newLanesAPI = old; lanesTokens.Delete(repo) })
	newLanesAPI = func(ctx context.Context, repo string) lanes.API {
		return &ghLanesAPI{ctx: ctx, repo: repo, tok: "test"}
	}
	for _, tc := range []struct {
		name                      string
		status                    int
		remaining, retry, message string
		wait                      time.Duration
	}{
		{"idle", 200, "", "", "", 0},
		{"expired token", 401, "", "", "Bad credentials", 0},
		{"permission denied", 403, "45", "", "Resource not accessible by integration", 0},
		{"primary limit", 403, "0", "", "API rate limit exceeded", 10 * time.Minute},
		{"primary limit on 429", 429, "0", "", "API rate limit exceeded", 10 * time.Minute},
		{"short retry", 429, "45", "30", "secondary rate limit", 30 * time.Second},
		{"secondary 403", 403, "45", "90", "secondary rate limit", 90 * time.Second},
		{"secondary without retry", 429, "45", "", "secondary rate limit", time.Minute},
		{"secondary 403 without retry", 403, "45", "", "secondary rate limit", time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lanesTokens.Store(repo, cachedLanesToken{value: "test", until: time.Now().Add(time.Hour)})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.remaining != "" {
					w.Header().Set("X-RateLimit-Remaining", tc.remaining)
					w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(10*time.Minute).Unix()))
				}
				if tc.retry != "" {
					w.Header().Set("Retry-After", tc.retry)
				}
				w.WriteHeader(tc.status)
				if tc.status == 200 {
					fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
					return
				}
				fmt.Fprintf(w, `{"message":%q}`, tc.message)
			}))
			defer server.Close()
			s := guardSchedule{lists: newGuardLists(server.URL + "/")}
			poll := func() { s.poll(context.Background(), config.Config{}, nil, []string{repo}, lanes.MacPool{Fallback: 3}) }
			poll()
			switch tc.status {
			case 200:
				if s.skip != 0 || !s.due() {
					t.Fatal("first idle pass should wait one tick")
				}
				poll()
				if s.skip != 1 || s.due() || !s.due() {
					t.Fatal("two-minute delay should skip exactly one tick")
				}
			case 401:
				if _, ok := lanesTokens.Load(repo); ok {
					t.Fatal("expired token retained")
				}
				if !s.due() {
					t.Fatal("retry with a new token next minute")
				}
			default:
				if tc.wait == 0 {
					if !s.retryAt.IsZero() || !s.due() {
						t.Fatal("permission failure should retry on the next tick")
					}
					return
				}
				if wait := time.Until(s.retryAt); wait < tc.wait-2*time.Second || wait > tc.wait {
					t.Fatalf("wait %s, want %s", wait, tc.wait)
				}
				if s.due() || s.due() {
					t.Fatal("polling during GitHub cooldown")
				}
				s.retryAt = time.Now().Add(-time.Second)
				if !s.due() {
					t.Fatal("polling did not resume after cooldown")
				}
			}
		})
	}
}

func TestPRHub212GuardFreshCancellation(t *testing.T) {
	const sha = "1234567890123456789012345678901234567890"
	const run = `{"id":42,"event":"workflow_dispatch","head_branch":"ci/new","head_sha":"` + sha + `","path":".github/workflows/check.yml","status":"queued","created_at":"2026-01-01T00:00:00Z"}`
	for _, change := range []string{"run", "job", "none", "new job list"} {
		t.Run(change, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"queue"`)
				if change == "new job list" && r.URL.Path == "/repos/o/r/actions/runs/42/jobs" && r.Header.Get("If-None-Match") == `"queue"` {
					w.Header().Set("ETag", `"started"`)
					fmt.Fprint(w, `{"total_count":2,"jobs":[{"status":"completed","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]}`)
				} else if r.Header.Get("If-None-Match") != "" {
					w.WriteHeader(http.StatusNotModified)
				} else if r.URL.Path == "/repos/o/r/actions/runs/42/jobs" {
					fmt.Fprint(w, `{"total_count":2,"jobs":[{"status":"queued","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]}`)
				} else if r.URL.Query().Get("status") == "queued" {
					fmt.Fprint(w, `{"total_count":1,"workflow_runs":[`+run+`]}`)
				} else {
					fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
				}
			}))
			defer server.Close()
			api := &guardFixture{ghLanesAPI: ghLanesAPI{tok: "test"}, change: change}
			cache := newGuardLists(server.URL + "/")
			for pass := 0; pass < 2; pass++ {
				pool := &poolAPI{ctx: context.Background(), clients: map[string]lanes.API{"o/r": api}, lists: cache}
				err := lanes.GuardMac(pool, []string{"o/r"}, lanes.MacPool{Fallback: 2}, func(lanes.Cancellation) {})
				if err != nil {
					t.Fatal(err)
				}
				wantUnchanged := 6
				if change == "new job list" {
					wantUnchanged = 5
				}
				if pass == 1 && pool.unchanged != wantUnchanged {
					t.Fatal("expected revalidated queue and jobs")
				}
			}
			want := 1
			if change == "none" {
				want = 2
			}
			wantRuns, wantJobs := 2, 2
			if change == "new job list" {
				wantRuns, wantJobs = 1, 1
			} else if change == "run" {
				wantJobs = 1
			}
			if api.posts != want || api.runs != wantRuns || api.jobs != wantJobs {
				t.Fatalf("cancels=%d run reads=%d job reads=%d", api.posts, api.runs, api.jobs)
			}
		})
	}
}

type guardFixture struct {
	ghLanesAPI
	change            string
	posts, runs, jobs int
}

func (a *guardFixture) Get(path, accept string) ([]byte, error) {
	switch path {
	case "repos/o/r":
		return []byte(`{"default_branch":"main"}`), nil
	case "repos/o/r/actions/runners?per_page=100&page=1":
		return []byte(`{"total_count":0,"runners":[]}`), nil
	case "repos/o/r/contents/.github/workflows/check.yml?ref=1234567890123456789012345678901234567890":
		return []byte("on: workflow_dispatch\njobs:\n  test:\n    runs-on: [self-hosted, xcode-27]\n    strategy:\n      matrix:\n        device: [one, two]\n"), nil
	case "repos/o/r/git/matching-refs/heads/ci%2Fnew":
		return []byte(`[{"ref":"refs/heads/ci/new"}]`), nil
	case "repos/o/r/git/matching-refs/tags/ci%2Fnew":
		return []byte("[]"), nil
	case "repos/o/r/actions/runs/42":
		a.runs++
		status := "queued"
		if a.change == "run" && a.runs == 2 {
			status = "in_progress"
		}
		return []byte(`{"id":42,"event":"workflow_dispatch","head_branch":"ci/new","head_sha":"1234567890123456789012345678901234567890","status":"` + status + `"}`), nil
	case "repos/o/r/actions/runs/42/jobs?per_page=100&page=1":
		a.jobs++
		status := "queued"
		if a.change == "job" && a.jobs == 2 {
			status = "in_progress"
		}
		return []byte(`{"total_count":2,"jobs":[{"status":"` + status + `","labels":["xcode-27"]},{"status":"queued","labels":["xcode-27"]}]}`), nil
	}
	return nil, fmt.Errorf("unexpected GET %s", path)
}
func (a *guardFixture) Post(path string, body []byte) ([]byte, error) {
	a.posts++
	return nil, nil
}
