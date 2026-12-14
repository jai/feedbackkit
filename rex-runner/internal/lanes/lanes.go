// Package lanes lists the workflows a merge to a repo's default branch starts: every workflow whose `on.push` filter
// matches that branch and the diff's changed files. It reads each workflow's own filter, so a pre-merge lane list
// can't miss a lane nobody typed (jai/prhub#173 missed test-ui-ios; jai/feedbackkit#90 missed lint-kit).
//
// It matches release/pr-lanes.mjs in jai/prhub (#178): the diff is base...head with renames as a delete and an add,
// the workflows are base's and head's together, and a filter it can't read is an error rather than a skipped lane.
//
// Like pr-lanes.mjs, it reads base's and head's workflow files separately, so a lane only the merged file starts (base
// widens one filter of a file and head another) is missed; such a merge is rare.
package lanes

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Filter keys GitHub reads under on.push.
var pushFilters = map[string]bool{
	"branches": true, "branches-ignore": true, "tags": true, "tags-ignore": true, "paths": true, "paths-ignore": true,
}

// Triggers is what this package reads of a workflow's `on`: whether workflow_dispatch can start it, and its push
// filters. Push is nil when the workflow has no push trigger, and empty when push has no filter.
type Triggers struct {
	Dispatch bool
	Push     map[string][]string
}

// Lane is one workflow file a merge starts.
type Lane struct {
	File string `json:"file"`
	// Dispatch: head's copy of the file has workflow_dispatch, so it can run on a branch before the merge.
	Dispatch bool `json:"dispatch"`
	// BaseOnly: only base has this file (the diff deletes or renames it), so it can't be dispatched at head.
	BaseOnly bool `json:"base_only,omitempty"`
}

// GlobRegexp is a GitHub filter pattern as a regexp: `**` crosses `/`, `*` does not. Patterns with ?, +, [ or ] are
// refused (and { }, in case GitHub expands braces), since a wrong reading would drop a lane.
func GlobRegexp(pattern string) (*regexp.Regexp, error) {
	if strings.ContainsAny(pattern, "?+[]{}") {
		return nil, fmt.Errorf("unsupported filter pattern %q", pattern)
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case pattern[i] == '*':
			b.WriteString("[^/]*")
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// Matches applies GitHub's rule: patterns are read in order, `!` excludes again, and the last one that matches wins.
func Matches(patterns []string, value string) (bool, error) {
	hit := false
	for _, pattern := range patterns {
		negated := strings.HasPrefix(pattern, "!")
		re, err := GlobRegexp(strings.TrimPrefix(pattern, "!"))
		if err != nil {
			return false, err
		}
		if re.MatchString(value) {
			hit = !negated
		}
	}
	return hit, nil
}

// RunsOnPush says whether a push of files to branch starts a workflow with these push filters.
func RunsOnPush(push map[string][]string, files []string, branch string) (bool, error) {
	if push == nil {
		return false, nil
	}
	branches, hasBranches := push["branches"]
	ignored, hasIgnored := push["branches-ignore"]
	_, hasTags := push["tags"]
	_, hasTagsIgnore := push["tags-ignore"]
	switch {
	case hasBranches || hasIgnored:
		if hasBranches {
			if ok, err := Matches(branches, branch); err != nil || !ok {
				return false, err
			}
		}
		if hasIgnored {
			if ok, err := Matches(ignored, branch); err != nil || ok {
				return false, err
			}
		}
	case hasTags || hasTagsIgnore:
		return false, nil // Tags only: a branch push never starts it.
	}
	if paths, ok := push["paths"]; ok {
		for _, file := range files {
			if hit, err := Matches(paths, file); err != nil || hit {
				return hit, err
			}
		}
		return false, nil
	}
	if ignore, ok := push["paths-ignore"]; ok {
		for _, file := range files {
			if hit, err := Matches(ignore, file); err != nil || !hit {
				return !hit, err
			}
		}
		return false, nil
	}
	return true, nil
}

// Lanes lists the workflow files ({file: text}) that a push of files to branch starts, sorted, each with whether it
// can be dispatched.
func Lanes(workflows map[string]string, files []string, branch string) ([]Lane, error) {
	var found []Lane
	for file, text := range workflows {
		t, err := ParseTriggers(text, file)
		if err != nil {
			return nil, err
		}
		runs, err := RunsOnPush(t.Push, files, branch)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if runs {
			found = append(found, Lane{File: file, Dispatch: t.Dispatch})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].File < found[j].File })
	return found, nil
}

// Union lists the lanes of files under base's workflows and head's, together: either may have a lane or a wider
// filter the other lacks. A lane is dispatchable when head's copy has workflow_dispatch.
func Union(base, head map[string]string, files []string, branch string) ([]Lane, error) {
	byFile := map[string]Lane{}
	for _, workflows := range []map[string]string{base, head} {
		found, err := Lanes(workflows, files, branch)
		if err != nil {
			return nil, err
		}
		for _, lane := range found {
			text, inHead := head[lane.File]
			out := Lane{File: lane.File, BaseOnly: !inHead}
			if inHead {
				t, err := ParseTriggers(text, lane.File)
				if err != nil {
					return nil, err
				}
				out.Dispatch = t.Dispatch
			}
			byFile[lane.File] = out
		}
	}
	out := make([]Lane, 0, len(byFile))
	for _, lane := range byFile {
		out = append(out, lane)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

var (
	onKey      = regexp.MustCompile(`^(?:on|"on"|'on'):(?:\s+(.*))?$`)
	mappingKey = regexp.MustCompile(`^([\w-]+|"[\w-]+"|'[\w-]+'):(?:\s+(.*))?$`)
)

// ParseTriggers reads a workflow's `on`: the scalar (`on: push`), list (`on: [push, workflow_dispatch]`) and block
// forms, with push filters as flow lists (`paths: ["a/**", b]`, one or several lines) or block lists (`- a/**`). Any
// shape of on.push it can't read is an error, so a lane is never dropped by a misreading.
func ParseTriggers(text, file string) (Triggers, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start := -1
	var inline string
	for i, line := range lines {
		if m := onKey.FindStringSubmatch(line); m != nil {
			start, inline = i, stripComment(m[1])
			break
		}
	}
	if start < 0 {
		return Triggers{}, fmt.Errorf("%s: no top-level on:", file)
	}
	if inline != "" {
		events, err := inlineEvents(inline)
		if err != nil {
			return Triggers{}, fmt.Errorf("%s: on: %w", file, err)
		}
		t := Triggers{}
		for _, e := range events {
			switch e {
			case "push":
				t.Push = map[string][]string{}
			case "workflow_dispatch":
				t.Dispatch = true
			}
		}
		return t, nil
	}
	type event struct {
		name   string
		inline string
		lines  []string
	}
	var events []*event
	indent := -1
	for _, line := range lines[start+1:] {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.HasPrefix(line, "\t") {
			return Triggers{}, fmt.Errorf("%s: tab indentation in on:", file)
		}
		lead := len(line) - len(strings.TrimLeft(line, " "))
		if lead == 0 {
			break
		}
		if indent < 0 {
			indent = lead
		}
		switch {
		case lead == indent && !strings.HasPrefix(strings.TrimSpace(line), "- "):
			m := mappingKey.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				return Triggers{}, fmt.Errorf("%s: unexpected line in on: %q", file, line)
			}
			events = append(events, &event{name: strings.Trim(m[1], `"'`), inline: stripComment(m[2])})
		case len(events) > 0 && (lead > indent || strings.HasPrefix(strings.TrimSpace(line), "- ")):
			// An event's own lines, including a block list at the event's indent (`schedule:` then `- cron:`).
			e := events[len(events)-1]
			e.lines = append(e.lines, line)
		default:
			return Triggers{}, fmt.Errorf("%s: unexpected line in on: %q", file, line)
		}
	}
	if len(events) == 0 {
		return Triggers{}, fmt.Errorf("%s: on: has no events", file)
	}
	t := Triggers{}
	for _, e := range events {
		switch e.name {
		case "workflow_dispatch":
			t.Dispatch = true
		case "push":
			if t.Push != nil {
				return Triggers{}, fmt.Errorf("%s: on.push given twice", file)
			}
			switch e.inline {
			case "", "{}", "null", "~":
			default:
				return Triggers{}, fmt.Errorf("%s: on.push has an inline value this command can't read: %q", file, e.inline)
			}
			push, err := parsePush(e.lines, file)
			if err != nil {
				return Triggers{}, err
			}
			t.Push = push
		}
	}
	return t, nil
}

func parsePush(lines []string, file string) (map[string][]string, error) {
	push := map[string][]string{}
	indent := -1
	var key string   // the filter whose list is being read
	var open string  // a flow list still missing its `]`
	pending := false // key has no value yet: block items follow
	finish := func() error {
		if open != "" {
			return fmt.Errorf("%s: on.push.%s: unterminated [..] list", file, key)
		}
		if pending && len(push[key]) == 0 {
			return fmt.Errorf("%s: on.push.%s has no patterns", file, key)
		}
		pending = false
		return nil
	}
	for _, line := range lines {
		lead := len(line) - len(strings.TrimLeft(line, " "))
		body := strings.TrimSpace(line)
		if open != "" {
			open += " " + stripLineComment(body)
			if items, done, err := flowList(open); err != nil {
				return nil, fmt.Errorf("%s: on.push.%s: %w", file, key, err)
			} else if done {
				push[key], open = items, ""
			}
			continue
		}
		if indent < 0 {
			indent = lead
		}
		item := strings.HasPrefix(body, "- ") || body == "-"
		switch {
		case item && pending && lead >= indent:
			value, err := scalar(strings.TrimSpace(strings.TrimPrefix(body, "-")))
			if err != nil {
				return nil, fmt.Errorf("%s: on.push.%s: %w", file, key, err)
			}
			push[key] = append(push[key], value)
		case lead == indent && !item:
			if err := finish(); err != nil {
				return nil, err
			}
			m := mappingKey.FindStringSubmatch(body)
			if m == nil || !pushFilters[strings.Trim(m[1], `"'`)] {
				return nil, fmt.Errorf("%s: on.push line this command can't read: %q", file, line)
			}
			key = strings.Trim(m[1], `"'`)
			if _, dup := push[key]; dup {
				return nil, fmt.Errorf("%s: on.push.%s given twice", file, key)
			}
			value := stripLineComment(m[2])
			if value == "" || strings.HasPrefix(value, "#") {
				push[key], pending = []string{}, true
				continue
			}
			items, done, err := flowList(value)
			if err != nil {
				return nil, fmt.Errorf("%s: on.push.%s: %w", file, key, err)
			}
			if done {
				push[key] = items
			} else {
				push[key], open = []string{}, value
			}
		default:
			return nil, fmt.Errorf("%s: on.push line this command can't read: %q", file, line)
		}
	}
	if err := finish(); err != nil {
		return nil, err
	}
	return push, nil
}

// flowList reads `[a, "b", 'c']` with an optional trailing comment. done is false when the `]` hasn't come yet.
func flowList(text string) (items []string, done bool, err error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "[") {
		return nil, false, fmt.Errorf("expected a [..] list or block list, got %q", text)
	}
	var (
		cur   strings.Builder
		quote byte
		parts []string
	)
	end := -1
	for i := 1; i < len(text) && end < 0; i++ {
		c := text[i]
		switch {
		case quote != 0:
			cur.WriteByte(c)
			if c == quote {
				if quote == '\'' && i+1 < len(text) && text[i+1] == '\'' {
					cur.WriteByte(text[i+1])
					i++
				} else {
					quote = 0
				}
			}
		case c == '"' || c == '\'':
			quote = c
			cur.WriteByte(c)
		case c == ',':
			parts = append(parts, cur.String())
			cur.Reset()
		case c == ']':
			parts = append(parts, cur.String())
			end = i
		case c == '[' || c == '{' || c == '}':
			return nil, false, fmt.Errorf("can't read the list %q", text)
		default:
			cur.WriteByte(c)
		}
	}
	if end < 0 {
		if quote != 0 {
			return nil, false, fmt.Errorf("can't read the list %q", text)
		}
		return nil, false, nil
	}
	if rest := strings.TrimSpace(text[end+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
		return nil, false, fmt.Errorf("can't read the list %q", text)
	}
	if len(parts) == 1 && strings.TrimSpace(parts[0]) == "" {
		return []string{}, true, nil
	}
	for _, part := range parts {
		value, err := scalar(strings.TrimSpace(part))
		if err != nil {
			return nil, false, fmt.Errorf("can't read the list %q: %w", text, err)
		}
		items = append(items, value)
	}
	return items, true, nil
}

// scalar reads one quoted or plain YAML scalar with an optional trailing comment. A plain scalar that YAML would read
// as something else (an alias, tag, anchor or block) is refused.
func scalar(text string) (string, error) {
	if text == "" {
		return "", fmt.Errorf("empty pattern")
	}
	switch text[0] {
	case '"':
		end := strings.IndexByte(text[1:], '"')
		if end < 0 || strings.Contains(text[1:end+1], `\`) {
			return "", fmt.Errorf("can't read %s", text)
		}
		if rest := strings.TrimSpace(text[end+2:]); rest != "" && !strings.HasPrefix(rest, "#") {
			return "", fmt.Errorf("can't read %s", text)
		}
		return text[1 : end+1], nil
	case '\'':
		var b strings.Builder
		for i := 1; i < len(text); i++ {
			if text[i] != '\'' {
				b.WriteByte(text[i])
				continue
			}
			if i+1 < len(text) && text[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			if rest := strings.TrimSpace(text[i+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
				return "", fmt.Errorf("can't read %s", text)
			}
			return b.String(), nil
		}
		return "", fmt.Errorf("can't read %s", text)
	case '*', '!', '&', '|', '>', '%', '@', '`', '{', '[', '-', '?', ':', ',', '#':
		if text[0] != '-' || len(text) == 1 || text[1] == ' ' {
			return "", fmt.Errorf("quote the pattern %s: YAML doesn't read it as plain text", text)
		}
	}
	value := stripComment(text)
	if strings.Contains(value, ": ") || strings.HasSuffix(value, ":") {
		return "", fmt.Errorf("can't read %s", text)
	}
	return value, nil
}

// inlineEvents reads `on: push` or `on: [push, workflow_dispatch]`.
func inlineEvents(text string) ([]string, error) {
	if strings.HasPrefix(text, "[") {
		items, done, err := flowList(text)
		if err != nil {
			return nil, err
		}
		if !done {
			return nil, fmt.Errorf("unterminated list %q", text)
		}
		return items, nil
	}
	if len(text) > 1 && (text[0] == '"' || text[0] == '\'') && text[len(text)-1] == text[0] {
		text = text[1 : len(text)-1]
	}
	if !regexp.MustCompile(`^[\w-]+$`).MatchString(text) {
		return nil, fmt.Errorf("can't read %q", text)
	}
	return []string{text}, nil
}

// stripComment drops a trailing ` # comment` from a plain value.
func stripComment(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "#") {
		return ""
	}
	if i := strings.Index(text, " #"); i >= 0 {
		text = text[:i]
	}
	if i := strings.Index(text, "\t#"); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}

// stripLineComment drops a ` # comment` outside quotes from one line of YAML, so a comment inside a multi-line list
// can't add patterns.
func stripLineComment(text string) string {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t'):
			return strings.TrimSpace(text[:i])
		}
	}
	return strings.TrimSpace(text)
}
