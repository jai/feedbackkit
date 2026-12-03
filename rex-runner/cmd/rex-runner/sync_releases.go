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

var (
	commitScopeRe      = regexp.MustCompile(`^[a-z]+\(([^)]+)\)!?:`)
	releaseComponentRe = regexp.MustCompile(`^([a-z][a-z0-9-]*)-v\d`)
	unprefixedTagRe    = regexp.MustCompile(`^v\d`)
)

type ghRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
}

func releaseComponentPrefix(tag string) string {
	m := releaseComponentRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(tag)))
	if m == nil {
		return ""
	}
	return m[1]
}

func knownReleaseComponents(releases []ghRelease) (map[string]bool, bool) {
	known := map[string]bool{}
	hasUnprefixed := false
	for _, r := range releases {
		if comp := releaseComponentPrefix(r.TagName); comp != "" {
			known[comp] = true
		} else if unprefixedTagRe.MatchString(strings.ToLower(strings.TrimSpace(r.TagName))) {
			hasUnprefixed = true
		}
	}
	return known, hasUnprefixed
}

func commitScopeTokens(commitTitle string) []string {
	m := commitScopeRe.FindStringSubmatch(strings.TrimSpace(commitTitle))
	if m == nil {
		return nil
	}
	raw := strings.FieldsFunc(m[1], func(r rune) bool {
		return r == ',' || r == '/' || r == '+' || r == ' ' || r == '\t'
	})
	var out []string
	for _, tok := range raw {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// resolveCommitComponents determines which release component prefixes a commit belongs to in a multi-component repo.
// It matches conventional commit scopes first (including multi-scopes like `feat(ios,mac):`), then falls back to
// top-level directories in touchedFiles so feature-scoped commits (like `feat(search):` touching `ios/...`) are never
// misattributed to an unrelated component's release.
func resolveCommitComponents(releases []ghRelease, commitTitle string, touchedFiles []string) (components []string, unprefixedOnly bool, restricted bool) {
	known, hasUnprefixed := knownReleaseComponents(releases)
	if len(known) == 0 {
		return nil, false, false
	}

	matched := map[string]bool{}
	for _, tok := range commitScopeTokens(commitTitle) {
		if known[tok] {
			matched[tok] = true
		}
	}

	if len(matched) == 0 && len(touchedFiles) > 0 {
		for _, path := range touchedFiles {
			parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
			if len(parts) < 2 {
				continue
			}
			dir := strings.ToLower(parts[0])
			if known[dir] {
				matched[dir] = true
				continue
			}
			sub := strings.ToLower(parts[1])
			if known[sub] {
				matched[sub] = true
				continue
			}
			// Unambiguous prefix match (e.g. `infra/` -> `infrastructure-v*`).
			if len(dir) >= 4 {
				var candidate string
				ambiguous := false
				for comp := range known {
					if strings.HasPrefix(comp, dir) {
						if candidate != "" && candidate != comp {
							ambiguous = true
							break
						}
						candidate = comp
					}
				}
				if candidate != "" && !ambiguous {
					matched[candidate] = true
				}
			}
		}
	}

	if len(matched) > 0 {
		out := make([]string, 0, len(matched))
		for comp := range matched {
			out = append(out, comp)
		}
		sort.Strings(out)
		return out, false, true
	}
	if hasUnprefixed {
		return nil, true, true
	}
	if len(touchedFiles) > 0 {
		// Commit only touched directories with no matching component release (e.g. docs/ or scripts/).
		return nil, false, true
	}
	return nil, false, false
}

func releasesForComponent(releases []ghRelease, component string) []ghRelease {
	prefix := strings.ToLower(component) + "-"
	out := make([]ghRelease, 0, len(releases))
	for _, r := range releases {
		if strings.HasPrefix(strings.ToLower(r.TagName), prefix) {
			out = append(out, r)
		}
	}
	return out
}

func unprefixedReleases(releases []ghRelease) []ghRelease {
	out := make([]ghRelease, 0, len(releases))
	for _, r := range releases {
		if releaseComponentPrefix(r.TagName) == "" {
			out = append(out, r)
		}
	}
	return out
}

// firstRelease mirrors Python `runner/feedbackkit_runner/github.py`'s component-aware `first_release()` and extends it
// with multi-scope (`feat(ios,mac):`) and touched-file component attribution.
func firstRelease(releases []ghRelease, containingTags map[string]bool, commitTitle string) *ghRelease {
	return firstReleaseWithFiles(releases, containingTags, commitTitle, nil)
}

func firstReleaseWithFiles(releases []ghRelease, containingTags map[string]bool, commitTitle string, touchedFiles []string) *ghRelease {
	components, unprefixedOnly, restricted := resolveCommitComponents(releases, commitTitle, touchedFiles)
	if !restricted {
		for i := range releases {
			if containingTags[releases[i].TagName] {
				rel := releases[i]
				return &rel
			}
		}
		return nil
	}
	if unprefixedOnly {
		for _, r := range unprefixedReleases(releases) {
			if containingTags[r.TagName] {
				rel := r
				return &rel
			}
		}
		return nil
	}
	if len(components) == 0 {
		return nil
	}
	// Require every matched component to have a containing release; return the latest published among their first
	// containing releases so multi-component commits aren't reported released before all changed components ship.
	var latest *ghRelease
	for _, comp := range components {
		var firstForComp *ghRelease
		for _, r := range releasesForComponent(releases, comp) {
			if containingTags[r.TagName] {
				rel := r
				firstForComp = &rel
				break
			}
		}
		if firstForComp == nil {
			return nil
		}
		if latest == nil || firstForComp.PublishedAt > latest.PublishedAt {
			latest = firstForComp
		}
	}
	return latest
}

func fetchCommitFiles(repo, sha string, cache map[string][]string) []string {
	key := repo + "|" + sha
	if known, ok := cache[key]; ok {
		return known
	}
	raw, err := ghAPI(repo, "repos/"+repo+"/commits/"+sha)
	if err != nil {
		cache[key] = nil
		return nil
	}
	var payload struct {
		Files []struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		cache[key] = nil
		return nil
	}
	files := make([]string, 0, len(payload.Files))
	for _, f := range payload.Files {
		if f.Filename != "" {
			files = append(files, f.Filename)
		}
	}
	cache[key] = files
	return files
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

func firstContainingInList(repo, sha string, commitAt time.Time, candidates []ghRelease, cache map[string]bool) *ghRelease {
	for i := range candidates {
		rel := candidates[i]
		if !commitAt.IsZero() && rel.PublishedAt != "" {
			if relAt, err := time.Parse(time.RFC3339, rel.PublishedAt); err == nil {
				if relAt.Before(commitAt.Add(-5 * time.Minute)) {
					continue
				}
			}
		}
		if tagContainsCommit(repo, sha, rel.TagName, cache) {
			return &rel
		}
	}
	return nil
}

// findFirstReleaseForCommit evaluates candidate releases in ascending publish order and returns the first release
// whose tag contains sha. In multi-component repos, it matches conventional scopes first and falls back to the
// commit's touched directories so unrelated component releases never falsely claim a commit.
func findFirstReleaseForCommit(
	repo string,
	releases []ghRelease,
	commit worker.UnreleasedCommit,
	cache map[string]bool,
	fileCache map[string][]string,
) *ghRelease {
	var commitAt time.Time
	if commit.At != nil {
		if parsed, err := time.Parse(time.RFC3339, *commit.At); err == nil {
			commitAt = parsed
		}
	}

	known, _ := knownReleaseComponents(releases)
	components, unprefixedOnly, restricted := resolveCommitComponents(releases, commit.Title, nil)
	if len(known) > 0 && len(components) == 0 {
		touched := fetchCommitFiles(repo, commit.SHA, fileCache)
		components, unprefixedOnly, restricted = resolveCommitComponents(releases, commit.Title, touched)
	}

	if !restricted {
		return firstContainingInList(repo, commit.SHA, commitAt, releases, cache)
	}
	if unprefixedOnly {
		return firstContainingInList(repo, commit.SHA, commitAt, unprefixedReleases(releases), cache)
	}
	if len(components) == 0 {
		return nil
	}
	var latest *ghRelease
	for _, comp := range components {
		found := firstContainingInList(repo, commit.SHA, commitAt, releasesForComponent(releases, comp), cache)
		if found == nil {
			return nil
		}
		if latest == nil || found.PublishedAt > latest.PublishedAt {
			latest = found
		}
	}
	return latest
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
	fileCache := map[string][]string{}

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
			found := findFirstReleaseForCommit(item.Repo, releases, commits[i], compareCache, fileCache)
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
