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
	"io"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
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
	work macWork
	File string `json:"file"`
	Mac  bool   `json:"mac,omitempty"`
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
	return lanesForPush(newRemoteReader(nil), workflows, files, branch)
}

func lanesForPush(reader *remoteReader, workflows map[string]string, files []string, branch string) ([]Lane, error) {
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
			mac, err := walkMac(workflows, file, reader, nil)
			if err != nil {
				return nil, err
			}
			found = append(found, Lane{File: file, Dispatch: t.Dispatch, Mac: mac.kind != noMac, work: mac})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].File < found[j].File })
	return found, nil
}

// Union lists the lanes of files under base's workflows and head's, together: either may have a lane or a wider
// filter the other lacks. A lane is dispatchable when head's copy has workflow_dispatch.
func Union(base, head map[string]string, files []string, branch string) ([]Lane, error) {
	return union(nil, base, head, files, branch)
}

func union(api API, base, head map[string]string, files []string, branch string) ([]Lane, error) {
	reader := newRemoteReader(api)
	byFile := map[string]Lane{}
	for _, workflows := range []map[string]string{base, head} {
		found, err := lanesForPush(reader, workflows, files, branch)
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
				mac, err := walkMac(head, lane.File, reader, nil)
				out.Mac = mac.kind != noMac
				out.work = mac
				if err != nil {
					return nil, err
				}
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

func workflowRoot(text, file string) (map[string]*yaml.Node, error) {
	decoder := yaml.NewDecoder(strings.NewReader(text))
	var document, extra yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("%s: invalid workflow YAML: %w", file, err)
	}
	if err := decoder.Decode(&extra); err == nil {
		return nil, fmt.Errorf("%s: expected a single YAML document", file)
	} else if err != io.EOF {
		return nil, fmt.Errorf("%s: invalid workflow YAML: %w", file, err)
	}
	if len(document.Content) != 1 {
		return nil, fmt.Errorf("%s: no top-level on:", file)
	}
	root, err := mapping(document.Content[0], "workflow")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return root, nil
}

// ParseTriggers decodes the entire YAML document, including anchors and aliases,
// then reads only the event names and push filters used to determine lanes.
// An unsupported shape is an error, so a lane is never dropped by a misreading.
func ParseTriggers(text, file string) (Triggers, error) {
	root, err := workflowRoot(text, file)
	if err != nil {
		return Triggers{}, err
	}
	on, ok := root["on"]
	if !ok {
		return Triggers{}, fmt.Errorf("%s: no top-level on:", file)
	}
	triggers, err := parseEvents(on)
	if err != nil {
		return Triggers{}, fmt.Errorf("%s: %w", file, err)
	}
	return triggers, nil
}

var eventName = regexp.MustCompile(`^[\w-]+$`)

func parseEvents(on *yaml.Node) (Triggers, error) {
	on = aliasTarget(on)
	triggers := Triggers{}
	addEvent := func(name string) error {
		if !eventName.MatchString(name) {
			return fmt.Errorf("on: invalid event name %q", name)
		}
		switch name {
		case "push":
			triggers.Push = map[string][]string{}
		case "workflow_dispatch":
			triggers.Dispatch = true
		}
		return nil
	}
	switch on.Kind {
	case yaml.ScalarNode:
		if !isString(on) || on.Value == "" {
			return Triggers{}, fmt.Errorf("on: expected an event name")
		}
		if err := addEvent(on.Value); err != nil {
			return Triggers{}, err
		}
	case yaml.SequenceNode:
		if on.ShortTag() != "!!seq" || len(on.Content) == 0 {
			return Triggers{}, fmt.Errorf("on: expected a nonempty list of event names")
		}
		for _, item := range on.Content {
			item = aliasTarget(item)
			if !isString(item) || item.Value == "" {
				return Triggers{}, fmt.Errorf("on: expected an event name in the list")
			}
			if err := addEvent(item.Value); err != nil {
				return Triggers{}, err
			}
		}
	case yaml.MappingNode:
		events, err := mapping(on, "on")
		if err != nil {
			return Triggers{}, err
		}
		if len(events) == 0 {
			return Triggers{}, fmt.Errorf("on: has no events")
		}
		for name := range events {
			if err := addEvent(name); err != nil {
				return Triggers{}, err
			}
		}
		if push, ok := events["push"]; ok {
			triggers.Push, err = parsePush(push)
			if err != nil {
				return Triggers{}, err
			}
		}
	default:
		return Triggers{}, fmt.Errorf("on: expected an event name, list or mapping")
	}
	return triggers, nil
}

func parsePush(node *yaml.Node) (map[string][]string, error) {
	push := map[string][]string{}
	node = aliasTarget(node)
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null" {
		return push, nil
	}
	filters, err := mapping(node, "on.push")
	if err != nil {
		return nil, err
	}
	for key, value := range filters {
		if !pushFilters[key] {
			return nil, fmt.Errorf("on.push.%s: unsupported filter", key)
		}
		value = aliasTarget(value)
		if value.Kind != yaml.SequenceNode || value.ShortTag() != "!!seq" {
			return nil, fmt.Errorf("on.push.%s: expected a list of patterns", key)
		}
		patterns := make([]string, 0, len(value.Content))
		for _, item := range value.Content {
			item = aliasTarget(item)
			if !isString(item) || item.Value == "" {
				return nil, fmt.Errorf("on.push.%s: expected a nonempty string pattern", key)
			}
			if strings.Contains(item.Value, "\\") {
				return nil, fmt.Errorf("on.push.%s: can't read escaped pattern %q", key, item.Value)
			}
			patterns = append(patterns, item.Value)
		}
		push[key] = patterns
	}
	return push, nil
}

func aliasTarget(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

func isString(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.ShortTag() == "!!str"
}

// mapping checks the keys before reading values, so duplicate filters and
// unrecognized mapping constructs cannot silently override a trigger.
func mapping(node *yaml.Node, context string) (map[string]*yaml.Node, error) {
	node = aliasTarget(node)
	if node.Kind != yaml.MappingNode || node.ShortTag() != "!!map" {
		return nil, fmt.Errorf("%s: expected a mapping", context)
	}
	values := map[string]*yaml.Node{}
	for i := 0; i < len(node.Content); i += 2 {
		key := aliasTarget(node.Content[i])
		if !isString(key) || key.Value == "" {
			return nil, fmt.Errorf("%s: expected a nonempty string key", context)
		}
		if _, duplicate := values[key.Value]; duplicate {
			return nil, fmt.Errorf("%s.%s given twice", context, key.Value)
		}
		values[key.Value] = node.Content[i+1]
	}
	return values, nil
}
