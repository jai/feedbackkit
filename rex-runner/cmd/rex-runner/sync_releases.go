package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

var commitScopeRe = regexp.MustCompile(`^[a-z]+\(([\w.-]+)\)!?:`)

type ghRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
}

// firstRelease mirrors Python `runner/feedbackkit_runner/github.py`'s component-aware `first_release()`:
// returns the earliest published release (by published_at ascending) whose tag contains the commit. In repos that cut
// separate component releases (`ios-v*`, `worker-v*`, `mac-services-v*`), a commit scoped like `fix(ios): ...` is
// promoted only by that component's releases.
func firstRelease(releases []ghRelease, containingTags map[string]bool, commitTitle string) *ghRelease {
	candidates := filterComponentReleases(releases, commitTitle)
	for i := range candidates {
		if containingTags[candidates[i].TagName] {
			rel := candidates[i]
			return &rel
		}
	}
	return nil
}

// filterComponentReleases restricts releases to `<scope>-*` when the commit title has a conventional scope matching
// at least one release prefix in the repo.
func filterComponentReleases(releases []ghRelease, commitTitle string) []ghRelease {
	m := commitScopeRe.FindStringSubmatch(strings.TrimSpace(commitTitle))
	if m == nil {
		return releases
	}
	prefix := strings.ToLower(m[1]) + "-"
	hasPrefix := false
	for _, r := range releases {
		if strings.HasPrefix(strings.ToLower(r.TagName), prefix) {
			hasPrefix = true
			break
		}
	}
	if !hasPrefix {
		return releases
	}
	filtered := make([]ghRelease, 0, len(releases))
	for _, r := range releases {
		if strings.HasPrefix(strings.ToLower(r.TagName), prefix) {
			filtered = append(filtered, r)
		}
	}
	return filtered
}

func fetchRepoReleases(repo string) ([]ghRelease, error) {
	raw, err := ghAPI(repo, "repos/"+repo+"/releases?per_page=100")
	if err != nil {
		return nil, err
	}
	var all []ghRelease
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("parse releases for %s: %w", repo, err)
	}
	published := make([]ghRelease, 0, len(all))
	for _, r := range all {
		if r.Draft || r.TagName == "" {
			continue
		}
		if r.Name == "" {
			r.Name = r.TagName
		}
		published = append(published, r)
	}
	sort.Slice(published, func(i, j int) bool {
		return published[i].PublishedAt < published[j].PublishedAt
	})
	return published, nil
}

func tagContainsCommit(repo, sha, tag string, cache map[string]bool) bool {
	key := repo + "|" + sha + "|" + tag
	if known, ok := cache[key]; ok {
		return known
	}
	raw, err := ghAPI(repo, "repos/"+repo+"/compare/"+sha+"..."+tag)
	if err != nil {
		cache[key] = false
		return false
	}
	var cmp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &cmp); err != nil {
		cache[key] = false
		return false
	}
	contains := cmp.Status == "ahead" || cmp.Status == "identical"
	cache[key] = contains
	return contains
}

// findFirstReleaseForCommit evaluates candidate releases in ascending publish order and returns the first release
// whose tag contains sha. Skips releases published more than 5 minutes before the commit's timestamp to minimize API calls.
func findFirstReleaseForCommit(repo string, releases []ghRelease, commit worker.UnreleasedCommit, cache map[string]bool) *ghRelease {
	candidates := filterComponentReleases(releases, commit.Title)
	var commitAt time.Time
	if commit.At != nil {
		if parsed, err := time.Parse(time.RFC3339, *commit.At); err == nil {
			commitAt = parsed
		}
	}
	for i := range candidates {
		rel := candidates[i]
		if !commitAt.IsZero() && rel.PublishedAt != "" {
			if relAt, err := time.Parse(time.RFC3339, rel.PublishedAt); err == nil {
				if relAt.Before(commitAt.Add(-5 * time.Minute)) {
					continue
				}
			}
		}
		if tagContainsCommit(repo, commit.SHA, rel.TagName, cache) {
			return &rel
		}
	}
	return nil
}

type syncReleasesSummary struct {
	Checked  int
	Promoted int
	Errors   int
}

// syncReleases queries `GET /runner/changelog/unreleased`, matches unreleased commits against GitHub Releases using
// component-aware `firstRelease()`, and promotes both `chats.agent.shipped` (via `POST /runner/agent`, which also
// auto-updates `changelog_entries`) and any local `<stateDir>/chats/<id>.json` cache.
func syncReleases(ctx context.Context, cfg config.Config, dryRun bool) (syncReleasesSummary, error) {
	if cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return syncReleasesSummary{}, errors.New("FEEDBACKKIT_URL and FEEDBACKKIT_RUNNER_TOKEN are required")
	}
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	items, err := wc.ListUnreleasedChangelog(ctx)
	if err != nil {
		return syncReleasesSummary{}, err
	}
	var out syncReleasesSummary
	out.Checked = len(items)
	if len(items) == 0 {
		return out, nil
	}

	releasesByRepo := map[string][]ghRelease{}
	compareCache := map[string]bool{}

	for _, item := range items {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		releases, loaded := releasesByRepo[item.Repo]
		if !loaded {
			fetched, err := fetchRepoReleases(item.Repo)
			if err != nil {
				log.Printf("sync-releases %s: %v", item.Repo, err)
				out.Errors++
				releasesByRepo[item.Repo] = nil
				continue
			}
			releases = fetched
			releasesByRepo[item.Repo] = releases
		}
		if len(releases) == 0 {
			continue
		}

		changed := false
		commits := make([]worker.UnreleasedCommit, len(item.Agent.Shipped.Commits))
		copy(commits, item.Agent.Shipped.Commits)
		for i := range commits {
			if commits[i].Release != nil {
				continue
			}
			found := findFirstReleaseForCommit(item.Repo, releases, commits[i], compareCache)
			if found == nil {
				continue
			}
			var pub *string
			if strings.TrimSpace(found.PublishedAt) != "" {
				s := strings.TrimSpace(found.PublishedAt)
				pub = &s
			}
			commits[i].Release = &worker.UnreleasedRelease{
				Tag:         found.TagName,
				Name:        found.Name,
				URL:         found.HTMLURL,
				Prerelease:  found.Prerelease,
				PublishedAt: pub,
			}
			changed = true
		}

		// Also backfill changelog_entries when all commits already had releases on chats.agent but changelog_entries had none.
		allReleased := len(commits) > 0
		for _, c := range commits {
			if c.Release == nil {
				allReleased = false
				break
			}
		}
		needsBackfill := allReleased && item.EntryReleaseTag == nil
		if !changed && !needsBackfill {
			continue
		}

		if dryRun {
			tag := ""
			for _, c := range commits {
				if c.Release != nil {
					tag = c.Release.Tag
				}
			}
			fmt.Printf("[dry-run] promote %s (%s) -> %s\n", item.ChatID, item.App, tag)
			out.Promoted++
			continue
		}

		prs := item.Agent.Shipped.PRs
		if prs == nil {
			prs = []json.RawMessage{}
		}
		rawShipped, err := json.Marshal(worker.UnreleasedShipped{Commits: commits, PRs: prs})
		if err != nil {
			out.Errors++
			continue
		}
		msgs := item.Agent.Messages
		if msgs == nil {
			msgs = []worker.AgentMessage{}
		}
		area := ""
		if item.Area != nil {
			area = *item.Area
		}
		if err := wc.PostAgent(ctx, worker.AgentSidePayload{
			App:       item.App,
			Login:     item.Login,
			Chat:      item.ChatID,
			Messages:  msgs,
			IsWorking: item.Agent.IsWorking,
			Activity:  item.Agent.Activity,
			Thread:    item.Agent.Thread,
			Shipped:   rawShipped,
			Asks:      item.Agent.Asks,
			Ended:     item.Agent.Ended,
			Area:      area,
		}); err != nil {
			log.Printf("sync-releases post %s: %v", item.ChatID, err)
			out.Errors++
			continue
		}

		// Keep local chat cache in sync so future `rex-runner reply` never reverts promoted releases.
		if rec, err := state.LoadChat(cfg.StateDir, item.ChatID); err == nil {
			rec.Shipped = rawShipped
			_ = state.SaveChat(cfg.StateDir, rec)
		} else if !os.IsNotExist(err) {
			log.Printf("sync-releases load local chat %s: %v", item.ChatID, err)
		}
		out.Promoted++
	}
	return out, nil
}

func cmdSyncReleases(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("sync-releases", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "report release promotions without writing to the Worker")
	_ = fs.Parse(args)

	res, err := syncReleases(ctx, cfg, *dryRun)
	if err != nil {
		return err
	}
	fmt.Printf("sync-releases: checked=%d promoted=%d errors=%d\n", res.Checked, res.Promoted, res.Errors)
	return nil
}
