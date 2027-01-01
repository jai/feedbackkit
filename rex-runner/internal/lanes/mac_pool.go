package lanes

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
)

const macPoolLabel = "xcode-27"

type runnerLabels []string

// A job must match one runner, not a union of labels across the pool.
func (b macBudget) matchesPool(job runJob) bool {
	if len(job.Labels) == 0 {
		return job.RunnerGroup != ""
	}
	if len(b.runners) == 0 {
		return job.macRequirement() == literalMac
	}
	for _, runner := range b.runners {
		if runner.matches(job.Labels) {
			return true
		}
	}
	return false
}

func (labels runnerLabels) matches(required []string) bool {
	for _, label := range required {
		if !slices.Contains(labels, strings.ToLower(label)) {
			return false
		}
	}
	return true
}

// Only runners available to this repository can take its release jobs.
// Busy runners belong to the pool too: the budget counts their jobs separately.
func macPool(api API, repo string) ([]runnerLabels, string) {
	seen := make(map[int64]bool)
	var online []runnerLabels
	for page := 1; page <= 10; page++ {
		var list struct {
			Runners []struct {
				ID     int64  `json:"id"`
				Status string `json:"status"`
				Labels []struct {
					Name string `json:"name"`
				} `json:"labels"`
			} `json:"runners"`
		}
		path := fmt.Sprintf("repos/%s/actions/runners?per_page=100&page=%d", repo, page)
		if err := getJSON(api, path, &list); err != nil {
			// Never log raw command output or a credential from the API adapter.
			// Listing a repository's runners needs the Administration (read) repository permission, which a token
			// may lack on purpose: the configured pool size stands in.
			if strings.Contains(err.Error(), "HTTP 403") {
				return nil, "runner list needs the Administration (read) repository permission (HTTP 403)"
			}
			return nil, "runner list unavailable"
		}
		for _, runner := range list.Runners {
			if runner.ID <= 0 || seen[runner.ID] {
				return nil, "incomplete runner list"
			}
			seen[runner.ID] = true
			var labels runnerLabels
			for _, label := range runner.Labels {
				labels = append(labels, strings.ToLower(label.Name))
			}
			if runner.Status == "online" && slices.Contains(labels, macPoolLabel) {
				online = append(online, labels)
			}
		}
		// A short page is the end: total_count can lag while runners come and go.
		if len(list.Runners) < 100 {
			if len(online) == 0 {
				return nil, "no online xcode-27 runners listed"
			}
			return online, ""
		}
	}
	return nil, "incomplete runner list: more than 1,000 runners"
}

// DefaultMacPoolSize is the configured fallback for both lanes and serve.
const DefaultMacPoolSize = 3

var loggedPool sync.Map

type poolReading struct {
	size   int
	source string
}

func (b *macBudget) loadPool(api API, repo string, fallback int, guard bool) {
	runners, reason := macPool(api, repo)
	b.runners = runners
	size := len(runners)
	source := "online xcode-27 runners"
	if reason != "" {
		size = fallback
		source = "configured --mac-pool-size; " + reason
	}
	b.maximum = max(size, fallback) - 1
	if guard && size < fallback {
		size = fallback
		source += "; configured cancellation floor"
	}
	b.capacity = max(0, size-1)
	current := poolReading{size: size, source: source}
	if previous, logged := loggedPool.Swap(repo, current); !logged || previous != current {
		log.Printf("Mac budget: %s: P=%d (%s), %d builder jobs, at most one UI run", repo, size, source, b.capacity)
	}
}

// MacPool lists repositories competing for the same runners.
type MacPool struct {
	Fallback int
	Repos    []string
}
