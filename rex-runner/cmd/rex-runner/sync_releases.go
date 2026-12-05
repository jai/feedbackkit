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
	commitURLRepoRe    = regexp.MustCompile(`^https://github\.com/([\w.-]+/[\w.-]+)/commit/`)
)

// repoFromCommitURL extracts `owner/repo` from a GitHub commit URL, falling back to fallbackRepo.
// Ensures cross-repo commits (e.g. a shared kit commit filed under an app's feedback chat) resolve
// against releases in the repository where the commit actually lives.
func repoFromCommitURL(commitURL, fallbackRepo string) string {
	if m := commitURLRepoRe.FindStringSubmatch(strings.TrimSpace(commitURL)); m != nil {
		return m[1]
	}
	return fallbackRepo
}

func fetchCommitDate(repo, sha string, cache map[string]string) string {
	key := repo + "|" + sha
	if known, ok := cache[key]; ok {
		return known
	}
	raw, err := ghAPI(repo, "repos/"+repo+"/commits/"+sha)
	if err != nil {
		cache[key] = ""
		return ""
	}
	var payload struct {
		Commit struct {
			Committer struct {
				Date string `json:"date"`
			} `json:"committer"`
			Author struct {
				Date string `json:"date"`
			} `json:"author"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		cache[key] = ""
		return ""
	}
	dt := strings.TrimSpace(payload.Commit.Committer.Date)
	if dt == "" {
		dt = strings.TrimSpace(payload.Commit.Author.Date)
	}
	cache[key] = dt
	return dt
}

func findReleaseByTag(repo, tag string, releases []ghRelease, tagCache map[string]*ghRelease) *ghRelease {
	for i := range releases {
		if releases[i].TagName == tag {
			rel := releases[i]
			return &rel
		}
	}
	key := repo + "|" + tag
	if known, ok := tagCache[key]; ok {
		return known
	}
	raw, err := ghAPI(repo, "repos/"+repo+"/releases/tags/"+tag)
	if err != nil {
		tagCache[key] = nil
		return nil
	}
	var r ghRelease
	if err := json.Unmarshal(raw, &r); err != nil || r.TagName == "" {
		tagCache[key] = nil
		return nil
	}
	if r.Name == "" {
		r.Name = r.TagName
	}
	tagCache[key] = &r
	return &r
}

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
// auto-updates `changelog_entries` with exact `merged_at` / `released_at` timestamps) and any local
// `<stateDir>/chats/<id>.json` cache. With backfill=true, also backfills missing commit dates, historical
// `release.published_at` timestamps, and local builder attribution from `run.json`.
func syncReleases(ctx context.Context, cfg config.Config, dryRun, backfill bool) (syncReleasesSummary, error) {
	if cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return syncReleasesSummary{}, errors.New("FEEDBACKKIT_URL and FEEDBACKKIT_RUNNER_TOKEN are required")
	}
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	items, err := wc.ListUnreleasedChangelog(ctx, backfill)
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
	commitDateCache := map[string]string{}
	tagCache := map[string]*ghRelease{}

	loadReleases := func(repo string) ([]ghRelease, bool) {
		releases, loaded := releasesByRepo[repo]
		if !loaded {
			fetched, err := fetchRepoReleases(repo)
			if err != nil {
				log.Printf("sync-releases %s: %v", repo, err)
				out.Errors++
				releasesByRepo[repo] = nil
				return nil, false
			}
			releases = fetched
			releasesByRepo[repo] = releases
		}
		return releases, true
	}

	for _, item := range items {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}

		changed := false
		commits := make([]worker.UnreleasedCommit, len(item.Agent.Shipped.Commits))
		copy(commits, item.Agent.Shipped.Commits)
		for i := range commits {
			commitRepo := repoFromCommitURL(commits[i].URL, item.Repo)
			if commitRepo == "" {
				continue
			}
			if commits[i].At == nil || strings.TrimSpace(*commits[i].At) == "" {
				if dt := fetchCommitDate(commitRepo, commits[i].SHA, commitDateCache); dt != "" {
					commits[i].At = &dt
					changed = true
				}
			}

			releases, ok := loadReleases(commitRepo)
			if !ok {
				continue
			}

			if commits[i].Release == nil {
				if len(releases) == 0 {
					continue
				}
				found := findFirstReleaseForCommit(commitRepo, releases, commits[i], compareCache, fileCache)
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
			} else if backfill && (commits[i].Release.PublishedAt == nil || strings.TrimSpace(*commits[i].Release.PublishedAt) == "") {
				if found := findReleaseByTag(commitRepo, commits[i].Release.Tag, releases, tagCache); found != nil && strings.TrimSpace(found.PublishedAt) != "" {
					s := strings.TrimSpace(found.PublishedAt)
					relCopy := *commits[i].Release
					relCopy.PublishedAt = &s
					commits[i].Release = &relCopy
					changed = true
				}
			}
		}

		// Also backfill changelog_entries when commits already had releases on chats.agent but changelog_entries lacked
		// release_tag, merged_at, released_at, or local builder attribution.
		allReleased := len(commits) > 0
		for _, c := range commits {
			if c.Release == nil {
				allReleased = false
				break
			}
		}
		var builderAgent, builderModel string
		if item.EntryBuilderAgent == nil || strings.TrimSpace(*item.EntryBuilderAgent) == "" {
			if run, ok := findLatestRunForChat(cfg.RunsDir, item.ChatID); ok {
				builderAgent = strings.TrimSpace(run.Agent)
				builderModel = strings.TrimSpace(run.Model)
			}
		}
		invertedMilestones := item.EntryReleasedAt != nil && item.EntryMergedAt != nil && *item.EntryReleasedAt < *item.EntryMergedAt-5*60*1000
		needsBackfill := (allReleased && (item.EntryReleaseTag == nil || item.EntryReleasedAt == nil)) ||
			item.EntryMergedAt == nil ||
			(backfill && (invertedMilestones || builderAgent != ""))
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
			App:          item.App,
			Login:        item.Login,
			Chat:         item.ChatID,
			Messages:     msgs,
			IsWorking:    item.Agent.IsWorking,
			Activity:     item.Agent.Activity,
			Thread:       item.Agent.Thread,
			Shipped:      rawShipped,
			Asks:         item.Agent.Asks,
			Ended:        item.Agent.Ended,
			Area:         area,
			BuilderAgent: builderAgent,
			BuilderModel: builderModel,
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
	backfill := fs.Bool("backfill", false, "backfill historical commit dates, release published_at timestamps, and builder attribution")
	_ = fs.Parse(args)

	res, err := syncReleases(ctx, cfg, *dryRun, *backfill)
	if err != nil {
		return err
	}
	fmt.Printf("sync-releases: checked=%d promoted=%d errors=%d\n", res.Checked, res.Promoted, res.Errors)
	return nil
}
