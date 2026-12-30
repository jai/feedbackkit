package lanes

import (
	"encoding/json"
	"log"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"
)

type remoteWorkflow struct {
	repo, file, ref string
}

var remoteRepo = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

func parseRemote(uses string) (remoteWorkflow, bool) {
	path, ref, ok := strings.Cut(uses, "@")
	repo, file, found := strings.Cut(path, "/.github/workflows/")
	if !ok || !found || !remoteRepo.MatchString(repo) || strings.HasSuffix(repo, "/.") || strings.HasSuffix(repo, "/..") ||
		!workflow.MatchString(".github/workflows/"+file) || ref == "" || strings.ContainsAny(ref, " @?#\\\r\n\t") {
		return remoteWorkflow{}, false
	}
	return remoteWorkflow{repo, file, ref}, true
}

func (w remoteWorkflow) key() string {
	return w.repo + "/.github/workflows/" + w.file + "@" + w.ref
}

var remoteFiles, remoteWarnings sync.Map

// Failed reads can recover on the next guard pass. Within one pass, the
// same failure must be used by every caller, including both sides of a diff.
type remoteReader struct {
	api    API
	failed map[remoteWorkflow]bool
}

func newRemoteReader(api API) *remoteReader {
	return &remoteReader{api: api, failed: make(map[remoteWorkflow]bool)}
}

func (reader *remoteReader) load(w remoteWorkflow) (map[string]*yaml.Node, error) {
	if reader.failed[w] {
		return nil, nil
	}
	text, ok := w.load(reader.api)
	if !ok {
		reader.failed[w] = true
		return nil, nil
	}
	root, err := workflowRoot(text, w.key())
	if err != nil || root["jobs"] == nil {
		w.unresolved("invalid remote workflow YAML", nil)
		reader.failed[w] = true
		return nil, nil
	}
	return root, nil
}

func (w remoteWorkflow) load(api API) (string, bool) {
	key := w.key()
	if cached, ok := remoteFiles.Load(key); ok {
		return cached.(string), true
	}
	// A version-shaped name can still be a branch. Pin the tag namespace
	// explicitly when both refs exist.
	ref := w.ref
	if !fullSHA.MatchString(strings.ToLower(w.ref)) {
		tag, err := hasRef(api, w.repo, "tags", w.ref)
		if err != nil {
			return w.unresolved("cannot verify tag", err)
		}
		if !tag {
			return w.unresolved("branch or missing tag", nil)
		}
		ref = "refs/tags/" + w.ref
	}
	path := "repos/" + w.repo + "/contents/.github/workflows/" + url.PathEscape(w.file) + "?ref=" + url.QueryEscape(ref)
	raw, err := api.Get(path, "application/vnd.github.raw+json")
	if err != nil {
		return w.unresolved("cannot fetch workflow", err)
	}
	text := string(raw)
	remoteFiles.Store(key, text)
	return text, true
}

func (w remoteWorkflow) unresolved(reason string, err error) (string, bool) {
	if _, logged := remoteWarnings.LoadOrStore(w.key(), true); !logged {
		// API errors can include raw command output. Log only known statuses.
		for _, status := range []string{"HTTP 401", "HTTP 403", "HTTP 404", "HTTP 429"} {
			if err != nil && strings.Contains(err.Error(), status) {
				reason += " (" + status + ")"
				break
			}
		}
		log.Printf("Mac budget: %q unresolved: %s", w.key(), reason)
	}
	return "", false
}

var runnerInput = regexp.MustCompile(`^\$\{\{\s*fromJSON\(\s*inputs\.([\w-]+)\s*\)\s*\}\}$`)

// Only resolve a literal JSON label or label list. Expressions in the
// caller, missing defaults and other expressions stay unknown.
func inputLabels(runner *yaml.Node, root map[string]*yaml.Node, with *yaml.Node) *yaml.Node {
	match := runnerInput.FindStringSubmatch(aliasTarget(runner).Value)
	if match == nil {
		return runner
	}
	field := func(node *yaml.Node, key string) *yaml.Node {
		if node == nil {
			return nil
		}
		fields, _ := mapping(node, key)
		return fields[key]
	}
	value := field(with, match[1])
	if value == nil {
		inputs := field(field(root["on"], "workflow_call"), "inputs")
		value = field(field(inputs, match[1]), "default")
	}
	if value == nil || !isString(aliasTarget(value)) {
		return runner
	}
	raw := []byte(aliasTarget(value).Value)
	var labels []string
	if err := json.Unmarshal(raw, &labels); err != nil {
		var label string
		if json.Unmarshal(raw, &label) != nil {
			return runner
		}
		labels = []string{label}
	}
	if len(labels) == 0 {
		return runner
	}
	node := &yaml.Node{Kind: yaml.SequenceNode}
	for _, label := range labels {
		if label == "" || strings.Contains(label, "${{") {
			return runner
		}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: label})
	}
	return node
}
