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

type macWork struct {
	kind       macRequirement
	jobs       int
	unresolved bool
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
		kind:       max(w.kind, other.kind),
		jobs:       w.jobs + other.jobs,
		unresolved: w.unresolved || other.unresolved,
	}
}

// needsMac follows local reusable workflows at the same commit. A release
// can have only Linux jobs of its own and delegate every Mac job.
func needsMac(files map[string]string, file string, load func(string) (string, error)) (macWork, error) {
	seen := make(map[string]bool)
	resolved := make(map[string]macWork)
	var visit func(string) (macWork, error)
	visit = func(name string) (macWork, error) {
		if work, ok := resolved[name]; ok {
			return work, nil
		}
		if seen[name] {
			return macWork{}, fmt.Errorf("%s: recursive reusable workflow", name)
		}
		if len(seen) >= 100 {
			return macWork{}, fmt.Errorf("%s: too many reusable workflows", file)
		}
		seen[name] = true
		text, ok := files[name]
		if !ok {
			if load == nil {
				return macWork{}, fmt.Errorf("missing workflow %s", name)
			}
			var err error
			text, err = load(name)
			if err != nil {
				return macWork{}, err
			}
			files[name] = text
		}
		root, err := workflowRoot(text, name)
		if err != nil {
			return macWork{}, err
		}
		if root["jobs"] == nil {
			return macWork{}, nil
		}
		jobs, err := mapping(root["jobs"], name+".jobs")
		if err != nil {
			return macWork{}, err
		}
		var requirement macWork
		for key, node := range jobs {
			job, err := mapping(node, name+".jobs."+key)
			if err != nil {
				return macWork{}, err
			}
			if runner := job["runs-on"]; runner != nil {
				kind := macLabels(runner, job["strategy"])
				if kind != noMac {
					width := matrixWidth(job["strategy"], runner)
					requirement = requirement.add(macWork{kind: kind, jobs: width, unresolved: width == 0})
				}
			}
			if uses := job["uses"]; uses != nil {
				path := strings.TrimPrefix(aliasTarget(uses).Value, "./")
				if !strings.HasPrefix(aliasTarget(uses).Value, "./") || !workflow.MatchString(path) {
					// A remote callee can choose a Mac without exposing its
					// runner in this repository's workflow.
					requirement = requirement.add(macWork{kind: unknownMac, unresolved: true})
					continue
				}
				mac, err := visit(strings.TrimPrefix(path, ".github/workflows/"))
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
		resolved[name] = requirement
		return requirement, nil
	}
	return visit(file)
}

// Count the Cartesian product before dispatch. Includes may add rows;
// exclusions only reduce the count. Dynamic matrices reserve the whole budget.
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
	width, extra := 1, 0
	var runnerKey string
	if runner != nil {
		runnerKey = matrixKey(aliasTarget(runner).Value)
	}
	for key, axis := range matrix {
		if key == "exclude" {
			continue
		}
		values := aliasTarget(axis)
		if values.Kind != yaml.SequenceNode || len(values.Content) == 0 {
			return 0
		}
		if key == "include" {
			extra = len(values.Content)
			continue
		}
		count := len(values.Content)
		if key == runnerKey {
			count = 0
			for _, value := range values.Content {
				if macLabels(value, nil) != noMac {
					count++
				}
			}
		}
		width *= count
		if width > 256 {
			return 0
		}
	}
	if len(matrix) == 1 && matrix["include"] != nil {
		return extra
	}
	return width + extra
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
