package lanes

import (
	"fmt"
	"log"
	"strings"
	"sync"
)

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
				if strings.EqualFold(label.Name, "xcode-27") {
					if runner.Status == "online" {
						online++
					}
					break
				}
			}
		}
		if len(seen) == list.Total {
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

func (b *macBudget) loadPool(api API, repo string, fallback int) {
	size, reason := macPool(api, repo)
	source := "online xcode-27 runners"
	if reason != "" {
		size = fallback
		source = "configured --mac-pool-size; " + reason
	}
	b.capacity = max(0, size-1)
	if _, logged := loggedPool.LoadOrStore(repo, true); !logged {
		log.Printf("Mac budget: %s: P=%d (%s), %d builder jobs, at most one UI run", repo, size, source, b.capacity)
	}
}

type MacPool struct {
	Fallback int
	Repos    []string
}
