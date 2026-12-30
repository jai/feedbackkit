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
	queued     runStatus = "queued"
	waiting    runStatus = "waiting"
	requested  runStatus = "requested"
	pending    runStatus = "pending"
	inProgress runStatus = "in_progress"
)

type runEvent string

const (
	dispatchEvent runEvent = "workflow_dispatch"
	pushEvent     runEvent = "push"
)

type activeRun struct {
	mac     macRequirement
	ID      int64     `json:"id"`
	Event   runEvent  `json:"event"`
	Status  runStatus `json:"status"`
	Branch  string    `json:"head_branch"`
	SHA     string    `json:"head_sha"`
	Path    string    `json:"path"`
	Created time.Time `json:"created_at"`
}

var releaseTag = regexp.MustCompile(`^(rc-|release[-/]|v[0-9]|[a-z][a-z0-9-]*-v[0-9]|[0-9]+\.[0-9]+)`)

func (r activeRun) builder(defaultBranch string) bool {
	return r.Event == dispatchEvent && r.Branch != "" && r.Branch != "main" && r.Branch != defaultBranch &&
		!strings.HasPrefix(r.Branch, "refs/tags/")
}

func (r activeRun) release() bool {
	return r.Event == pushEvent && releaseTag.MatchString(strings.TrimPrefix(r.Branch, "refs/tags/"))
}

func (r activeRun) description() string {
	return fmt.Sprintf("run %d (%s, %s, %s)", r.ID, r.Branch, r.Path, r.Status)
}

type macBudget struct {
	defaultBranch string
	builders      []activeRun
	release       *activeRun
}

func (b macBudget) refusal() string {
	if b.release != nil {
		return "release needs a Mac: " + b.release.description()
	}
	if len(b.builders) > 0 {
		return "one builder Mac run already in flight: " + b.builders[0].description()
	}
	return ""
}

func checkMacDispatch(api API, repo, ref string, found []Lane) error {
	hasMac := false
	for _, lane := range found {
		if lane.Mac {
			hasMac = true
			break
		}
	}
	if !hasMac || ref == "main" {
		return nil
	}
	budget, err := readMacBudget(api, repo)
	if err != nil {
		return fmt.Errorf("nothing was started: cannot verify Mac budget in %s: %w", repo, err)
	}
	if ref == budget.defaultBranch {
		return nil
	}
	if reason := budget.refusal(); reason != "" {
		return fmt.Errorf("nothing was started: Mac budget in %s: %s", repo, reason)
	}
	return nil
}

func readMacBudget(api API, repo string) (macBudget, error) {
	var info struct {
		Default string `json:"default_branch"`
	}
	if err := getJSON(api, "repos/"+repo, &info); err != nil {
		return macBudget{}, err
	}
	if info.Default == "" {
		return macBudget{}, fmt.Errorf("%s has no default branch", repo)
	}
	budget := macBudget{defaultBranch: info.Default}
	seen := make(map[int64]bool)
	files := make(map[string]map[string]string)
	// Read queued first. A run that moves to in_progress between pages still
	// consumes one slot, and the guard checks its current state again.
	for _, status := range []runStatus{queued, waiting, requested, pending, inProgress} {
		for page := 1; ; page++ {
			var list struct {
				Total int         `json:"total_count"`
				Runs  []activeRun `json:"workflow_runs"`
			}
			path := fmt.Sprintf("repos/%s/actions/runs?status=%s&per_page=100&page=%d", repo, status, page)
			if err := getJSON(api, path, &list); err != nil {
				return macBudget{}, err
			}
			for _, r := range list.Runs {
				if seen[r.ID] || (!r.builder(info.Default) && !r.release()) {
					continue
				}
				seen[r.ID] = true
				if r.ID <= 0 || !fullSHA.MatchString(r.SHA) || !workflow.MatchString(r.Path) || r.Created.IsZero() {
					return macBudget{}, fmt.Errorf("incomplete workflow run %d", r.ID)
				}
				if files[r.SHA] == nil {
					files[r.SHA] = make(map[string]string)
				}
				mac, err := needsMac(files[r.SHA], strings.TrimPrefix(r.Path, ".github/workflows/"), func(name string) (string, error) {
					raw, err := api.Get("repos/"+repo+"/contents/.github/workflows/"+name+"?ref="+r.SHA, "application/vnd.github.raw+json")
					return string(raw), err
				})
				if err != nil {
					return macBudget{}, fmt.Errorf("run %d: %w", r.ID, err)
				}
				if mac == unknownMac && r.builder(info.Default) && r.Status == inProgress {
					jobs, err := runJobs(api, repo, r.ID)
					if err != nil {
						return macBudget{}, err
					}
					mac = jobMacRequirement(jobs)
				}
				if mac == noMac {
					continue
				}
				if r.builder(info.Default) {
					r.mac = mac
					budget.builders = append(budget.builders, r)
					continue
				}
				tag, err := hasRef(api, repo, "tags", strings.TrimPrefix(r.Branch, "refs/tags/"))
				if err != nil {
					return macBudget{}, err
				}
				if !tag {
					// A release tag can be removed while its run is queued.
					// Only an existing branch proves this was a branch push.
					branch, err := hasRef(api, repo, "heads", r.Branch)
					if err != nil {
						return macBudget{}, err
					}
					if branch {
						continue
					}
				}
				// A release can start its Mac jobs after a Linux prerequisite.
				// Keep the reservation for the entire active run.
				budget.release = &r
			}
			if (page-1)*100+len(list.Runs) == list.Total && list.Total < 1000 {
				break
			}
			if page >= 10 || len(list.Runs) != 100 {
				return macBudget{}, fmt.Errorf("incomplete %s run listing for %s", status, repo)
			}
		}
	}
	return budget, nil
}

type runJob struct {
	Status   runStatus `json:"status"`
	RunnerID int64     `json:"runner_id"`
	Labels   []string  `json:"labels"`
}

func jobMacRequirement(jobs []runJob) macRequirement {
	if len(jobs) == 0 {
		return unknownMac
	}
	result := noMac
	for _, job := range jobs {
		if len(job.Labels) == 0 {
			result = unknownMac
		}
		for _, label := range job.Labels {
			if macRunner.MatchString(label) {
				return literalMac
			}
		}
	}
	return result
}

func runJobs(api API, repo string, id int64) ([]runJob, error) {
	var jobs []runJob
	for page := 1; page <= 10; page++ {
		var list struct {
			Total int      `json:"total_count"`
			Jobs  []runJob `json:"jobs"`
		}
		path := fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=100&page=%d", repo, id, page)
		if err := getJSON(api, path, &list); err != nil {
			return nil, err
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
	ID     int64
	Branch string
	Reason string
}

// GuardMac removes the newest excess dispatches. A run already doing work
// consumes the slot regardless of age, even when GitHub calls it queued.
func GuardMac(api API, repo string, notify func(Cancellation)) error {
	budget, err := readMacBudget(api, repo)
	if err != nil {
		return err
	}
	limit := 1
	reason := "only one builder Mac run allowed"
	if budget.release != nil {
		limit = 0
		reason = budget.refusal()
	}
	excess := len(budget.builders) - limit
	if excess <= 0 {
		return nil
	}
	sort.Slice(budget.builders, func(i, j int) bool {
		a, b := budget.builders[i], budget.builders[j]
		if a.Created.Equal(b.Created) {
			return a.ID > b.ID
		}
		return a.Created.After(b.Created)
	})
	for _, r := range budget.builders {
		if excess == 0 {
			break
		}
		if r.Status != queued {
			log.Printf("Mac guard: %s skipped run %d: %s", repo, r.ID, r.Status)
			if r.Status != inProgress {
				excess--
			}
			continue
		}
		outcome, err := cancelQueued(api, repo, r)
		if err != nil {
			return fmt.Errorf("run %d: %w", r.ID, err)
		}
		// A started run occupies the slot regardless of age. A deferred
		// run keeps its place in the queue, so don't cancel its replacement.
		if outcome != started {
			excess--
		}
		if outcome == cancelled {
			notify(Cancellation{ID: r.ID, Branch: r.Branch, Reason: reason})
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
	jobs, err := runJobs(api, repo, r.ID)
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
