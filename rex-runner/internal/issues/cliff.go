package issues

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

// CliffVersion is the git-cliff whose commit handling ReleaseClock follows: the one the release clocks pin
// (release/next-candidate.sh). testdata/cliff-golden.json holds its verdicts on a corpus of messages.
const CliffVersion = "2.14.2"

// ReleaseClock is what a repo's cliff.toml says about commits: which ones git-cliff keeps, and so counts towards the
// next version, and which it skips. It covers the [git] settings the release-clock repos use: conventional_commits,
// filter_unconventional, commit_preprocessors and commit_parsers with message, body, group and skip.
type ReleaseClock struct {
	conventional         bool
	filterUnconventional bool
	preprocessors        []cliffPreprocessor
	parsers              []cliffParser
	// ignored are the commit_preprocessors that run a command. The check does not run them: each repo's command
	// only turns a skipped commit into a kept one, so judging without it can refuse more, never less.
	ignored []string
}

type cliffPreprocessor struct {
	pattern *regexp.Regexp
	replace string
}

type cliffParser struct {
	message, body *regexp.Regexp
	group         *string
	skip          bool
}

type cliffFile struct {
	Git struct {
		ConventionalCommits  *bool `toml:"conventional_commits"`
		FilterUnconventional *bool `toml:"filter_unconventional"`
		CommitPreprocessors  []struct {
			Pattern        string  `toml:"pattern"`
			Replace        *string `toml:"replace"`
			ReplaceCommand *string `toml:"replace_command"`
		} `toml:"commit_preprocessors"`
		CommitParsers []struct {
			Message *string `toml:"message"`
			Body    *string `toml:"body"`
			Group   *string `toml:"group"`
			Skip    bool    `toml:"skip"`
		} `toml:"commit_parsers"`
	} `toml:"git"`
}

// cliffNeutralKeys are [git] keys that choose tags, order or links, never which commits git-cliff keeps.
var cliffNeutralKeys = []string{"tag_pattern", "skip_tags", "ignore_tags", "count_tags", "limit_tags", "use_branch_tags", "sort_commits", "link_parsers"}

// ParseReleaseClock reads a cliff.toml. Any other [git] setting is an error that names it: the check cannot follow
// it as git-cliff would.
func ParseReleaseClock(data []byte) (ReleaseClock, error) {
	var f cliffFile
	md, err := toml.Decode(string(data), &f)
	if err != nil {
		return ReleaseClock{}, err
	}
	for _, k := range md.Undecoded() {
		if len(k) < 2 || k[0] != "git" || slices.Contains(cliffNeutralKeys, k[1]) {
			continue
		}
		return ReleaseClock{}, fmt.Errorf("it sets %s, which the done check does not follow", k)
	}
	if !md.IsDefined("git", "commit_parsers") {
		return ReleaseClock{}, fmt.Errorf("it sets no git.commit_parsers, and the done check does not follow git-cliff's default parsers")
	}
	g := f.Git
	// Both default to true in git-cliff.
	rc := ReleaseClock{conventional: g.ConventionalCommits == nil || *g.ConventionalCommits, filterUnconventional: g.FilterUnconventional == nil || *g.FilterUnconventional}
	for i, p := range g.CommitPreprocessors {
		if p.Replace == nil {
			if p.ReplaceCommand != nil {
				rc.ignored = append(rc.ignored, fmt.Sprintf("commit_preprocessors[%d] (%s runs %q)", i, p.Pattern, *p.ReplaceCommand))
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
		cp := cliffParser{group: p.Group, skip: p.Skip}
		for _, r := range []struct {
			name string
			src  *string
			dst  **regexp.Regexp
		}{{"message", p.Message, &cp.message}, {"body", p.Body, &cp.body}} {
			if r.src == nil {
				continue
			}
			re, err := regexp.Compile(*r.src)
			if err != nil {
				return ReleaseClock{}, fmt.Errorf("git.commit_parsers[%d].%s: %w", i, r.name, err)
			}
			*r.dst = re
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
	// Reason says why a commit is skipped.
	Reason string
}

// Judge says what git-cliff does with a commit with this message. It follows git-cliff's Commit::process: the
// preprocessors, the conventional parse, then the commit parsers in order, the first that matches deciding.
func (rc ReleaseClock) Judge(message string) Verdict {
	for _, p := range rc.preprocessors {
		message = p.pattern.ReplaceAllString(message, p.replace)
	}
	body, conventional := "", false
	if rc.conventional {
		body, conventional = parseConventional(message)
		if !conventional && rc.filterUnconventional {
			return Verdict{Reason: "it is not a conventional commit (type(scope): description, then a blank line before any body)"}
		}
	}
	trimmed := strings.TrimSpace(message)
	for i, p := range rc.parsers {
		if p.message == nil && p.body == nil {
			continue
		}
		if p.message != nil && !p.message.MatchString(trimmed) {
			continue
		}
		if p.body != nil && !p.body.MatchString(strings.TrimSpace(body)) {
			continue
		}
		if p.skip {
			return Verdict{Reason: fmt.Sprintf("commit_parsers[%d] (%s) skips it", i, p.describe())}
		}
		v := Verdict{Kept: true}
		if p.group != nil {
			v.Group = *p.group
		}
		return v
	}
	// No parser matched: git-cliff keeps the commit, with no group.
	return Verdict{Kept: true}
}

func (p cliffParser) describe() string {
	var parts []string
	if p.message != nil {
		parts = append(parts, "message "+p.message.String())
	}
	if p.body != nil {
		parts = append(parts, "body "+p.body.String())
	}
	return strings.Join(parts, ", ")
}

// Accepted lists the parsers that keep a commit, as "message ^feat → Features", in order, and what else decides.
func (rc ReleaseClock) Accepted() []string {
	var out []string
	for _, p := range rc.parsers {
		if p.skip || (p.message == nil && p.body == nil) {
			continue
		}
		line := p.describe()
		if p.group != nil {
			line += " → " + strings.TrimSpace(htmlComment.ReplaceAllString(*p.group, ""))
		}
		out = append(out, line)
	}
	if rc.conventional && rc.filterUnconventional {
		out = append(out, "each only as a conventional commit: type(scope): description")
	}
	for _, p := range rc.preprocessors {
		out = append(out, fmt.Sprintf("after the rewrite %s → %s", p.pattern, p.replace))
	}
	if len(rc.ignored) > 0 {
		out = append(out, "judged without "+strings.Join(rc.ignored, ", ")+", which can only keep more")
	}
	return out
}

var htmlComment = regexp.MustCompile(`<!--.*?-->`)

// parseConventional follows git-conventional's grammar (crate-ci/git-conventional, src/parser.rs), as git-cliff
// parses a message, and returns its body:
//
//	<message> ::= <summary>, <newline>+, <body>, (<newline>+, <footer>)* | <summary>, (<newline>+, <footer>)* | <summary>, <newline>*
//	<summary> ::= <type>, ["(", <scope>, ")"], ["!"], ":", <whitespace>*, <text>
//	<footer>  ::= ("BREAKING CHANGE" | <type>), (":" | " #"), <whitespace>*, <value>
//
// A body or footer must begin a blank line after the summary, and the body ends at the first footer after a blank line.
func parseConventional(s string) (body string, ok bool) {
	i := strings.IndexFunc(s, func(r rune) bool { return !typeRune(r) })
	if i <= 0 {
		return "", false // no type, or a type and nothing after it
	}
	s = s[i:]
	if strings.HasPrefix(s, "(") {
		end := strings.IndexFunc(s[1:], func(r rune) bool { return r == '\n' || r == '\r' || r == '(' || r == ')' })
		if end <= 0 || s[1+end] != ')' {
			return "", false
		}
		s = s[end+2:]
	}
	s = strings.TrimPrefix(s, "!")
	if !strings.HasPrefix(s, ":") {
		return "", false
	}
	s = strings.TrimLeftFunc(s[1:], unicode.IsSpace)
	text := strings.IndexAny(s, "\r\n")
	if text < 0 {
		text = len(s)
	}
	if text == 0 {
		return "", false
	}
	s = s[text:]
	// The summary ends the message or its line, and the next line is blank.
	for range 2 {
		if s, ok = lineEndingOrEOF(s); !ok {
			return "", false
		}
	}
	s = skipLineEndings(s)
	offset, priorEmpty := 0, true
	for _, line := range linesWithTerminator(s) {
		if priorEmpty && footerStart(strings.TrimRightFunc(line, unicode.IsSpace)) {
			break
		}
		priorEmpty = strings.TrimSpace(line) == ""
		offset += len(line)
	}
	body, s = strings.TrimRightFunc(s[:offset], unicode.IsSpace), s[offset:]
	for s != "" {
		rest, ok := footerHead(s)
		if !ok {
			break
		}
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if rest == "" {
			return "", false // a footer with no value
		}
		offset := 0
		for n, line := range linesWithTerminator(rest) {
			if n > 0 && footerStart(strings.TrimRightFunc(line, unicode.IsSpace)) {
				break
			}
			offset += len(line)
		}
		s = rest[offset:]
	}
	return body, skipLineEndings(s) == ""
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

func skipLineEndings(s string) string {
	for {
		rest, ok := lineEnding(s)
		if !ok {
			return s
		}
		s = rest
	}
}

// linesWithTerminator splits s after each "\n", keeping it.
func linesWithTerminator(s string) []string {
	var out []string
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			return append(out, s)
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// footerHead reads a footer's token and separator and returns what follows.
func footerHead(s string) (rest string, ok bool) {
	token := "BREAKING CHANGE"
	if !strings.HasPrefix(s, token) {
		i := strings.IndexFunc(s, func(r rune) bool { return !typeRune(r) })
		if i < 0 {
			i = len(s)
		}
		if i == 0 {
			return s, false
		}
		token = s[:i]
	}
	rest = s[len(token):]
	switch {
	case strings.HasPrefix(rest, ":"):
		return rest[1:], true
	case strings.HasPrefix(rest, " #"):
		return rest[2:], true
	}
	return s, false
}

func footerStart(line string) bool {
	_, ok := footerHead(line)
	return ok
}
