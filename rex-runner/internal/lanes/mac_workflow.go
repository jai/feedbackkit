package lanes

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
)

var macRunner = regexp.MustCompile(`(?i)^(macos|mac|darwin|osx|xcode)([-_]|$)`)

// needsMac follows local reusable workflows at the same commit. A release
// can have only Linux jobs of its own and delegate every Mac job.
func needsMac(files map[string]string, file string, load func(string) (string, error)) (bool, error) {
	seen := make(map[string]bool)
	var visit func(string) (bool, error)
	visit = func(name string) (bool, error) {
		if seen[name] {
			return false, nil
		}
		if len(seen) >= 100 {
			return false, fmt.Errorf("%s: too many reusable workflows", file)
		}
		seen[name] = true
		text, ok := files[name]
		if !ok {
			if load == nil {
				return false, fmt.Errorf("missing workflow %s", name)
			}
			var err error
			text, err = load(name)
			if err != nil {
				return false, err
			}
			files[name] = text
		}
		root, err := workflowRoot(text, name)
		if err != nil {
			return false, err
		}
		if root["jobs"] == nil {
			return false, nil
		}
		jobs, err := mapping(root["jobs"], name+".jobs")
		if err != nil {
			return false, err
		}
		for key, node := range jobs {
			job, err := mapping(node, name+".jobs."+key)
			if err != nil {
				return false, err
			}
			if runner := job["runs-on"]; runner != nil && macLabels(runner, job["strategy"]) {
				return true, nil
			}
			if uses := job["uses"]; uses != nil {
				path := strings.TrimPrefix(aliasTarget(uses).Value, "./")
				if !strings.HasPrefix(aliasTarget(uses).Value, "./") || !workflow.MatchString(path) {
					// A remote callee can choose a Mac without exposing its
					// runner in this repository's workflow.
					return true, nil
				}
				mac, err := visit(strings.TrimPrefix(path, ".github/workflows/"))
				if mac || err != nil {
					return mac, err
				}
			}
		}
		return false, nil
	}
	return visit(file)
}

func macLabels(node, strategy *yaml.Node) bool {
	node = aliasTarget(node)
	switch node.Kind {
	case yaml.SequenceNode:
		for _, label := range node.Content {
			if macLabels(label, strategy) {
				return true
			}
		}
	case yaml.MappingNode:
		labels, _ := mapping(node, "runs-on")
		return labels["labels"] != nil && macLabels(labels["labels"], strategy)
	case yaml.ScalarNode:
		if macRunner.MatchString(node.Value) {
			return true
		}
		if !strings.Contains(node.Value, "${{") {
			return false
		}
		// Only a simple matrix key with a known set of values is
		// resolvable. Inputs, variables and expressions reserve a slot.
		if strategy == nil {
			return true
		}
		expr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(node.Value, "${{"), "}}"))
		key, ok := strings.CutPrefix(expr, "matrix.")
		if !ok || strings.Contains(key, ".") {
			return true
		}
		fields, _ := mapping(strategy, "strategy")
		if fields["matrix"] == nil {
			return true
		}
		matrix, _ := mapping(fields["matrix"], "matrix")
		resolved := false
		if value := matrix[key]; value != nil {
			if macLabels(value, nil) {
				return true
			}
			resolved = true
		}
		if include := matrix["include"]; include != nil {
			for _, entry := range aliasTarget(include).Content {
				row, _ := mapping(entry, "matrix.include")
				if value := row[key]; value != nil {
					if macLabels(value, nil) {
						return true
					}
					resolved = true
				}
			}
		}
		return !resolved
	}
	return false
}
