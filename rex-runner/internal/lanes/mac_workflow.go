package lanes

import (
	"fmt"
	"maps"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
)

var macRunner = regexp.MustCompile(`(?i)^(macos|mac|darwin|osx|xcode)([-_]|$)`)

// A literal Mac label outranks an unresolved runner anywhere in the workflow.
type macRequirement uint8

const (
	noMac macRequirement = iota
	unknownMac
	literalMac
)

type macWork struct {
	remoteUnknown bool
	ui            bool
	kind          macRequirement
	jobs          int
	unresolved    bool
}

// A zero job count on a Mac workflow means its width is unknown.
func (w macWork) add(other macWork) macWork {
	if w.kind == noMac {
		return other
	}
	if other.kind == noMac {
		return w
	}
	return macWork{
		remoteUnknown: w.remoteUnknown || other.remoteUnknown,
		ui:            w.ui || other.ui,
		kind:          max(w.kind, other.kind),
		jobs:          w.jobs + other.jobs,
		unresolved:    w.unresolved || other.unresolved,
	}
}

func needsMac(files map[string]string, file string, api API) (macWork, error) {
	return walkMac(files, file, newRemoteReader(api), nil)
}

// Use one traversal for local and remote calls, including local calls
// inside a pinned workflow. Only the source text is shared across callers.
func walkMac(files map[string]string, file string, reader *remoteReader, load func(string) (string, error)) (macWork, error) {
	seen := make(map[string]bool)
	parsed := make(map[string]map[string]*yaml.Node)
	type call struct {
		name string
		with *yaml.Node
	}
	resolved := make(map[call]macWork)
	var visit func(remoteWorkflow, *yaml.Node) (macWork, error)
	visit = func(source remoteWorkflow, with *yaml.Node) (macWork, error) {
		name := source.file
		if source.repo != "" {
			name = source.key()
		}
		key := call{name, with}
		if work, ok := resolved[key]; ok {
			return work, nil
		}
		if seen[name] {
			return macWork{}, fmt.Errorf("%s: recursive reusable workflow", name)
		}
		if _, visited := seen[name]; !visited && len(seen) >= 100 {
			return macWork{}, fmt.Errorf("%s: too many reusable workflows", file)
		}
		seen[name] = true
		defer func() { seen[name] = false }()
		root, ok := parsed[name]
		if !ok {
			var err error
			root, err = loadWorkflow(source, files, reader, load)
			if err != nil {
				return macWork{}, err
			}
			parsed[name] = root
		}
		if root == nil {
			return macWork{kind: unknownMac, unresolved: true, remoteUnknown: true}, nil
		}
		if root["jobs"] == nil {
			return macWork{}, nil
		}
		jobs, err := mapping(root["jobs"], name+".jobs")
		if err != nil && source.repo != "" {
			source.unresolved("invalid remote jobs", nil)
			return macWork{kind: unknownMac, unresolved: true, remoteUnknown: true}, nil
		}
		if err != nil {
			return macWork{}, err
		}
		var requirement macWork
		for key, node := range jobs {
			job, err := mapping(node, name+".jobs."+key)
			if err != nil && source.repo != "" {
				source.unresolved("invalid remote job", nil)
				return macWork{kind: unknownMac, unresolved: true, remoteUnknown: true}, nil
			}
			if err != nil {
				return macWork{}, err
			}
			if runner := job["runs-on"]; runner != nil {
				if source.repo != "" {
					runner = inputLabels(runner, root, with)
				}
				kind := macLabels(runner, job["strategy"])
				if kind != noMac {
					width := matrixWidth(job["strategy"], runner)
					requirement = requirement.add(macWork{kind: kind, jobs: width, unresolved: width == 0 || source.repo != "" && kind == unknownMac})
				}
			}
			if uses := job["uses"]; uses != nil {
				value := aliasTarget(uses).Value
				path, local := strings.CutPrefix(value, "./")
				callee := source
				if local && workflow.MatchString(path) {
					callee.file = strings.TrimPrefix(path, ".github/workflows/")
				} else if remote, ok := parseRemote(value); ok && reader.api != nil {
					callee = remote
				} else {
					requirement = requirement.add(macWork{kind: unknownMac, unresolved: true, remoteUnknown: true})
					continue
				}
				mac, err := visit(callee, job["with"])
				if err != nil {
					return macWork{}, err
				}
				if job["strategy"] != nil && mac.kind != noMac {
					width := matrixWidth(job["strategy"], nil)
					mac.jobs *= width
					mac.unresolved = mac.unresolved || width == 0
				}
				requirement = requirement.add(mac)
			}
		}
		requirement.ui = requirement.ui || uiLane(source.file)
		resolved[key] = requirement
		return requirement, nil
	}
	return visit(remoteWorkflow{file: file}, nil)
}

func loadWorkflow(source remoteWorkflow, files map[string]string, reader *remoteReader, load func(string) (string, error)) (map[string]*yaml.Node, error) {
	if source.repo != "" {
		return reader.load(source)
	}
	name := source.file
	text, ok := files[name]
	if !ok {
		if load == nil {
			return nil, fmt.Errorf("missing workflow %s", name)
		}
		var err error
		text, err = load(name)
		if err != nil {
			return nil, err
		}
		files[name] = text
	}
	return workflowRoot(text, name)
}

// Count the original Cartesian product, apply exclusions, then add only
// includes that cannot enrich an original row. Dynamic axes are unresolved.
func matrixWidth(strategy, runner *yaml.Node) int {
	if strategy == nil {
		return 1
	}
	fields, err := mapping(strategy, "strategy")
	if err != nil {
		return 0
	}
	if fields["matrix"] == nil {
		return 1
	}
	matrix, err := mapping(fields["matrix"], "matrix")
	if err != nil {
		return 0
	}
	var runnerKey string
	if runner != nil {
		runnerKey = matrixKey(aliasTarget(runner).Value)
	}
	type row map[string]string
	rows := []row{{}}
	for key, axis := range matrix {
		if key == "exclude" || key == "include" {
			continue
		}
		values := aliasTarget(axis)
		if values.Kind != yaml.SequenceNode || len(values.Content) == 0 || len(rows)*len(values.Content) > 256 {
			return 0
		}
		var expanded []row
		for _, original := range rows {
			for _, value := range values.Content {
				value = aliasTarget(value)
				if value.Kind != yaml.ScalarNode || strings.Contains(value.Value, "${{") {
					return 0
				}
				next := maps.Clone(original)
				next[key] = value.Value
				expanded = append(expanded, next)
			}
		}
		rows = expanded
	}
	if len(rows) == 1 && len(rows[0]) == 0 {
		rows = nil
	}
	var added []row
	for _, field := range []string{"exclude", "include"} {
		if matrix[field] == nil {
			continue
		}
		entries := aliasTarget(matrix[field])
		if entries.Kind != yaml.SequenceNode {
			return 0
		}
		for _, entry := range entries.Content {
			keys, err := mapping(entry, "matrix."+field)
			if err != nil {
				return 0
			}
			filter := row{}
			for key, value := range keys {
				value = aliasTarget(value)
				if value.Kind != yaml.ScalarNode || strings.Contains(value.Value, "${{") {
					return 0
				}
				filter[key] = value.Value
			}
			matched := false
			for i, original := range rows {
				if original == nil {
					continue
				}
				fits := true
				for key, value := range filter {
					current, present := original[key]
					if (!present && field == "exclude") || (present && current != value) {
						fits = false
						break
					}
				}
				if fits {
					matched = true
					if field == "exclude" {
						rows[i] = nil
					}
				}
			}
			if field == "include" && !matched {
				added = append(added, filter)
			}
		}
	}
	width := 0
	for _, original := range append(rows, added...) {
		if original != nil && (runnerKey == "" || macRunner.MatchString(original[runnerKey])) {
			width++
		}
	}
	return width
}

func (w macWork) reservation(capacity int) int {
	if w.unresolved {
		return max(w.jobs, capacity)
	}
	return w.jobs
}

func macLabels(node, strategy *yaml.Node) macRequirement {
	node = aliasTarget(node)
	switch node.Kind {
	case yaml.SequenceNode:
		result := noMac
		for _, label := range node.Content {
			result = max(result, macLabels(label, strategy))
		}
		return result
	case yaml.MappingNode:
		fields, err := mapping(node, "runs-on")
		if err != nil {
			return unknownMac
		}
		result := noMac
		if labels := fields["labels"]; labels != nil {
			result = macLabels(labels, strategy)
		}
		if group := fields["group"]; group != nil && strings.Contains(aliasTarget(group).Value, "${{") {
			result = max(result, unknownMac)
		}
		return result
	case yaml.ScalarNode:
		if !strings.Contains(node.Value, "${{") {
			if macRunner.MatchString(node.Value) {
				return literalMac
			}
			return noMac
		}
		return matrixRunner(node.Value, strategy)
	}
	return unknownMac
}

func matrixKey(value string) string {
	expr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "${{"), "}}"))
	key, ok := strings.CutPrefix(expr, "matrix.")
	if !ok || strings.Contains(key, ".") {
		return ""
	}
	return key
}

func matrixRunner(value string, strategy *yaml.Node) macRequirement {
	// Only a simple matrix key with a known set of values is resolvable.
	if strategy == nil {
		return unknownMac
	}
	key := matrixKey(value)
	if key == "" {
		return unknownMac
	}
	fields, _ := mapping(strategy, "strategy")
	if fields["matrix"] == nil {
		return unknownMac
	}
	matrix, _ := mapping(fields["matrix"], "matrix")
	result := noMac
	resolved := false
	if value := matrix[key]; value != nil {
		result = macLabels(value, nil)
		resolved = true
	}
	if include := matrix["include"]; include != nil {
		for _, entry := range aliasTarget(include).Content {
			row, _ := mapping(entry, "matrix.include")
			if value := row[key]; value != nil {
				result = max(result, macLabels(value, nil))
				resolved = true
			}
		}
	}
	if !resolved {
		return unknownMac
	}
	return result
}
