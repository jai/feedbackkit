package main

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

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

func runMacGuard(ctx context.Context, cfg config.Config, rc *rex.Client, repos []string) {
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
		err := lanes.GuardMac(newLanesAPI(checkCtx, repo), repo, func(c lanes.Cancellation) {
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
		if !m.IsWorking() || m.RexSessionID == "" || m.RexBlockID == "" {
			continue
		}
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
		if !m.IsWorking() || !strings.EqualFold(m.Repo, repo) || m.Branch == "" {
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
	if owner == nil {
		// A direct gh dispatch may have no matching active builder.
		ev.Kind = "builder_update"
		_, _, err := appendRoutedEvent(cfg, ev)
		return err
	}
	ev.ChatID = owner.ChatID
	_, err := macNoticeQueue(*owner).Append(ev)
	return err
}

// Use the same draft, foreground process, busy and delivery receipt checks
// as coordinator inboxes. A busy builder keeps its notice for the next tick.
func drainMacNotices(ctx context.Context, cfg config.Config, rc *rex.Client, m state.RunManifest) error {
	q := macNoticeQueue(m)
	events, next, err := q.Pending()
	if err != nil || len(events) == 0 {
		return err
	}
	unlock, ok, err := lockDelivery(q)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	events, next, err = q.Pending()
	if err != nil || len(events) == 0 {
		return err
	}
	fresh, err := state.Load(m.Dir)
	if err != nil || !fresh.IsWorking() || fresh.ChatID != m.ChatID || fresh.RexSessionID != m.RexSessionID || fresh.RexBlockID != m.RexBlockID {
		return err
	}
	client, err := builderClient(cfg, rc, fresh)
	if err != nil {
		return err
	}
	tab := rex.CreatedWindow{SessionID: m.RexSessionID, WindowID: m.RexWindowID, BlockID: m.RexBlockID}
	screen, err := client.Capture(ctx, tab.SessionID, tab.BlockID)
	if err != nil || rex.DialogMarker(screen) != "" {
		return err
	}
	spec := persistentTabSpec{Role: "builder " + m.ChatID, Agent: m.Agent}
	_, err = deliverBatch(ctx, client, spec, tab, q, events, next, "")
	return err
}
