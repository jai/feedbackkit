package main

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
)

// releaseClockFile makes a repo a release-clock repo: git-cliff's config at the root of its default branch, which
// decides the commits that count towards the next release.
const releaseClockFile = "cliff.toml"

// A revert, as the release clock's candidate script (release/next-candidate.sh) reads one: a subject that starts with
// revert or Reapply, naming the commits it reverts as git revert does ("This reverts commit <sha>."), as "Revert
// <sha> ...", or in parentheses in its subject.
var (
	revertSubject     = regexp.MustCompile(`^([Rr]evert|Reapply)`)
	revertedInMessage = regexp.MustCompile(`[Rr]everts? (?:commit )?([0-9a-f]{7,40})\b`)
	revertedInSubject = regexp.MustCompile(`\(([0-9a-f]{7,40})\)`)
)

// shippedFile says, when a repo lists no component paths, whether a release can ship the file: anything but a test,
// the top-level docs/, a root-level Markdown file and .github/.
func shippedFile(name string) bool {
	rootMarkdown := !strings.Contains(name, "/") && strings.HasSuffix(strings.ToLower(name), ".md")
	return !issues.IsTestFile(name) && !strings.HasPrefix(name, "docs/") && !strings.HasPrefix(name, ".github/") && !rootMarkdown
}

// topLevel is a path's top-level folder, or the file itself at the root.
func topLevel(path string) string {
	dir, _, _ := strings.Cut(path, "/")
	return dir
}

// requireReleasable is the release-clock part of the done gate (jai/prhub#213). In each repo whose default branch
// has a cliff.toml, it asks the release clock's own question of each of the chat's fix commits on that branch, merges
// aside, for each component the commit changes (one whose paths, as the repo's candidate workflow lists them, include
// one of its files): is the change released, or will the next candidate carry it? It ships when a release tag of the
// component (<prefix>X.Y.Z, the newest by version) has the commit, or when a commit that git-cliff keeps by that
// cliff.toml, anyone's, changes the component's paths after that tag, up to the head of the default branch. Reverts
// after the tag cancel as the candidate script cancels them. A file in no component is not judged.
//
// A repo that lists no component paths is judged by top-level folder, against each of its release tag prefixes, and
// the refusal says so. A repo with no cliff.toml is not checked. A file, branch, tag or commit that cannot be read
// refuses and asks to try again, as the gate does when it cannot read the issue's references; a cliff.toml or
// workflow the check cannot follow refuses and names what it cannot follow.
func requireReleasable(chatID, issueRef string, landed []issues.CommitInfo, unread []unreadCommit) error {
	byRepo := map[string][]issues.CommitInfo{}
	seen := map[string]bool{}
	var repos []string
	addRepo := func(repo string) {
		if _, ok := byRepo[repo]; !ok {
			byRepo[repo] = nil
			repos = append(repos, repo)
		}
	}
	for _, c := range landed {
		if seen[c.Repo+"@"+c.SHA] {
			continue
		}
		seen[c.Repo+"@"+c.SHA] = true
		addRepo(c.Repo)
		byRepo[c.Repo] = append(byRepo[c.Repo], c)
	}
	for _, u := range unread {
		addRepo(u.ref.Repo)
	}
	sort.Strings(repos)
	var problems []string
	byFolder := false
	for _, repo := range repos {
		raw, err := issueGitHub.File(repo, releaseClockFile)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s's %s to check its release clock: %w; try again", repo, releaseClockFile, err)
		}
		clock, err := issues.ParseReleaseClock(raw)
		if err != nil {
			return fmt.Errorf("%s's %s: %w. The done gate cannot tell which commits its release clock keeps; tell the Orchestrator, which can extend the check", repo, releaseClockFile, err)
		}
		for _, u := range unread {
			if u.ref.Repo == repo {
				return fmt.Errorf("read %s@%s, which may fix the issue, to check %s's release clock: %w; try again. If GitHub keeps failing it, and the fix ships anyway, report done with --no-fix-reason \"<why the fix ships>\"", repo, shortSHA(u.ref.SHA), repo, u.err)
			}
		}
		branch, err := issueGitHub.DefaultBranch(repo)
		if err != nil {
			return fmt.Errorf("read %s's default branch to check its release clock: %w; try again", repo, err)
		}
		var onBranch []issues.CommitInfo
		for _, c := range byRepo[repo] {
			if len(c.Parents) > 1 {
				continue // a merge: the release clock judges the commits it brings in
			}
			on, _, err := issueGitHub.OnBranch(repo, branch, c.SHA)
			if err != nil {
				return fmt.Errorf("check whether %s@%s is on %s's default branch (%s): %w; try again", repo, shortSHA(c.SHA), repo, branch, err)
			}
			if on {
				onBranch = append(onBranch, c)
			}
		}
		if len(onBranch) == 0 {
			continue
		}
		rc := &repoClock{repo: repo, branch: branch, clock: clock, ranges: map[string]*clockRange{}, bases: map[string]clockBase{}, files: map[string][]string{}}
		found, err := rc.problems(onBranch)
		if err != nil {
			return err
		}
		if len(found) > 0 && rc.byFolder {
			byFolder = true
		}
		problems = append(problems, found...)
	}
	if len(problems) == 0 {
		return nil
	}
	verdict := "the release clock would not ship its fix"
	if byFolder {
		verdict = "judged by top-level folder where a repo lists no component paths, the release clock may not ship its fix"
	}
	return fmt.Errorf("chat %s is tracked as %s, and %s:\n%s\n"+
		"Commit subjects in repos with a cliff.toml must be conventional, with a type the cliff.toml keeps (listed above). "+
		"A landed commit cannot be reworded: land a follow-up that the cliff.toml keeps, changing a file in each component "+
		"named, that says `Refs %s`, then report done again", chatID, issueRef, verdict, strings.Join(problems, "\n"), issueRef)
}

// repoClock answers the release clock's question for one repo, reading what it needs once.
type repoClock struct {
	repo, branch string
	clock        issues.ReleaseClock
	components   []issues.ReleaseComponent // from the candidate workflow; none: judged by top-level folder
	byFolder     bool
	prefixes     []string // release tag prefixes, when judged by top-level folder
	tags         []string
	ranges       map[string]*clockRange // by release or candidate tag; "" for no tag
	bases        map[string]clockBase   // by component
	files        map[string][]string    // commit SHA: its files
}

// clockRange is what the release clock reads for a component: the default branch's commits after its newest release
// tag.
type clockRange struct {
	tag       string // the newest release tag, or a newer candidate tag; "" for none
	candidate bool
	in        map[string]bool
	cancelled map[string]bool
	kept      []issues.CommitInfo // not cancelled, not merges, kept by the cliff.toml; newest first
}

func (rc *repoClock) load() error {
	raw, err := issueGitHub.File(rc.repo, issues.CandidateWorkflow)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read %s's %s to find its release components: %w; try again", rc.repo, issues.CandidateWorkflow, err)
	default:
		var readErr error
		rc.components, err = issues.ReleaseComponents(raw, func(path string) ([]byte, error) {
			b, err := issueGitHub.File(rc.repo, path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				readErr = err
			}
			return b, err
		})
		if readErr != nil {
			return fmt.Errorf("%s: %w; try again", rc.repo, err)
		}
		if err != nil {
			return fmt.Errorf("%s's %s: %w. The done gate cannot tell its release components; tell the Orchestrator, which can extend the check", rc.repo, issues.CandidateWorkflow, err)
		}
	}
	if rc.tags, err = issueGitHub.Tags(rc.repo); err != nil {
		return fmt.Errorf("read %s's tags to check its release clock: %w; try again", rc.repo, err)
	}
	if len(rc.components) == 0 {
		rc.byFolder = true
		rc.prefixes = issues.ReleaseTagPrefixes(rc.tags)
		if len(rc.prefixes) == 0 {
			rc.prefixes = []string{""}
		}
	}
	return nil
}

// componentsOf are the components a commit changes.
func (rc *repoClock) componentsOf(c issues.CommitInfo) ([]issues.ReleaseComponent, error) {
	var out []issues.ReleaseComponent
	if !rc.byFolder {
		// A test, CI or docs file in a component's paths ships with it, but does not need a release of its own.
		for _, comp := range rc.components {
			if slices.ContainsFunc(c.Files, func(f issues.File) bool { return shippedFile(f.Name) && comp.Matches(f.Name) }) {
				out = append(out, comp)
			}
		}
		return out, nil
	}
	var dirs []string
	for _, f := range c.Files {
		if d := topLevel(f.Name); shippedFile(f.Name) && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		for _, p := range rc.prefixes {
			comp, err := issues.NewReleaseComponent(d, p, []string{d})
			if err != nil {
				return nil, err
			}
			out = append(out, comp)
		}
	}
	return out, nil
}

// rangeOf reads the default branch's commits after the component's base: while a candidate is being released, the
// release will tag the candidate's commit, so a commit after it ships only with a kept commit after it.
func (rc *repoClock) rangeOf(comp issues.ReleaseComponent) (*clockRange, error) {
	tag, candidate, err := rc.baseOf(comp)
	if err != nil {
		return nil, err
	}
	if r, ok := rc.ranges[tag]; ok {
		return r, nil
	}
	commits, err := issueGitHub.Between(rc.repo, tag, rc.branch)
	if errors.Is(err, issues.ErrBranchTruncated) {
		return nil, fmt.Errorf("%s's %s has no release tag for %s and more commits than the check can read, so it cannot tell whether the release clock ships the fix: when the fix ships anyway, report done with --no-fix-reason \"<why the fix ships>\"", rc.repo, rc.branch, comp.Name)
	}
	if err != nil {
		since := "since " + tag
		if tag == "" {
			since = "(no release tag)"
		}
		return nil, fmt.Errorf("read %s's %s commits %s to check its release clock: %w; try again", rc.repo, rc.branch, since, err)
	}
	r := &clockRange{tag: tag, candidate: candidate, in: map[string]bool{}, cancelled: cancelReverts(commits)}
	for _, c := range commits {
		r.in[c.SHA] = true
		if !r.cancelled[c.SHA] && len(c.Parents) <= 1 && rc.clock.Judge(c.Message).Kept {
			r.kept = append(r.kept, c)
		}
	}
	rc.ranges[tag] = r
	return r, nil
}

// baseOf is where the clock reads the component from: the newest release tag, or a candidate above it whose release
// run may still release it (queued, in progress, or a first attempt that failed within the watchdog's retry window),
// the newest on the branch when there are several. Any other candidate no release tagged is dead: the clock cuts the
// same version again from the release.
func (rc *repoClock) baseOf(comp issues.ReleaseComponent) (string, bool, error) {
	key := comp.Name + "|" + comp.TagPrefix
	if rc.byFolder {
		key = "|" + comp.TagPrefix // the candidates go with the release prefix, not the folder
	}
	if b, ok := rc.bases[key]; ok {
		return b.tag, b.candidate, nil
	}
	tag := ""
	if comp.TagPrefix != "" {
		tag = issues.NewestReleaseTag(rc.tags, comp.TagPrefix)
	}
	best, bestAfter := "", -1
	candidates := issues.Candidates(rc.tags, comp.Name, tag, comp.TagPrefix)
	if rc.byFolder {
		candidates = issues.FolderCandidates(rc.tags, rc.prefixes, tag, comp.TagPrefix)
	}
	for _, c := range candidates {
		runs, err := issueGitHub.Runs(rc.repo, c)
		if err != nil {
			return "", false, fmt.Errorf("check whether %s's candidate %s is being released: %w; try again", rc.repo, c, err)
		}
		if !slices.ContainsFunc(runs, func(r issues.WorkflowRun) bool { return r.MayRelease(issueNow()) }) {
			continue
		}
		on, after, err := issueGitHub.OnBranch(rc.repo, rc.branch, c)
		if err != nil {
			return "", false, fmt.Errorf("check whether %s's candidate %s is on %s: %w; try again", rc.repo, c, rc.branch, err)
		}
		if on && (bestAfter < 0 || after < bestAfter) {
			best, bestAfter = c, after
		}
	}
	b := clockBase{tag: tag}
	if best != "" {
		b = clockBase{tag: best, candidate: true}
	}
	rc.bases[key] = b
	return b.tag, b.candidate, nil
}

type clockBase struct {
	tag       string
	candidate bool
}

// maxKeptReads bounds the kept commits whose files are read one by one; past it, GitHub lists the commits that
// change each of the component's paths.
const maxKeptReads = 20

// ships says whether the commit's change to the component is in its newest release or candidate, or in its next
// candidate, and since when the clock reads the component.
func (rc *repoClock) ships(c issues.CommitInfo, comp issues.ReleaseComponent) (bool, string, error) {
	r, err := rc.rangeOf(comp)
	if err != nil {
		return false, "", err
	}
	since := "since " + r.tag
	switch {
	case r.tag == "":
		since = "(no release yet)"
	case r.candidate:
		since = "since the candidate " + r.tag + ", not released yet"
	}
	if !r.in[c.SHA] || r.cancelled[c.SHA] {
		return true, since, nil // in the release or candidate, or cancelled by a revert
	}
	kept := r.kept
	if len(kept) > maxKeptReads {
		if kept, err = rc.keptTouching(r, comp); err != nil {
			return false, "", err
		}
	}
	for _, k := range kept {
		files, err := rc.filesOf(k.SHA)
		if err != nil {
			return false, "", err
		}
		if slices.ContainsFunc(files, comp.Matches) {
			return true, since, nil
		}
	}
	return false, since, nil
}

// keptTouching narrows a long range's kept commits to those that change a file or folder under one of the
// component's paths, as GitHub lists them.
func (rc *repoClock) keptTouching(r *clockRange, comp issues.ReleaseComponent) ([]issues.CommitInfo, error) {
	touching := map[string]bool{}
	for _, p := range comp.Paths {
		lit, _ := issues.Literal(p)
		if lit == "" {
			return nil, fmt.Errorf("%s's component %s has the path %q, which names no folder, and %d kept commits after %s are too many to read one by one: when the fix ships anyway, report done with --no-fix-reason \"<why the fix ships>\"", rc.repo, comp.Name, p, len(r.kept), r.tag)
		}
		shas, err := issueGitHub.Touching(rc.repo, rc.branch, lit, func(sha string) bool { return r.in[sha] })
		if errors.Is(err, issues.ErrTouchingTruncated) {
			return nil, fmt.Errorf("%w, so the check cannot tell whether %s's release clock ships the fix: when it ships anyway, report done with --no-fix-reason \"<why the fix ships>\"", err, rc.repo)
		}
		if err != nil {
			return nil, fmt.Errorf("list %s's commits that change %s to check its release clock: %w; try again", rc.repo, lit, err)
		}
		for _, sha := range shas {
			touching[sha] = true
		}
	}
	var out []issues.CommitInfo
	for _, k := range r.kept {
		if touching[k.SHA] {
			out = append(out, k)
		}
	}
	return out, nil
}

func (rc *repoClock) filesOf(sha string) ([]string, error) {
	if files, ok := rc.files[sha]; ok {
		return files, nil
	}
	info, err := issueGitHub.Commit(rc.repo, sha)
	if err != nil {
		return nil, fmt.Errorf("read %s@%s to check %s's release clock: %w; try again", rc.repo, shortSHA(sha), rc.repo, err)
	}
	var files []string
	for _, f := range info.Files {
		files = append(files, f.Name)
	}
	rc.files[sha] = files
	return files, nil
}

// problems judges one repo's landed commits on its default branch.
func (rc *repoClock) problems(landed []issues.CommitInfo) ([]string, error) {
	if err := rc.load(); err != nil {
		return nil, err
	}
	for _, c := range landed {
		var files []string
		for _, f := range c.Files {
			files = append(files, f.Name)
		}
		rc.files[c.SHA] = files
	}
	var bad []string
	for _, c := range landed {
		comps, err := rc.componentsOf(c)
		if err != nil {
			return nil, err
		}
		var unshipped []string
		for _, comp := range comps {
			ok, since, err := rc.ships(c, comp)
			if err != nil {
				return nil, err
			}
			switch {
			case ok:
			case rc.byFolder:
				unshipped = append(unshipped, fmt.Sprintf("top-level %s %s", comp.Name, since))
			default:
				unshipped = append(unshipped, fmt.Sprintf("%s %s (paths: %s)", comp.Name, since, strings.Join(comp.Paths, " ")))
			}
		}
		if len(unshipped) == 0 {
			continue
		}
		bad = append(bad, fmt.Sprintf("- %s@%s %q: %s; no release has it, and no kept commit after the release changes: %s",
			rc.repo, c.SHA, commitSubject(c.Message), rc.clock.Judge(c.Message).Reason, strings.Join(unshipped, "; ")))
	}
	if len(bad) == 0 {
		return nil, nil
	}
	out := append([]string{fmt.Sprintf("%s's cliff.toml skips these landed commits, and the release clock would not ship their changes:", rc.repo)}, bad...)
	if rc.byFolder {
		prefixes := strings.Join(rc.prefixes, ", ")
		if prefixes == "" {
			prefixes = "none"
		}
		out = append(out, fmt.Sprintf("%s lists no component paths in %s, so each top-level folder was judged as a component, against every release tag prefix (%s); its release clock may ship more than that.", rc.repo, issues.CandidateWorkflow, prefixes))
	} else {
		out = append(out, fmt.Sprintf("%s's components and their paths are read from %s.", rc.repo, issues.CandidateWorkflow))
	}
	return append(out, fmt.Sprintf("%s's cliff.toml keeps commits that match: %s", rc.repo, strings.Join(rc.clock.Accepted(), "; "))), nil
}

// cancelReverts follows the candidate script over the commits after a release tag, newest first: a revert that nothing
// newer has cancelled cancels each commit of the range it names, and both leave the judgement. Reverting a revert
// brings the first commit back.
func cancelReverts(newestFirst []issues.CommitInfo) map[string]bool {
	cancelled, skipped := map[string]bool{}, map[string]bool{}
	for _, r := range newestFirst {
		subject := commitSubject(r.Message)
		if !revertSubject.MatchString(subject) || cancelled[r.SHA] {
			continue
		}
		var refs []string
		for _, m := range revertedInMessage.FindAllStringSubmatch(r.Message, -1) {
			refs = append(refs, m[1])
		}
		for _, m := range revertedInSubject.FindAllStringSubmatch(subject, -1) {
			refs = append(refs, m[1])
		}
		for _, c := range newestFirst {
			if c.SHA == r.SHA || !slices.ContainsFunc(refs, func(ref string) bool { return namesCommit(ref, c.SHA) }) {
				continue
			}
			cancelled[c.SHA] = true
			skipped[c.SHA], skipped[r.SHA] = true, true
		}
	}
	return skipped
}

func commitSubject(message string) string {
	subject, _, _ := strings.Cut(message, "\n")
	return strings.TrimSpace(subject)
}
