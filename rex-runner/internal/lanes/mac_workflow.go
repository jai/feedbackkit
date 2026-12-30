package lanes

import (
	"fmt"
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

// needsMac follows local reusable workflows at the same commit. A release
// can have only Linux jobs of its own and delegate every Mac job.
func needsMac(files map[string]string, file string, load func(string) (string, error)) (macRequirement, error) {
	seen := make(map[string]bool)
	var visit func(string) (macRequirement, error)
	visit = func(name string) (macRequirement, error) {
		if seen[name] {
			return noMac, nil
		}
		if len(seen) >= 100 {
			return noMac, fmt.Errorf("%s: too many reusable workflows", file)
		}
		seen[name] = true
		text, ok := files[name]
		if !ok {
			if load == nil {
				return noMac, fmt.Errorf("missing workflow %s", name)
			}
			var err error
			text, err = load(name)
			if err != nil {
				return noMac, err
			}
			files[name] = text
		}
		root, err := workflowRoot(text, name)
		if err != nil {
			return noMac, err
		}
		if root["jobs"] == nil {
			return noMac, nil
		}
		jobs, err := mapping(root["jobs"], name+".jobs")
		if err != nil {
			return noMac, err
		}
		requirement := noMac
		for key, node := range jobs {
			job, err := mapping(node, name+".jobs."+key)
			if err != nil {
				return noMac, err
			}
			if runner := job["runs-on"]; runner != nil {
				requirement = max(requirement, macLabels(runner, job["strategy"]))
			}
			if uses := job["uses"]; uses != nil {
				path := strings.TrimPrefix(aliasTarget(uses).Value, "./")
				if !strings.HasPrefix(aliasTarget(uses).Value, "./") || !workflow.MatchString(path) {
					// A remote callee can choose a Mac without exposing its
					// runner in this repository's workflow.
					requirement = max(requirement, unknownMac)
					continue
				}
				mac, err := visit(strings.TrimPrefix(path, ".github/workflows/"))
				if err != nil {
					return noMac, err
				}
				requirement = max(requirement, mac)
			}
		}
		return requirement, nil
	}
	return visit(file)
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

func matrixRunner(value string, strategy *yaml.Node) macRequirement {
	// Only a simple matrix key with a known set of values is resolvable.
	if strategy == nil {
		return unknownMac
	}
	expr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "${{"), "}}"))
	key, ok := strings.CutPrefix(expr, "matrix.")
	if !ok || strings.Contains(key, ".") {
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
