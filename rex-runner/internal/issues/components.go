package issues

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// CandidateWorkflow cuts a release-clock repo's release candidates: git-cliff, with the repo's cliff.toml, over the
// paths of each component the repo releases on its own (jai/prhub#213).
const CandidateWorkflow = ".github/workflows/generate-release-candidate.yml"

// ReleaseComponent is a part of a repo that the release clock versions on its own: git-cliff counts a commit
// towards its next version when the commit changes a file in its paths, since its newest release tag.
type ReleaseComponent struct {
	Name string
	// TagPrefix starts its release tags: <TagPrefix>X.Y.Z.
	TagPrefix string
	// Paths are as the release config lists them: a file, a folder, or a git-cliff --include-path glob.
	Paths   []string
	matches []*regexp.Regexp
}

// Matches says whether the component's paths include the file.
func (c ReleaseComponent) Matches(file string) bool {
	for _, m := range c.matches {
		if m.MatchString(file) {
			return true
		}
	}
	return false
}

// NewReleaseComponent is a component with those paths, matched as ReleaseComponents matches them.
func NewReleaseComponent(name, prefix string, paths []string) (ReleaseComponent, error) {
	c := ReleaseComponent{Name: name, TagPrefix: prefix, Paths: paths}
	for _, p := range paths {
		p = strings.TrimPrefix(p, "./")
		var expr string
		if strings.ContainsAny(p, "*?[") {
			expr = "^" + globExpr(p) + "$"
		} else {
			// A name is the file, or the folder and everything in it, as release/next-candidate.sh passes it.
			p = strings.TrimSuffix(p, "/")
			expr = "^" + regexp.QuoteMeta(p) + "(/.*)?$"
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return c, fmt.Errorf("component %s: path %q: %w", name, p, err)
		}
		c.matches = append(c.matches, re)
	}
	return c, nil
}

// globExpr turns a git-cliff --include-path glob into a regular expression. git-cliff matches globs with the glob
// crate's default options, where * and ** both match across folders.
func globExpr(glob string) string {
	var b strings.Builder
	for i := 0; i < len(glob); i++ {
		switch ch := glob[i]; ch {
		case '*':
			for i+1 < len(glob) && glob[i+1] == '*' {
				i++
			}
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	return b.String()
}

var (
	// caseArm is one component of a shell `case` that sets the component's git-cliff paths, as in
	// `worker) paths=(--include-path 'worker/**' --include-path 'prompts/**') ;;`.
	caseArm     = regexp.MustCompile(`(?m)^[ \t]*([A-Za-z0-9_.-]+)\)[ \t]*paths=\(([^)]*)\)`)
	includePath = regexp.MustCompile(`--include-path[ \t\n]+(?:'([^']*)'|"([^"]*)"|([^\s'")]+))`)
	sourced     = regexp.MustCompile(`(?m)(?:^|[\s;&|])(?:source|\.)[ \t]+([A-Za-z0-9_./-]+\.sh)\b`)
)

// ReleaseComponents reads a repo's components from its candidate workflow, in either shape the release-clock repos
// use:
//   - a job matrix whose include entries each give component, tag (the release tag prefix; <component>-v when
//     absent) and paths (space-separated names);
//   - shell case arms that set paths=(--include-path '<glob>' ...) per component, in the workflow or in a script it
//     sources, with release tags <component>-v.
//
// It returns no components when the workflow lists none: the repo's clock then takes paths this check does not read.
// read reads another file of the repo; a file that is not there wraps fs.ErrNotExist.
func ReleaseComponents(workflow []byte, read func(path string) ([]byte, error)) ([]ReleaseComponent, error) {
	var root any
	if err := yaml.Unmarshal(workflow, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", CandidateWorkflow, err)
	}
	var out []ReleaseComponent
	for _, entry := range matrixEntries(root) {
		name, _ := entry["component"].(string)
		var paths []string
		switch p := entry["paths"].(type) {
		case string:
			paths = strings.Fields(p)
		case []any:
			for _, v := range p {
				if s, ok := v.(string); ok {
					paths = append(paths, s)
				}
			}
		}
		if name == "" {
			continue
		}
		if len(paths) == 0 {
			return nil, fmt.Errorf("%s: matrix component %s gives no paths this check can read", CandidateWorkflow, name)
		}
		prefix, _ := entry["tag"].(string)
		if prefix == "" {
			prefix = name + "-v"
		}
		c, err := NewReleaseComponent(name, prefix, paths)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) > 0 {
		return out, nil
	}
	texts := []string{stripShellComments(string(workflow))}
	for _, m := range sourced.FindAllStringSubmatch(texts[0], -1) {
		raw, err := read(m[1])
		if err != nil {
			return nil, fmt.Errorf("read %s, which %s sources: %w", m[1], CandidateWorkflow, err)
		}
		texts = append(texts, stripShellComments(string(raw)))
	}
	seen := map[string]bool{}
	listed, captured := 0, 0
	for _, text := range texts {
		listed += len(includePath.FindAllStringIndex(text, -1))
		for _, arm := range caseArm.FindAllStringSubmatch(text, -1) {
			var paths []string
			for _, p := range includePath.FindAllStringSubmatch(arm[2], -1) {
				paths = append(paths, p[1]+p[2]+p[3])
			}
			captured += len(paths)
			if len(paths) == 0 || seen[arm[1]] {
				continue
			}
			seen[arm[1]] = true
			c, err := NewReleaseComponent(arm[1], arm[1]+"-v", paths)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
	}
	// An arm in a shape this reader misses (a|b), or one split across lines) would leave its files in no component.
	if len(out) > 0 && listed > captured {
		return nil, fmt.Errorf("%s and the scripts it sources list %d --include-path, and this check reads %d of them as component paths", CandidateWorkflow, listed, captured)
	}
	return out, nil
}

// matrixEntries are the include entries of every job's strategy.matrix.
func matrixEntries(root any) []map[string]any {
	doc, _ := root.(map[string]any)
	jobs, _ := doc["jobs"].(map[string]any)
	var out []map[string]any
	for _, job := range jobs {
		j, _ := job.(map[string]any)
		strategy, _ := j["strategy"].(map[string]any)
		matrix, _ := strategy["matrix"].(map[string]any)
		include, _ := matrix["include"].([]any)
		for _, e := range include {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

var (
	releaseTag = regexp.MustCompile(`^(.*?)(\d+)\.(\d+)\.(\d+)$`)
	version    = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
)

// NewestReleaseTag is the newest of the tags that are <prefix>X.Y.Z, by version, as release/next-candidate.sh picks
// it (git tag --sort=-v:refname); empty when there is none.
func NewestReleaseTag(tags []string, prefix string) string {
	best, bestV := "", [3]int{-1, -1, -1}
	for _, t := range tags {
		rest, ok := strings.CutPrefix(t, prefix)
		m := version.FindStringSubmatch(rest)
		if !ok || m == nil {
			continue
		}
		v := [3]int{atoi(m[1]), atoi(m[2]), atoi(m[3])}
		if newer(v, bestV) {
			best, bestV = t, v
		}
	}
	return best
}

// Candidates are the candidate tags, rc-<component>-vX.Y.Z-<hash>, of any version above the newest release's
// (release, with prefix), newest version first. Whether one is still being released is for GitHub to say.
func Candidates(tags []string, component, release, prefix string) []string {
	return candidatesWhere(tags, release, prefix, func(name string) bool { return name == component })
}

// FolderCandidates are Candidates for a repo judged by top-level folder, whose candidates are named after the repo's
// kit (rc-kit-v..., rc-sdk-v...), not a folder: a candidate rc-<name>-v... goes with the release prefix <name>-v when
// the repo has that prefix, and with v otherwise.
func FolderCandidates(tags, prefixes []string, release, prefix string) []string {
	return candidatesWhere(tags, release, prefix, func(name string) bool {
		own := name + "-v"
		return own == prefix || prefix == "v" && !slices.Contains(prefixes, own)
	})
}

var candidateTag = regexp.MustCompile(`^rc-(.+)-v(\d+)\.(\d+)\.(\d+)-[0-9a-f]+$`)

func candidatesWhere(tags []string, release, prefix string, named func(string) bool) []string {
	floor := [3]int{-1, -1, -1}
	if m := version.FindStringSubmatch(strings.TrimPrefix(release, prefix)); release != "" && m != nil {
		floor = [3]int{atoi(m[1]), atoi(m[2]), atoi(m[3])}
	}
	type cand struct {
		tag string
		v   [3]int
	}
	var found []cand
	for _, t := range tags {
		if m := candidateTag.FindStringSubmatch(t); m != nil && named(m[1]) {
			if v := [3]int{atoi(m[2]), atoi(m[3]), atoi(m[4])}; newer(v, floor) {
				found = append(found, cand{t, v})
			}
		}
	}
	slices.SortFunc(found, func(a, b cand) int {
		switch {
		case newer(a.v, b.v):
			return -1
		case newer(b.v, a.v):
			return 1
		}
		return strings.Compare(a.tag, b.tag)
	})
	out := make([]string, 0, len(found))
	for _, c := range found {
		out = append(out, c.tag)
	}
	return out
}

// stripShellComments drops shell comments: lines that start with #, and a # after a blank outside quotes to the end
// of its line. A comment can name --include-path without listing a path.
func stripShellComments(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		var quote byte
		for j := 0; j < len(line); j++ {
			switch ch := line[j]; {
			case quote != 0:
				if ch == quote {
					quote = 0
				}
			case ch == '\'' || ch == '"':
				quote = ch
			case ch == '#' && (j == 0 || line[j-1] == ' ' || line[j-1] == '\t'):
				lines[i] = line[:j]
				j = len(line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func newer(a, b [3]int) bool {
	return a[0] > b[0] || a[0] == b[0] && (a[1] > b[1] || a[1] == b[1] && a[2] > b[2])
}

// Literal is the part of a component path before any glob: a file or folder that holds every file the path matches,
// for asking GitHub which commits change it. Empty when the path starts with a glob.
func Literal(path string) (literal string, exact bool) {
	path = strings.TrimPrefix(path, "./")
	i := strings.IndexAny(path, "*?[")
	if i < 0 {
		return strings.TrimSuffix(path, "/"), true
	}
	return strings.TrimSuffix(path[:strings.LastIndex(path[:i], "/")+1], "/"), false
}

// ReleaseTagPrefixes are the prefixes of the tags that are <prefix>X.Y.Z, with prefix ending in v or empty.
func ReleaseTagPrefixes(tags []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tags {
		m := releaseTag.FindStringSubmatch(t)
		if m == nil || m[1] != "" && !strings.HasSuffix(m[1], "v") || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		out = append(out, m[1])
	}
	return out
}

func atoi(s string) int {
	n := 0
	for _, ch := range s {
		n = n*10 + int(ch-'0')
		if n > 1<<30 {
			return 1 << 30
		}
	}
	return n
}
