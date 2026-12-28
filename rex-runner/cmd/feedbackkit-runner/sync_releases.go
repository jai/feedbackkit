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
	"strconv"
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
	semverRe           = regexp.MustCompile(`\bv?(\d+)\.(\d+)\.(\d+)\b`)
	depBumpVerbRe      = regexp.MustCompile(`\b(update|bump|adopt|upgrade|deps|dependency|lockfile|renovate)\b`)
)

type ghCommitSummary struct {
	SHA     string
	Title   string
	Date    string
	HTMLURL string
}

func parseSemver(raw string) ([3]int, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return [3]int{}, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return [3]int{}, false
	}
	return [3]int{maj, min, pat}, true
}

func semverGTE(a, b [3]int) bool {
	if a[0] != b[0] {
		return a[0] > b[0]
	}
	if a[1] != b[1] {
		return a[1] > b[1]
	}
	return a[2] >= b[2]
}

// isDirectDeployTag reports whether a release tag represents a direct backend/web deployment
// rather than a versioned library/SDK package consumed via a downstream dependency bump.
func isDirectDeployTag(tag string) bool {
	lower := strings.ToLower(strings.TrimSpace(tag))
	if lower == "" {
		return false
	}
	return strings.HasPrefix(lower, "worker-") ||
		strings.Contains(lower, "-worker-") ||
		strings.HasPrefix(lower, "frontend-") ||
		strings.HasPrefix(lower, "web-")
}

// depTokensForCommit derives lowercase search tokens for matching a downstream dependency bump commit
// (full `owner/repo`, repo basename, any configured aliases, plus any `*kit` conventional commit scopes).
func depTokensForCommit(sourceRepo, commitTitle string, extraAliases ...string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(tok string) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if len(tok) >= 3 && !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	add(sourceRepo)
	if _, name, ok := strings.Cut(sourceRepo, "/"); ok {
		add(name)
	}
	for _, alias := range extraAliases {
		add(alias)
	}
	for _, tok := range commitScopeTokens(commitTitle) {
		if strings.HasSuffix(tok, "kit") {
			add(tok)
		}
	}
	return out
}

// commitAdoptsDependency reports whether a downstream host-app commit message represents a Renovate / SPM /
// dependency bump adopting at least minVer of the upstream library identified by tokens.
func commitAdoptsDependency(msgFirstLine string, tokens []string, minVer [3]int) bool {
	lower := strings.ToLower(strings.TrimSpace(msgFirstLine))
	if lower == "" || len(tokens) == 0 {
		return false
	}
	if !depBumpVerbRe.MatchString(lower) {
		return false
	}
	matchedToken := false
	for _, tok := range tokens {
		if strings.Contains(lower, tok) {
			matchedToken = true
			break
		}
	}
	if !matchedToken {
		return false
	}
	// Prefer the target version after " to " (e.g. "bump Foo from 0.26.0 to 0.27.1") when present.
	searchIn := lower
	if _, afterTo, ok := strings.Cut(lower, " to "); ok {
		if _, hasVer := parseSemver(afterTo); hasVer {
			searchIn = afterTo
		}
	}
	for _, m := range semverRe.FindAllStringSubmatch(searchIn, -1) {
		maj, err1 := strconv.Atoi(m[1])
		min, err2 := strconv.Atoi(m[2])
		pat, err3 := strconv.Atoi(m[3])
		if err1 == nil && err2 == nil && err3 == nil && semverGTE([3]int{maj, min, pat}, minVer) {
			return true
		}
	}
	return false
}

func fetchRecentRepoCommits(repo string, cache map[string][]ghCommitSummary) []ghCommitSummary {
	if known, ok := cache[repo]; ok {
		return known
	}
	var all []ghCommitSummary
	for page := 1; page <= 5; page++ {
		path := fmt.Sprintf("repos/%s/commits?per_page=100&page=%d", repo, page)
		raw, err := ghAPI(repo, path)
		if err != nil {
			break
		}
		var rows []struct {
			SHA     string `json:"sha"`
			HTMLURL string `json:"html_url"`
			Commit  struct {
				Message   string `json:"message"`
				Committer struct {
					Date string `json:"date"`
				} `json:"committer"`
				Author struct {
					Date string `json:"date"`
				} `json:"author"`
			} `json:"commit"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			break
		}
		for _, r := range rows {
			title, _, _ := strings.Cut(r.Commit.Message, "\n")
			dt := strings.TrimSpace(r.Commit.Committer.Date)
			if dt == "" {
				dt = strings.TrimSpace(r.Commit.Author.Date)
			}
			all = append(all, ghCommitSummary{
				SHA:     r.SHA,
				Title:   strings.TrimSpace(title),
				Date:    dt,
				HTMLURL: r.HTMLURL,
			})
		}
		if len(rows) < 100 {
			break
		}
	}
	// Sort ascending by date so we always pick the earliest adoption commit >= kitPublishedAt.
	sort.Slice(all, func(i, j int) bool {
		return all[i].Date < all[j].Date
	})
	cache[repo] = all
	return all
}

type downstreamHopResult struct {
	CommitSHA  string
	CommitURL  string
	MergedAt   string
	ReleaseTag string
	ReleaseURL string
	ReleasedAt string
}

// resolveDownstreamHop finds the earliest dependency-bump commit on downstreamRepo adopting kitTag (at or after
// kitPublishedAt) and the first downstream app release containing that bump commit.
func resolveDownstreamHop(
	sourceRepo, kitTag, kitPublishedAt, commitTitle, downstreamRepo string,
	extraAliases []string,
	downstreamReleases []ghRelease,
	commitListCache map[string][]ghCommitSummary,
	compareCache map[string]bool,
	fileCache map[string][]string,
) *downstreamHopResult {
	minVer, ok := parseSemver(kitTag)
	if !ok || downstreamRepo == "" || isDirectDeployTag(kitTag) {
		return nil
	}
	var kitPubTime time.Time
	if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(kitPublishedAt)); err == nil {
		kitPubTime = parsed
	}
	tokens := depTokensForCommit(sourceRepo, commitTitle, extraAliases...)
	commits := fetchRecentRepoCommits(downstreamRepo, commitListCache)
	var adopted *ghCommitSummary
	for i := range commits {
		c := commits[i]
		if !kitPubTime.IsZero() && c.Date != "" {
			if cAt, err := time.Parse(time.RFC3339, c.Date); err == nil {
				if cAt.Before(kitPubTime.Add(-5 * time.Minute)) {
					continue
				}
			}
		}
		if commitAdoptsDependency(c.Title, tokens, minVer) {
			cc := c
			adopted = &cc
			break
		}
	}
	if adopted == nil {
		return nil
	}
	res := &downstreamHopResult{
		CommitSHA: adopted.SHA,
		CommitURL: adopted.HTMLURL,
		MergedAt:  adopted.Date,
	}
	if len(downstreamReleases) > 0 {
		dt := adopted.Date
		found := findFirstReleaseForCommit(
			downstreamRepo,
			downstreamReleases,
			worker.UnreleasedCommit{SHA: adopted.SHA, Title: adopted.Title, At: &dt, URL: adopted.HTMLURL},
			compareCache,
			fileCache,
		)
		if found != nil {
			res.ReleaseTag = found.TagName
			res.ReleaseURL = found.HTMLURL
			res.ReleasedAt = strings.TrimSpace(found.PublishedAt)
		}
	}
	return res
}

// repoFromCommitRef uses the explicitly named repository when present.
// Ensures cross-repo commits (e.g. a shared kit commit filed under an app's feedback chat) resolve
// against releases in the repository where the commit actually lives.
func repoFromCommitRef(ref, fallbackRepo string) string {
	ref = strings.TrimSpace(ref)
	if m := repoCommitRefRe.FindStringSubmatch(ref); m != nil {
		return m[1]
	}
	if m := commitURLRepoRe.FindStringSubmatch(ref); m != nil {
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
	pending, err := wc.ListUnreleasedChangelog(ctx, backfill, "")
	if err != nil {
		return syncReleasesSummary{}, err
	}
	var out syncReleasesSummary
	out.Checked = len(pending.Items)
	if out.Checked == 0 && len(pending.Followups) == 0 && pending.FollowupAfter == "" {
		return out, nil
	}

	releasesByRepo := map[string][]ghRelease{}
	compareCache := map[string]bool{}
	fileCache := map[string][]string{}
	commitDateCache := map[string]string{}
	tagCache := map[string]*ghRelease{}
	recentCommitsCache := map[string][]ghCommitSummary{}
	depConsumers := config.LoadRuntimeDependencyConsumers(cfg.StateDir)
	depAliases := config.LoadRuntimeDependencyAliases(cfg.StateDir)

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

	for _, item := range pending.Items {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}

		changed := false
		commits := make([]worker.UnreleasedCommit, len(item.Agent.Shipped.Commits))
		copy(commits, item.Agent.Shipped.Commits)
		for i := range commits {
			commitRepo := repoFromCommitRef(commits[i].URL, item.Repo)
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
		// Determine whether this chat tracks a two-hop dependency pipeline (kit repo -> host app bump -> host release).
		sourceRepo := ""
		commitRepos := map[string]bool{}
		for _, c := range commits {
			if r := repoFromCommitRef(c.URL, item.Repo); r != "" {
				commitRepos[strings.ToLower(r)] = true
				sourceRepo = r
			}
		}
		if len(commitRepos) != 1 {
			sourceRepo = item.Repo
		}
		var latestTag, latestPubAt, firstTitle string
		if len(commits) > 0 {
			firstTitle = commits[0].Title
		}
		if allReleased {
			for _, c := range commits {
				if c.Release != nil {
					pub := ""
					if c.Release.PublishedAt != nil {
						pub = strings.TrimSpace(*c.Release.PublishedAt)
					}
					if latestTag == "" || pub >= latestPubAt {
						latestTag = c.Release.Tag
						latestPubAt = pub
					}
				}
			}
		}
		downstreamRepo := ""
		if !isDirectDeployTag(latestTag) {
			if item.EntryDownstreamRepo != nil && strings.TrimSpace(*item.EntryDownstreamRepo) != "" {
				downstreamRepo = strings.TrimSpace(*item.EntryDownstreamRepo)
			} else if sourceRepo != "" && !strings.EqualFold(sourceRepo, item.Repo) {
				downstreamRepo = item.Repo
			} else if sourceRepo != "" && unprefixedTagRe.MatchString(strings.ToLower(latestTag)) {
				if consumers := depConsumers[strings.ToLower(sourceRepo)]; len(consumers) > 0 {
					downstreamRepo = consumers[0]
				}
			}
		}

		var hopRes *downstreamHopResult
		needsHopUpdate := false
		if downstreamRepo != "" && !strings.EqualFold(downstreamRepo, sourceRepo) {
			if item.EntrySourceRepo == nil || item.EntryDownstreamRepo == nil {
				needsHopUpdate = true
			}
			if latestTag != "" && latestPubAt != "" && (item.EntryDownstreamRelAt == nil || backfill) {
				if dstReleases, ok := loadReleases(downstreamRepo); ok {
					hopRes = resolveDownstreamHop(
						sourceRepo,
						latestTag,
						latestPubAt,
						firstTitle,
						downstreamRepo,
						depAliases[strings.ToLower(sourceRepo)],
						dstReleases,
						recentCommitsCache,
						compareCache,
						fileCache,
					)
					if hopRes != nil {
						if item.EntryDownstreamMergedAt == nil && hopRes.MergedAt != "" {
							needsHopUpdate = true
						}
						if item.EntryDownstreamRelAt == nil && hopRes.ReleasedAt != "" {
							needsHopUpdate = true
						}
					}
				}
			}
		}

		invertedMilestones := item.EntryReleasedAt != nil && item.EntryMergedAt != nil && *item.EntryReleasedAt < *item.EntryMergedAt-5*60*1000
		needsBackfill := (allReleased && (item.EntryReleaseTag == nil || item.EntryReleasedAt == nil)) ||
			item.EntryMergedAt == nil ||
			(backfill && (invertedMilestones || builderAgent != "" || item.EntrySourceRepo == nil))
		if !changed && !needsBackfill && !needsHopUpdate {
			continue
		}

		if dryRun {
			tag := latestTag
			if hopRes != nil && hopRes.ReleaseTag != "" {
				tag += " -> " + hopRes.ReleaseTag
			}
			fmt.Printf("[dry-run] promote %s (%s) -> %s\n", item.ChatID, item.App, tag)
			out.Promoted++
			continue
		}

		if changed || needsBackfill {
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
		}

		if needsHopUpdate {
			entryPayload := worker.ChangelogEntryPayload{
				ChatID:         item.ChatID,
				SourceRepo:     sourceRepo,
				DownstreamRepo: downstreamRepo,
			}
			if hopRes != nil {
				entryPayload.DownstreamCommitSHA = hopRes.CommitSHA
				entryPayload.DownstreamCommitURL = hopRes.CommitURL
				entryPayload.DownstreamMergedAt = hopRes.MergedAt
				entryPayload.DownstreamReleaseTag = hopRes.ReleaseTag
				entryPayload.DownstreamReleaseURL = hopRes.ReleaseURL
				entryPayload.DownstreamReleasedAt = hopRes.ReleasedAt
			}
			if err := wc.UpsertChangelogEntry(ctx, entryPayload); err != nil {
				log.Printf("sync-releases dep-hop %s: %v", item.ChatID, err)
				out.Errors++
				continue
			}
		}
		out.Promoted++
	}
	// Visit the parent chats first. A large follow-up queue cannot delay their releases.
	for {
		out.Checked += len(pending.Followups)
		// These runs have no independent chat agent. Promote their entries directly using
		// the same component and containment checks as an ordinary shipped commit.
		for _, run := range pending.Followups {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			releases, ok := loadReleases(run.Repo)
			if !ok || len(releases) == 0 {
				continue
			}
			date := fetchCommitDate(run.Repo, run.VerifiedSHA, commitDateCache)
			commit := worker.UnreleasedCommit{SHA: run.VerifiedSHA}
			if date != "" {
				commit.At = &date
			}
			rel := findFirstReleaseForCommit(run.Repo, releases, commit, compareCache, fileCache)
			if rel == nil || rel.PublishedAt == "" {
				continue
			}
			if dryRun {
				fmt.Printf("[dry-run] promote %s (%s) -> %s\n", run.ChatID, run.Repo, rel.TagName)
			} else if err := wc.UpsertChangelogEntry(ctx, worker.ChangelogEntryPayload{
				ChatID:             run.ChatID,
				ReleaseForSHA:      run.VerifiedSHA,
				ReleaseTag:         rel.TagName,
				ReleaseName:        rel.Name,
				ReleaseURL:         rel.HTMLURL,
				ReleasePublishedAt: rel.PublishedAt,
				MergedAt:           date,
			}); err != nil {
				log.Printf("sync-releases follow-up %s: %v", run.ChatID, err)
				out.Errors++
				continue
			}
			out.Promoted++
		}
		if pending.FollowupAfter == "" {
			break
		}
		after := pending.FollowupAfter
		pending, err = wc.ListUnreleasedChangelog(ctx, false, after)
		if err != nil {
			return out, err
		}
		if pending.FollowupAfter != "" && pending.FollowupAfter <= after {
			return out, errors.New("non-advancing changelog follow-up cursor")
		}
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
