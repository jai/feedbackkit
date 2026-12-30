package lanes

import (
	"fmt"
	"log"
	"strings"
	"sync"
)

const macPoolLabel = "xcode-27"

// Only runners available to this repository can take its release jobs.
// Busy runners belong to the pool too: the budget counts their jobs separately.
func macPool(api API, repo string) (int, string) {
	seen := make(map[int64]bool)
	online := 0
	for page := 1; page <= 10; page++ {
		var list struct {
			Total   int `json:"total_count"`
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
			if strings.Contains(err.Error(), "HTTP 403") {
				return 0, "runner list forbidden (HTTP 403)"
			}
			return 0, "runner list unavailable"
		}
		for _, runner := range list.Runners {
			if runner.ID <= 0 || seen[runner.ID] {
				return 0, "incomplete runner list"
			}
			seen[runner.ID] = true
			for _, label := range runner.Labels {
				if strings.EqualFold(label.Name, macPoolLabel) {
					if runner.Status == "online" {
						online++
					}
					break
				}
			}
		}
		if len(seen) == list.Total {
			if online == 0 {
				return 0, "no online xcode-27 runners listed"
			}
			return online, ""
		}
		if len(list.Runners) != 100 {
			break
		}
	}
	return 0, "incomplete runner list"
}

// DefaultMacPoolSize is the configured fallback for both lanes and serve.
const DefaultMacPoolSize = 3

var loggedPool sync.Map

type poolReading struct {
	size   int
	source string
}

func (b *macBudget) loadPool(api API, repo string, fallback int, guard bool) {
	size, reason := macPool(api, repo)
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
