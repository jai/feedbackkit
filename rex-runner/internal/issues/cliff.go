package issues

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

// ReleaseClock is what a repo's cliff.toml says about commits: the [git] keys git-cliff uses to keep a commit, which
// counts towards the next version, or to skip it. It follows git-cliff 2.14's commit processing and the conventional
// commit grammar of its git-conventional parser. Keys the file leaves out take git-cliff's defaults.
type ReleaseClock struct {
	conventional         bool
	requireConventional  bool
	filterUnconventional bool
	splitCommits         bool
	protectBreaking      bool
	filterCommits        bool
	failOnUnmatched      bool
	preprocessors        []cliffPreprocessor
	parsers              []cliffParser
}

type cliffPreprocessor struct {
	pattern *regexp.Regexp
	replace string
}

type cliffParser struct {
	sha                          string
	message, body, footer, field *regexp.Regexp
	fieldName                    string
	group                        *string
	skip, cont                   bool
}

type cliffFile struct {
	Git struct {
		ProcessingOrder        []string `toml:"processing_order"`
		ConventionalCommits    bool     `toml:"conventional_commits"`
		RequireConventional    bool     `toml:"require_conventional"`
		FilterUnconventional   bool     `toml:"filter_unconventional"`
		SplitCommits           bool     `toml:"split_commits"`
		ProtectBreakingCommits bool     `toml:"protect_breaking_commits"`
		FilterCommits          bool     `toml:"filter_commits"`
		FailOnUnmatchedCommit  bool     `toml:"fail_on_unmatched_commit"`
		CommitPreprocessors    []struct {
			Pattern        string  `toml:"pattern"`
			Replace        *string `toml:"replace"`
			ReplaceCommand *string `toml:"replace_command"`
		} `toml:"commit_preprocessors"`
		CommitParsers []struct {
			SHA      string  `toml:"sha"`
			Message  *string `toml:"message"`
			Body     *string `toml:"body"`
			Footer   *string `toml:"footer"`
			Group    *string `toml:"group"`
			Skip     bool    `toml:"skip"`
			Continue bool    `toml:"continue"`
			Field    *string `toml:"field"`
			Pattern  *string `toml:"pattern"`
		} `toml:"commit_parsers"`
	} `toml:"git"`
}

// cliffDefaults is the [git] part of the default config git-cliff 2.14 starts from (config/cliff.toml in its source):
// a repo's cliff.toml overrides each key it sets.
const cliffDefaults = `[git]
conventional_commits = true
filter_unconventional = true
require_conventional = false
split_commits = false
commit_preprocessors = []
protect_breaking_commits = false
commit_parsers = [
    { message = "^feat", group = "<!-- 0 -->🚀 Features" },
    { message = "^fix", group = "<!-- 1 -->🐛 Bug Fixes" },
    { message = "^doc", group = "<!-- 3 -->📚 Documentation" },
    { message = "^perf", group = "<!-- 4 -->⚡ Performance" },
    { message = "^refactor", group = "<!-- 2 -->🚜 Refactor" },
    { message = "^style", group = "<!-- 5 -->🎨 Styling" },
    { message = "^test", group = "<!-- 6 -->🧪 Testing" },
    { message = "^chore\\(release\\): prepare for", skip = true },
    { message = "^chore\\(deps.*\\)", skip = true },
    { message = "^chore\\(pr\\)", skip = true },
    { message = "^chore\\(pull\\)", skip = true },
    { message = "^chore|^ci", group = "<!-- 7 -->⚙️ Miscellaneous Tasks" },
    { body = ".*security", group = "<!-- 8 -->🛡️ Security" },
    { message = "^revert", group = "<!-- 9 -->◀️ Revert" },
    { message = ".*", group = "<!-- 10 -->💼 Other" },
]
filter_commits = false
fail_on_unmatched_commit = false
`

// ParseReleaseClock reads a cliff.toml. A setting this check cannot follow as git-cliff would (processing_order, a
// replace_command preprocessor, a parser on a field other than body) is an error, never a guess.
func ParseReleaseClock(data []byte) (ReleaseClock, error) {
	var def, f cliffFile
	if _, err := toml.Decode(cliffDefaults, &def); err != nil {
		return ReleaseClock{}, fmt.Errorf("git-cliff defaults: %w", err)
	}
	md, err := toml.Decode(string(data), &f)
	if err != nil {
		return ReleaseClock{}, err
	}
	// Each key the file leaves out takes the default; a list the file sets replaces the default's.
	g, d := &f.Git, def.Git
	for _, k := range []struct {
		key      string
		dst, src *bool
	}{
		{"conventional_commits", &g.ConventionalCommits, &d.ConventionalCommits},
		{"require_conventional", &g.RequireConventional, &d.RequireConventional},
		{"filter_unconventional", &g.FilterUnconventional, &d.FilterUnconventional},
		{"split_commits", &g.SplitCommits, &d.SplitCommits},
		{"protect_breaking_commits", &g.ProtectBreakingCommits, &d.ProtectBreakingCommits},
		{"filter_commits", &g.FilterCommits, &d.FilterCommits},
		{"fail_on_unmatched_commit", &g.FailOnUnmatchedCommit, &d.FailOnUnmatchedCommit},
	} {
		if !md.IsDefined("git", k.key) {
			*k.dst = *k.src
		}
	}
	if !md.IsDefined("git", "commit_preprocessors") {
		g.CommitPreprocessors = d.CommitPreprocessors
	}
	if !md.IsDefined("git", "commit_parsers") {
		g.CommitParsers = d.CommitParsers
	}
	if len(g.ProcessingOrder) > 0 {
		return ReleaseClock{}, fmt.Errorf("git.processing_order is set, and the done check follows only git-cliff's default order")
	}
	rc := ReleaseClock{
		conventional: g.ConventionalCommits, requireConventional: g.RequireConventional,
		filterUnconventional: g.FilterUnconventional, splitCommits: g.SplitCommits,
		protectBreaking: g.ProtectBreakingCommits, filterCommits: g.FilterCommits, failOnUnmatched: g.FailOnUnmatchedCommit,
	}
	for i, p := range g.CommitPreprocessors {
		if p.Replace == nil {
			if p.ReplaceCommand != nil {
				return ReleaseClock{}, fmt.Errorf("git.commit_preprocessors[%d] uses replace_command, which the done check does not run", i)
			}
			continue
		}
		re, err := regexp.Compile(p.Pattern)
		if err != nil {
			return ReleaseClock{}, fmt.Errorf("git.commit_preprocessors[%d].pattern: %w", i, err)
		}
		rc.preprocessors = append(rc.preprocessors, cliffPreprocessor{pattern: re, replace: *p.Replace})
	}
	for i, p := range g.CommitParsers {
		cp := cliffParser{sha: strings.ToLower(p.SHA), group: p.Group, skip: p.Skip, cont: p.Continue}
		for _, r := range []struct {
			name string
			src  *string
			dst  **regexp.Regexp
		}{{"message", p.Message, &cp.message}, {"body", p.Body, &cp.body}, {"footer", p.Footer, &cp.footer}} {
			if r.src == nil {
				continue
			}
			re, err := regexp.Compile(*r.src)
			if err != nil {
				return ReleaseClock{}, fmt.Errorf("git.commit_parsers[%d].%s: %w", i, r.name, err)
			}
			*r.dst = re
		}
		if p.Field != nil && p.Pattern != nil {
			if *p.Field != "body" {
				return ReleaseClock{}, fmt.Errorf("git.commit_parsers[%d] matches field %q, which the done check cannot read", i, *p.Field)
			}
			re, err := regexp.Compile(*p.Pattern)
			if err != nil {
				return ReleaseClock{}, fmt.Errorf("git.commit_parsers[%d].pattern: %w", i, err)
			}
			cp.fieldName, cp.field = *p.Field, re
		}
		rc.parsers = append(rc.parsers, cp)
	}
	return rc, nil
}

// Verdict is what git-cliff does with one commit.
type Verdict struct {
	// Kept says git-cliff keeps the commit, so it counts towards the next version; Group is its group, if any.
	Kept  bool
	Group string
	// Unconventional says the commit is not a conventional commit, and that is why git-cliff drops it (or, with
	// require_conventional, fails).
	Unconventional bool
	// Reason says why a commit is not kept, or why git-cliff would fail on it.
	Reason string
}

// Judge says what git-cliff does with a commit with this SHA and message.
func (rc ReleaseClock) Judge(sha, message string) Verdict {
	v := rc.process(strings.ToLower(sha), message, rc.splitCommits)
	if !v.Kept || !rc.splitCommits {
		return v
	}
	// With split_commits, git-cliff keeps each line of a kept commit that it keeps as a commit of its own.
	processed := rc.preprocess(message)
	var last Verdict
	for _, line := range strings.Split(processed, "\n") {
		if line = strings.TrimSuffix(line, "\r"); line == "" {
			continue
		}
		if last = rc.process(strings.ToLower(sha), line, true); last.Kept {
			return last
		}
	}
	if last.Reason == "" {
		last.Reason = "it has no line to keep"
	}
	return last
}

func (rc ReleaseClock) preprocess(message string) string {
	for _, p := range rc.preprocessors {
		message = p.pattern.ReplaceAllString(message, p.replace)
	}
	return message
}

// process follows git-cliff's Commit::process: preprocessors, the conventional parse, then the commit parsers.
func (rc ReleaseClock) process(sha, message string, split bool) Verdict {
	message = rc.preprocess(message)
	var conv *conventionalCommit
	if rc.conventional {
		c, ok := parseConventional(message)
		if ok {
			conv = &c
		} else if !rc.requireConventional && rc.filterUnconventional && !split {
			return Verdict{Unconventional: true, Reason: "it is not a conventional commit (type(scope): description, then a blank line before any body)"}
		}
	}
	v := rc.parse(sha, message, conv)
	if v.Kept && rc.requireConventional && conv == nil {
		return Verdict{Unconventional: true, Reason: "it is not a conventional commit, and require_conventional fails git-cliff on it"}
	}
	if v.Kept && rc.failOnUnmatched && v.Group == "" {
		return Verdict{Reason: "no commit parser gives it a group, and fail_on_unmatched_commit fails git-cliff on it"}
	}
	return v
}

// parse follows git-cliff's Commit::parse: parsers in order, the first to match decides, unless it continues.
func (rc ReleaseClock) parse(sha, message string, conv *conventionalCommit) Verdict {
	trimmed := strings.TrimSpace(message)
	body, hasBody := "", false
	if conv != nil {
		body, hasBody = conv.body, conv.hasBody
	}
	breaking := conv != nil && conv.breaking
	skips := func(p cliffParser) bool { return p.skip && !(breaking && rc.protectBreaking) }
	group, matched := "", false
	for i, p := range rc.parsers {
		if p.sha != "" && p.sha != sha {
			continue
		}
		checks := 0
		if p.message != nil {
			if !p.message.MatchString(trimmed) {
				continue
			}
			checks++
		}
		if p.body != nil {
			if !p.body.MatchString(strings.TrimSpace(body)) {
				continue
			}
			checks++
		}
		if p.footer != nil {
			if conv == nil {
				continue
			}
			found := false
			for _, f := range conv.footers {
				if p.footer.MatchString(strings.TrimSpace(f)) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
			checks++
		}
		if p.field != nil {
			if !hasBody {
				return Verdict{Reason: fmt.Sprintf("commit_parsers[%d] matches its body, and it has none", i)}
			}
			if !p.field.MatchString(strings.TrimSpace(body)) {
				continue
			}
			checks++
		}
		if checks == 0 && p.sha == "" {
			continue
		}
		if skips(p) {
			return Verdict{Reason: fmt.Sprintf("commit_parsers[%d] (%s) skips it", i, p.describe())}
		}
		if p.cont {
			if p.group != nil {
				group = *p.group
			}
			matched = true
			continue
		}
		if p.group != nil {
			group = *p.group
		}
		return Verdict{Kept: true, Group: group}
	}
	if rc.filterCommits && !matched {
		return Verdict{Reason: "no commit parser matches it, and filter_commits drops it"}
	}
	return Verdict{Kept: true, Group: group}
}

func (p cliffParser) describe() string {
	var parts []string
	if p.sha != "" {
		parts = append(parts, "sha "+p.sha)
	}
	for _, r := range []struct {
		name string
		re   *regexp.Regexp
	}{{"message", p.message}, {"body", p.body}, {"footer", p.footer}, {p.fieldName, p.field}} {
		if r.re != nil {
			parts = append(parts, fmt.Sprintf("%s %s", r.name, r.re))
		}
	}
	return strings.Join(parts, ", ")
}

// Accepted lists the parsers that keep a commit, as "message ^feat → Features", in order.
func (rc ReleaseClock) Accepted() []string {
	var out []string
	for _, p := range rc.parsers {
		if p.skip || p.cont {
			continue
		}
		line := p.describe()
		if p.group != nil {
			line += " → " + strings.TrimSpace(htmlComment.ReplaceAllString(*p.group, ""))
		}
		out = append(out, line)
	}
	if rc.conventional && (rc.filterUnconventional || rc.requireConventional) && !rc.splitCommits {
		out = append(out, "each only as a conventional commit: type(scope): description")
	}
	if len(rc.preprocessors) > 0 {
		var rewrites []string
		for _, p := range rc.preprocessors {
			rewrites = append(rewrites, fmt.Sprintf("%s → %s", p.pattern, p.replace))
		}
		out = append(out, "after the rewrites "+strings.Join(rewrites, "; "))
	}
	return out
}

var htmlComment = regexp.MustCompile(`<!--.*?-->`)

// conventionalCommit is what git-cliff reads from a conventional commit.
type conventionalCommit struct {
	body     string
	hasBody  bool
	footers  []string // "token:value" or "token #value", as git-conventional prints them
	breaking bool
}

// parseConventional follows git-conventional's grammar (crate-ci/git-conventional, src/parser.rs):
//
//	<message> ::= <summary>, <newline>+, <body>, (<newline>+, <footer>)* | <summary>, (<newline>+, <footer>)* | <summary>, <newline>*
//	<summary> ::= <type>, ["(", <scope>, ")"], ["!"], ":", <whitespace>*, <text>
//
// A body or footer must begin a blank line after the summary.
func parseConventional(s string) (conventionalCommit, bool) {
	var c conventionalCommit
	i := strings.IndexFunc(s, func(r rune) bool { return !typeRune(r) })
	if i < 0 {
		return c, false // a type and nothing after it
	}
	if i == 0 {
		return c, false
	}
	s = s[i:]
	if strings.HasPrefix(s, "(") {
		end := strings.IndexFunc(s[1:], func(r rune) bool { return r == '\n' || r == '\r' || r == '(' || r == ')' })
		if end <= 0 || s[1+end] != ')' {
			return c, false
		}
		s = s[end+2:]
	}
	if strings.HasPrefix(s, "!") {
		c.breaking = true
		s = s[1:]
	}
	if !strings.HasPrefix(s, ":") {
		return c, false
	}
	s = strings.TrimLeftFunc(s[1:], unicode.IsSpace)
	text := strings.IndexAny(s, "\r\n")
	if text < 0 {
		text = len(s)
	}
	if text == 0 {
		return c, false
	}
	s = s[text:]
	// The summary ends the message or its line, and the next line is blank.
	for range 2 {
		var ok bool
		if s, ok = lineEndingOrEOF(s); !ok {
			return c, false
		}
	}
	for {
		rest, ok := lineEnding(s)
		if !ok {
			break
		}
		s = rest
	}
	if s != "" {
		// The body runs to the first footer that follows a blank line.
		offset, priorEmpty := 0, true
		for _, line := range linesWithTerminator(s) {
			if priorEmpty && footerStart(strings.TrimRightFunc(line, unicode.IsSpace)) {
				break
			}
			priorEmpty = strings.TrimSpace(line) == ""
			offset += len(line)
		}
		if offset > 0 {
			c.body, c.hasBody = strings.TrimRightFunc(s[:offset], unicode.IsSpace), true
			s = s[offset:]
		}
	}
	for s != "" {
		token, sep, rest, ok := footerHead(s)
		if !ok {
			break
		}
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if rest == "" {
			return c, false // a footer with no value
		}
		offset := 0
		for n, line := range linesWithTerminator(rest) {
			if n > 0 && footerStart(strings.TrimRightFunc(line, unicode.IsSpace)) {
				break
			}
			offset += len(line)
		}
		value := strings.TrimRightFunc(rest[:offset], unicode.IsSpace)
		c.footers = append(c.footers, token+sep+value)
		if token == "BREAKING CHANGE" || token == "BREAKING-CHANGE" {
			c.breaking = true
		}
		s = rest[offset:]
	}
	for {
		rest, ok := lineEnding(s)
		if !ok {
			break
		}
		s = rest
	}
	return c, s == ""
}

// typeRune says whether r can be part of a commit type: anything but a newline, a paren, ':', '!' or whitespace.
func typeRune(r rune) bool {
	return r != '\n' && r != '\r' && r != '(' && r != ')' && r != ':' && r != '!' && !unicode.IsSpace(r)
}

func lineEnding(s string) (string, bool) {
	switch {
	case strings.HasPrefix(s, "\n"):
		return s[1:], true
	case strings.HasPrefix(s, "\r\n"):
		return s[2:], true
	}
	return s, false
}

func lineEndingOrEOF(s string) (string, bool) {
	if s == "" {
		return s, true
	}
	return lineEnding(s)
}

// linesWithTerminator splits s after each "\n", keeping it.
func linesWithTerminator(s string) []string {
	var out []string
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// footerHead reads a footer's token and separator: "BREAKING CHANGE" or a type, then ":" or " #".
func footerHead(s string) (token, sep, rest string, ok bool) {
	if strings.HasPrefix(s, "BREAKING CHANGE") {
		token = "BREAKING CHANGE"
	} else {
		i := strings.IndexFunc(s, func(r rune) bool { return !typeRune(r) })
		if i < 0 {
			i = len(s)
		}
		if i == 0 {
			return "", "", s, false
		}
		token = s[:i]
	}
	rest = s[len(token):]
	switch {
	case strings.HasPrefix(rest, ":"):
		return token, ":", rest[1:], true
	case strings.HasPrefix(rest, " #"):
		return token, " #", rest[2:], true
	}
	return "", "", s, false
}

func footerStart(line string) bool {
	_, _, _, ok := footerHead(line)
	return ok
}
