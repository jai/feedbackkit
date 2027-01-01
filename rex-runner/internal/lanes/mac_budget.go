package lanes

import (
	"fmt"
	"log"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

type runStatus string

const (
	queued       runStatus = "queued"
	waiting      runStatus = "waiting"
	requested    runStatus = "requested"
	pending      runStatus = "pending"
	inProgress   runStatus = "in_progress"
	completedJob runStatus = "completed"
)

type runEvent string

const (
	dispatchEvent runEvent = "workflow_dispatch"
	pushEvent     runEvent = "push"
	releaseEvent  runEvent = "release"
)

type activeRun struct {
	unresolved    bool
	remoteUnknown bool
	repo          string
	ui            bool
	mac           macRequirement
	jobs          int
	ID            int64     `json:"id"`
	Event         runEvent  `json:"event"`
	Status        runStatus `json:"status"`
	Branch        string    `json:"head_branch"`
	SHA           string    `json:"head_sha"`
	Path          string    `json:"path"`
	Created       time.Time `json:"created_at"`
}

var releaseTag = regexp.MustCompile(`^(rc-|release[-/]|v[0-9]|[a-z][a-z0-9-]*-v[0-9]|[0-9]+\.[0-9]+)`)

func (r activeRun) builder(defaultBranch string) bool {
	return r.Event == dispatchEvent && r.Branch != "" && r.Branch != "main" && r.Branch != defaultBranch &&
		!strings.HasPrefix(r.Branch, "refs/tags/")
}

func (r activeRun) release() bool {
	return r.Event == releaseEvent || r.Event == pushEvent && releaseTag.MatchString(strings.TrimPrefix(r.Branch, "refs/tags/"))
}

func (r activeRun) description() string {
	return fmt.Sprintf("run %d (%s, %s, %s, %s)", r.ID, r.repo, r.Branch, r.Path, r.Status)
}

type macBudget struct {
	runners       []runnerLabels
	defaultBranch string
	builders      []activeRun
	release       *activeRun
	capacity      int
	maximum       int
}

func uiLane(file string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimPrefix(file, ".github/workflows/")), "test-ui-")
}

type macUsage struct {
	ui, jobs int
}

func (b macBudget) count(ui bool, jobs int) macUsage {
	if ui {
		return macUsage{ui: 1, jobs: jobs}
	}
	return macUsage{jobs: jobs}
}

func (r activeRun) reservationReason() string {
	file := strings.TrimPrefix(r.Path, ".github/workflows/")
	reason := fmt.Sprintf("run %d %s counts %d", r.ID, file, r.jobs)
	if r.remoteUnknown {
		reason += " (unresolved remote callee)"
	} else if r.unresolved {
		reason += " (unresolved width)"
	}
	return reason
}

func (u *macUsage) add(run macUsage) {
	u.ui += run.ui
	u.jobs += run.jobs
}

func (b macBudget) usage() macUsage {
	var used macUsage
	for _, r := range b.builders {
		used.add(b.count(r.ui, r.jobs))
	}
	return used
}

func (b macBudget) excess(used macUsage, ui bool) string {
	switch {
	case b.release != nil:
		return "release needs a Mac: " + b.release.description()
	case used.ui > 1 && ui:
		return "only one builder UI run allowed"
	case used.jobs > b.capacity:
		return fmt.Sprintf("builder Mac jobs exceed the %d slots available after reserving one for releases", b.capacity)
	}
	return ""
}

// Reserve capacity before the first POST. A second lane in this batch
// must count the first even if GitHub hasn't exposed the new run yet.
func planMacDispatch(api API, repo, ref string, found []Lane, pool MacPool) (map[string]Run, error) {
	waiting := make(map[string]Run)
	var mac []Lane
	for _, lane := range found {
		if lane.Mac {
			mac = append(mac, lane)
		}
	}
	if len(mac) == 0 {
		return waiting, nil
	}
	// Keep the original single-lane behavior for protected branches.
	protected := func() map[string]Run {
		for _, lane := range mac[1:] {
			waiting[lane.File] = Run{File: lane.File, Waiting: true, Reason: "only one Mac lane per batch on the default branch"}
		}
		return waiting
	}
	if ref == "main" {
		return protected(), nil
	}
	budget, err := readMacBudget(api, repo, pool, false)
	if err != nil {
		for _, lane := range mac {
			waiting[lane.File] = Run{File: lane.File, Error: fmt.Sprintf("cannot verify Mac budget in %s: %v", repo, err)}
		}
		return waiting, nil
	}
	if ref == budget.defaultBranch {
		return protected(), nil
	}
	used := budget.usage()
	var reasons, admitted []string
	var permanent bool
	for _, lane := range mac {
		next := used
		ui := lane.work.ui || uiLane(lane.File)
		if lane.work.jobs > budget.maximum && budget.release == nil {
			permanent = true
			waiting[lane.File] = Run{File: lane.File, Error: fmt.Sprintf("needs %d Mac jobs; budget P-1=%d; can never fit", lane.work.jobs, budget.maximum)}
			continue
		}
		width := max(1, lane.work.reservation(budget.capacity))
		next.add(budget.count(ui, width))
		if blocked := budget.excess(next, ui); blocked != "" {
			if budget.release == nil {
				for _, r := range budget.builders {
					if next.ui <= 1 || !ui || r.ui {
						blocked += "; " + r.reservationReason()
					}
				}
				for _, earlier := range admitted {
					blocked += "; " + earlier
				}
				if lane.work.remoteUnknown {
					blocked += "; unresolved remote callee"
				}
			}
			reasons = append(reasons, lane.File+": "+blocked)
			waiting[lane.File] = Run{File: lane.File, Waiting: true, Reason: blocked}
			continue
		}
		earlier := fmt.Sprintf("%s counts %d", lane.File, width)
		if lane.work.remoteUnknown {
			earlier += " (unresolved remote callee)"
		}
		admitted = append(admitted, earlier)
		used = next
	}
	if len(waiting) == len(found) && !permanent && len(reasons) > 0 {
		return waiting, fmt.Errorf("nothing was started: waiting for Mac slot in %s: %s", repo, strings.Join(reasons, "; "))
	}
	return waiting, nil
}

func readMacBudget(api API, repo string, pool MacPool, guard bool) (macBudget, error) {
	var budget macBudget
	reader := newRemoteReader(api)
	if !guard {
		budget.loadPool(api, repo, pool.Fallback, false)
	}
	seen := map[string]bool{}
	for _, member := range append([]string{repo}, pool.Repos...) {
		key := strings.ToLower(member)
		if seen[key] {
			continue
		}
		seen[key] = true
		runs, err := listMacCandidates(api, member)
		if err != nil {
			return macBudget{}, fmt.Errorf("pool member %s: %w", member, err)
		}
		// Dispatch always needs the default branch. An idle guard only
		// needs the complete status lists, including older reruns.
		if guard && len(runs) == 0 {
			continue
		}
		if guard && budget.defaultBranch == "" {
			budget.loadPool(api, repo, pool.Fallback, true)
		}
		if err := budget.readRepo(reader, member, runs); err != nil {
			return macBudget{}, fmt.Errorf("pool member %s: %w", member, err)
		}
	}
	return budget, nil
}

func listMacCandidates(api API, repo string) ([]activeRun, error) {
	var candidates []activeRun
	// Read the earliest states first, in the order a run moves through them
	// (requested, then queued). A run that moves on between lists still
	// consumes one slot, and the guard checks its current state again.
	for _, status := range []runStatus{requested, queued, waiting, pending, inProgress} {
		read := 0
		for page := 1; ; page++ {
			var list struct {
				Total int         `json:"total_count"`
				Runs  []activeRun `json:"workflow_runs"`
			}
			path := fmt.Sprintf("repos/%s/actions/runs?status=%s&per_page=100&page=%d", repo, status, page)
			if err := getJSON(api, path, &list); err != nil {
				return nil, err
			}
			for _, r := range list.Runs {
				if r.builder("") || r.release() {
					candidates = append(candidates, r)
				}
			}
			// A short page is the end. GitHub's total_count for a status-filtered list lags while runs change
			// state, so it cannot say the list is complete.
			read += len(list.Runs)
			if len(list.Runs) < 100 {
				// Leave a trace of the lag without acting on it.
				if list.Total > read {
					log.Printf("Mac budget: %s: %s runs: total_count %d, %d listed; reading the list as complete", repo, status, list.Total, read)
				}
				break
			}
			if page >= 10 {
				return nil, fmt.Errorf("incomplete %s run listing for %s: more than 1,000 runs", status, repo)
			}
		}
	}
	return candidates, nil
}

func (budget *macBudget) readRepo(reader *remoteReader, repo string, runs []activeRun) error {
	api := reader.api
	var info struct {
		Default string `json:"default_branch"`
	}
	if err := getJSON(api, "repos/"+repo, &info); err != nil {
		return err
	}
	if info.Default == "" {
		return fmt.Errorf("%s has no default branch", repo)
	}
	if budget.defaultBranch == "" {
		budget.defaultBranch = info.Default
	}
	seen := make(map[int64]bool)
	files := make(map[string]map[string]string)
	for _, r := range runs {
		if seen[r.ID] || (!r.builder(info.Default) && !r.release()) {
			continue
		}
		seen[r.ID] = true
		r.repo = repo
		if r.ID <= 0 || !fullSHA.MatchString(r.SHA) || !workflow.MatchString(r.Path) || r.Created.IsZero() {
			return fmt.Errorf("incomplete workflow run %d", r.ID)
		}
		if files[r.SHA] == nil {
			files[r.SHA] = make(map[string]string)
		}
		mac, err := walkMac(files[r.SHA], strings.TrimPrefix(r.Path, ".github/workflows/"), reader, func(name string) (string, error) {
			raw, err := api.Get("repos/"+repo+"/contents/.github/workflows/"+name+"?ref="+r.SHA, "application/vnd.github.raw+json")
			return string(raw), err
		})
		if err != nil {
			return fmt.Errorf("run %d: %w", r.ID, err)
		}
		if r.builder(info.Default) {
			get := api.Get
			if poll, ok := api.(interface {
				GetJobList(string, string) ([]byte, error)
			}); ok {
				get = poll.GetJobList
			}
			jobs, err := runJobs(get, repo, r.ID)
			if err != nil {
				return err
			}
			r.mac = mac.kind
			r.ui = mac.ui
			r.unresolved = mac.unresolved
			r.remoteUnknown = mac.remoteUnknown
			r.jobs = budget.builderJobs(mac, jobs)
			if r.jobs == 0 {
				continue
			}
			budget.builders = append(budget.builders, r)
			continue
		}
		if mac.kind == noMac {
			continue
		}
		if r.Event == releaseEvent {
			budget.release = &r
			continue
		}
		tag, err := hasRef(api, repo, "tags", strings.TrimPrefix(r.Branch, "refs/tags/"))
		if err != nil {
			return err
		}
		if !tag {
			// A release tag can be removed while its run is queued.
			// Only an existing branch proves this was a branch push.
			branch, err := hasRef(api, repo, "heads", r.Branch)
			if err != nil {
				return err
			}
			if branch {
				continue
			}
		}
		// A release can start its Mac jobs after a Linux prerequisite.
		// Keep the reservation for the entire active run.
		budget.release = &r
	}
	return nil
}

type runJob struct {
	ID          int64     `json:"id"`
	Status      runStatus `json:"status"`
	RunnerGroup string    `json:"runner_group_name"`
	RunnerID    int64     `json:"runner_id"`
	Labels      []string  `json:"labels"`
}

// A prerequisite or an expanding matrix can hide jobs from the API.
// Only a completed pool job discharges a known static reservation.
func (b macBudget) builderJobs(mac macWork, jobs []runJob) int {
	if len(jobs) == 0 && mac.kind != noMac {
		return max(1, mac.reservation(b.capacity))
	}
	var active, completed int
	for _, job := range jobs {
		if !b.matchesPool(job) {
			continue
		}
		switch job.Status {
		case queued, inProgress, waiting, pending, requested:
			active++
		case completedJob:
			completed++
		}
	}
	if mac.unresolved {
		// Listed jobs cannot rule out future work from a dynamic runner,
		// matrix or unreadable callee.
		return max(active, mac.reservation(b.capacity))
	}
	return max(active, mac.jobs-completed)
}

func (job runJob) macRequirement() macRequirement {
	if len(job.Labels) == 0 {
		return unknownMac
	}
	for _, label := range job.Labels {
		if macRunner.MatchString(label) {
			return literalMac
		}
	}
	return noMac
}

func jobMacRequirement(jobs []runJob) macRequirement {
	if len(jobs) == 0 {
		return unknownMac
	}
	result := noMac
	for _, job := range jobs {
		result = max(result, job.macRequirement())
	}
	return result
}

func runJobs(get func(string, string) ([]byte, error), repo string, id int64) ([]runJob, error) {
	var jobs []runJob
	seen := make(map[int64]bool)
	total := -1
	for page := 1; page <= 10; page++ {
		var list struct {
			Total int      `json:"total_count"`
			Jobs  []runJob `json:"jobs"`
		}
		path := fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=100&page=%d", repo, id, page)
		if err := readJSON(get, path, &list); err != nil {
			return nil, err
		}
		if page == 1 {
			total = list.Total
		}
		if list.Total != total {
			break
		}
		for _, job := range list.Jobs {
			if job.ID <= 0 && list.Total > 100 {
				return nil, fmt.Errorf("run %d: missing job ID on paginated listing", id)
			}
			if job.ID != 0 && seen[job.ID] {
				return nil, fmt.Errorf("run %d: duplicate job %d", id, job.ID)
			}
			seen[job.ID] = true
		}
		jobs = append(jobs, list.Jobs...)
		if len(jobs) == list.Total {
			return jobs, nil
		}
		if len(list.Jobs) != 100 {
			break
		}
	}
	return nil, fmt.Errorf("run %d: incomplete job listing", id)
}

// Cancellation is emitted only after GitHub accepts the cancel request.
type Cancellation struct {
	Repo   string
	ID     int64
	Branch string
	Reason string
}

// GuardMac removes the newest excess dispatches. A run already doing work
// consumes the slot regardless of age, even when GitHub calls it queued.
func GuardMac(api API, repos []string, pool MacPool, notify func(Cancellation)) error {
	_, err := PollMac(api, repos, pool, notify)
	return err
}

// PollMac reports whether there is Mac work in the pool, including releases
// and builders in repositories where cancellation is disabled.
func PollMac(api API, repos []string, pool MacPool, notify func(Cancellation)) (bool, error) {
	if len(repos) == 0 {
		return false, nil
	}
	enabled := make(map[string]bool, len(repos))
	for _, repo := range repos {
		enabled[strings.ToLower(repo)] = true
	}
	pool.Repos = append(append([]string(nil), pool.Repos...), repos...)
	budget, err := readMacBudget(api, repos[0], pool, true)
	if err != nil {
		return false, err
	}
	if len(budget.builders) == 0 && budget.release == nil {
		return false, nil
	}
	return true, budget.cancelExcess(api, enabled, notify)
}

func (budget macBudget) cancelExcess(api API, enabled map[string]bool, notify func(Cancellation)) error {
	sort.Slice(budget.builders, func(i, j int) bool {
		a, b := budget.builders[i], budget.builders[j]
		if a.Created.Equal(b.Created) {
			return a.ID < b.ID
		}
		return a.Created.Before(b.Created)
	})
	var reserved macUsage
	var queuedRuns []activeRun
	for _, r := range budget.builders {
		switch r.Status {
		case inProgress:
			reserved.add(budget.count(r.ui, r.jobs))
		default:
			queuedRuns = append(queuedRuns, r)
		}
	}
	// Admit the oldest runs that fit, then cancel rejected runs newest
	// first. A UI duplicate must not displace a short run that fits.
	for len(queuedRuns) > 0 {
		used := reserved
		rejected := make(map[int64]string)
		for _, r := range queuedRuns {
			next := used
			next.add(budget.count(r.ui, r.jobs))
			reason := budget.excess(next, r.ui)
			if budget.release == nil && r.jobs > budget.capacity {
				if r.unresolved && used.jobs == 0 {
					reason = ""
				} else if !r.unresolved {
					reason = fmt.Sprintf("needs %d Mac jobs; budget P-1=%d; can never fit", r.jobs, budget.capacity)
				}
			}
			if reason != "" {
				rejected[r.ID] = reason
				continue
			}
			used = next
		}
		if len(rejected) == 0 {
			break
		}
		for i := len(queuedRuns) - 1; i >= 0; i-- {
			r := queuedRuns[i]
			reason := rejected[r.ID]
			if reason == "" {
				continue
			}
			queuedRuns = append(queuedRuns[:i], queuedRuns[i+1:]...)
			if !enabled[strings.ToLower(r.repo)] {
				continue
			}
			if r.Status != queued {
				log.Printf("Mac guard: %s skipped run %d: %s", r.repo, r.ID, r.Status)
				continue
			}
			outcome, err := cancelQueued(api, r.repo, r)
			if err != nil {
				return fmt.Errorf("%s run %d: %w", r.repo, r.ID, err)
			}
			if outcome == started {
				// A job started after the listing. Replan with its slots held.
				reserved.add(budget.count(r.ui, r.jobs))
				break
			}
			if outcome == cancelled {
				notify(Cancellation{Repo: r.repo, ID: r.ID, Branch: r.Branch, Reason: reason})
			}
		}
	}
	return nil
}

func hasRef(api API, repo, kind, name string) (bool, error) {
	var refs []struct {
		Ref string `json:"ref"`
	}
	path := "repos/" + repo + "/git/matching-refs/" + kind + "/" + url.PathEscape(name)
	if err := getJSON(api, path, &refs); err != nil {
		return false, err
	}
	for _, ref := range refs {
		if ref.Ref == "refs/"+kind+"/"+name {
			return true, nil
		}
	}
	return false, nil
}

type cancelOutcome uint8

const (
	deferred cancelOutcome = iota
	started
	cancelled
)

func cancelQueued(api API, repo string, r activeRun) (cancelOutcome, error) {
	skip := func(reason string, outcome cancelOutcome) (cancelOutcome, error) {
		log.Printf("Mac guard: %s skipped run %d: %s", repo, r.ID, reason)
		return outcome, nil
	}
	// GitHub reports the same head_branch for a branch and a tag with
	// the same name. Skip deleted branches and ambiguous refs.
	branch, err := hasRef(api, repo, "heads", r.Branch)
	if err != nil {
		return deferred, err
	}
	if !branch {
		return skip("no matching branch", deferred)
	}
	tag, err := hasRef(api, repo, "tags", r.Branch)
	if err != nil {
		return deferred, err
	}
	if tag {
		return skip("branch shares a name with a tag", deferred)
	}
	path := fmt.Sprintf("repos/%s/actions/runs/%d", repo, r.ID)
	var current activeRun
	if err := getJSON(api, path, &current); err != nil {
		return deferred, err
	}
	if current.ID != r.ID || current.Event != dispatchEvent || current.Branch != r.Branch || current.SHA != r.SHA {
		return skip("run identity changed", deferred)
	}
	if current.Status == inProgress {
		return skip("run is in progress", started)
	}
	if current.Status != queued {
		return skip("run is now "+string(current.Status), deferred)
	}
	// GitHub can still report queued while a matrix sibling is running.
	// Read every job immediately before the POST. A queued job may have
	// a started_at timestamp even before a runner has accepted it.
	jobs, err := runJobs(api.Get, repo, r.ID)
	if err != nil {
		return deferred, err
	}
	if len(jobs) == 0 {
		return skip("no jobs listed yet", deferred)
	}
	for _, job := range jobs {
		if job.Status != queued || job.RunnerID != 0 {
			return skip("job has started or is assigned", started)
		}
	}
	if r.mac != literalMac && jobMacRequirement(jobs) != literalMac {
		return skip("no confirmed Mac label", deferred)
	}
	_, err = api.Post(path+"/cancel", nil)
	return cancelled, err
}
