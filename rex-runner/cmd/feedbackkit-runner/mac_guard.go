package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const defaultMacPoolRepos = "jai/agentchatkit,jai/durable-networking,jai/feedbackkit,jai/prhub"

func parseMacPool(size int, members string) (lanes.MacPool,error) {
	if size < 2 {
		return lanes.MacPool{}, fmt.Errorf("--mac-pool-size must be at least 2")
	}
	repos, err := macGuardRepos(members)
	if err != nil || len(repos) == 0 {
		return lanes.MacPool{}, fmt.Errorf("--mac-pool-repos must list owner/repo entries")
	}
	return lanes.MacPool{Fallback:size, Repos:repos}, nil
}

// Each repository gets its own installation credentials. Reuse its client
// within a single check, even when several runs share the same workflow.
type poolAPI struct {
	ctx context.Context
	clients map[string]lanes.API
}

func (p *poolAPI) client(path string) lanes.API {
	parts := strings.SplitN(path,"/",4)
	repo := strings.ToLower(parts[1]+"/"+parts[2])
	if p.clients[repo] == nil {
		p.clients[repo] = newLanesAPI(p.ctx, repo)
	}
	return p.clients[repo]
}

func (p *poolAPI) Get(path, accept string) ([]byte,error) {
	return p.client(path).Get(path,accept)
}

func (p *poolAPI) Post(path string, body []byte) ([]byte,error) {
	return p.client(path).Post(path,body)
}

var guardRepo = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

func macGuardRepos(flag string) ([]string, error) {
	if flag == "" {
		return nil, nil
	}
	var repos []string
	seen := make(map[string]bool)
	for _, item := range strings.Split(flag, ",") {
		repo := strings.ToLower(strings.TrimSpace(item))
		if !guardRepo.MatchString(repo) || strings.HasSuffix(repo, "/.") || strings.HasSuffix(repo, "/..") {
			return nil, fmt.Errorf("invalid --mac-guard-repos entry %q, expected owner/repo", item)
		}
		if !seen[repo] {
			repos = append(repos, repo)
			seen[repo] = true
		}
	}
	return repos, nil
}

func runMacGuard(ctx context.Context, cfg config.Config, rc *rex.Client, repos []string, pool lanes.MacPool) {
	runs, err := state.ListAll(cfg.RunsDir)
	if err != nil {
		log.Printf("Mac guard: read builders: %v", err)
		return
	}
	for _, repo := range repos {
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
		api := &poolAPI{ctx:checkCtx, clients:make(map[string]lanes.API)}
		err := lanes.GuardMac(api, repo, pool, func(c lanes.Cancellation) {
			log.Printf("Mac guard: %s requested cancellation of run %d on %q: %s", repo, c.ID, c.Branch, c.Reason)
			if err := queueMacNotice(cfg, runs, repo, c); err != nil {
				log.Printf("Mac guard: notice for %s run %d: %v", repo, c.ID, err)
			}
		})
		cancel()
		if err != nil {
			log.Printf("Mac guard: %s: %v", repo, err)
		}
	}
	for _, m := range runs {
		if err := drainMacNotices(ctx, cfg, rc, m); err != nil {
			log.Printf("Mac guard: builder %s: %v", m.ChatID, err)
		}
	}
}

func macNoticeQueue(m state.RunManifest) *inbox.Queue {
	q := inbox.New(m.Dir)
	q.Prefix = "mac-"
	return q
}

func queueMacNotice(cfg config.Config, runs []state.RunManifest, repo string, c lanes.Cancellation) error {
	ev := inbox.Event{Kind: "mac_ci_cancel", Repo: repo, Summary: fmt.Sprintf("Requested cancellation of queued Mac run %d on %q. %s.", c.ID, c.Branch, c.Reason)}
	var owner *state.RunManifest
	for _, m := range runs {
		if !m.IsWorking() || !strings.EqualFold(m.Repo, repo) || m.Branch == "" || m.RexSessionID == "" || m.RexBlockID == "" {
			continue
		}
		// Validation branches often add a head suffix to ci/<builder branch>.
		ci := "ci/" + strings.TrimPrefix(m.Branch, "ci/")
		if c.Branch != m.Branch && c.Branch != ci && !strings.HasPrefix(c.Branch, ci+"-") {
			continue
		}
		if owner != nil {
			owner = nil
			break
		}
		owner = &m
	}
	if owner != nil {
		ev.ChatID = owner.ChatID
		if _, err := macNoticeQueue(*owner).Append(ev); err == nil {
			return nil
		} else {
			log.Printf("Mac guard: queue for %s: %v", owner.ChatID, err)
		}
	}
	// A direct gh dispatch may have no matching active builder.
	ev.Kind = "builder_update"
	_, _, err := appendRoutedEvent(cfg, ev)
	return err
}

// Use the same draft, foreground process, busy and delivery receipt checks
// as coordinator inboxes. A busy builder keeps its notice for the next tick.
func drainMacNotices(ctx context.Context, cfg config.Config, rc *rex.Client, m state.RunManifest) error {
	q := macNoticeQueue(m)
	if _, err := os.Stat(filepath.Join(q.Dir, q.Prefix+"inbox.jsonl")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	unlock, ok, err := lockDelivery(q)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	events, next, err := q.Pending()
	if err != nil || len(events) == 0 {
		return err
	}
	fresh, err := state.Load(m.Dir)
	if err != nil {
		return err
	}
	if !fresh.IsWorking() || fresh.ChatID != m.ChatID || fresh.RexSessionID == "" || fresh.RexBlockID == "" {
		for _, ev := range events {
			ev.Kind = "builder_update"
			if _, _, err := appendRoutedEvent(cfg, ev); err != nil {
				return err
			}
		}
		return q.Ack(next)
	}
	client, err := builderClient(cfg, rc, fresh)
	if err != nil {
		return err
	}
	tab := rex.CreatedWindow{SessionID: fresh.RexSessionID, WindowID: fresh.RexWindowID, BlockID: fresh.RexBlockID}
	screen, err := client.Capture(ctx, tab.SessionID, tab.BlockID)
	if err != nil || rex.DialogMarker(screen) != "" {
		return err
	}
	spec := persistentTabSpec{Role: "builder " + m.ChatID, Agent: m.Agent}
	_, err = deliverBatch(ctx, client, spec, tab, q, events, next, "")
	return err
}
