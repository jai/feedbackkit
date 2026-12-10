package main

import (
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

var gitOwnerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// githubRemoteForms are the ways a clone can name its GitHub remote, up to the owner. The third carries a login or token.
var githubRemoteForms = []string{
	"git@github.com:",
	"https://github.com/",
	"https://*@github.com/",
	"ssh://git@github.com/",
}

// withGitIncludes makes a builder's git read an extra config file in every clone of a GitHub owner's repos, such as one
// with that owner's commit address. Builders make their own clones, so it goes in their environment, where it wins over the
// machine's and the clone's config. includes maps an owner to the file's full path; other owners' clones are not affected.
func withGitIncludes(command []string, includes map[string]string) []string {
	var settings []string
	for _, owner := range sortedKeys(includes) {
		file := includes[owner]
		if !gitOwnerRe.MatchString(owner) || !filepath.IsAbs(file) {
			log.Printf("git_includes: skipped %q: it needs a GitHub owner and a full path", owner)
			continue
		}
		if _, err := os.Stat(file); err != nil {
			// git ignores a missing include, so commits would silently use the machine's own address.
			log.Printf("git_includes: the file for %q cannot be read: %v", owner, err)
			continue
		}
		for _, form := range githubRemoteForms {
			n := strconv.Itoa(len(settings) / 2)
			settings = append(settings,
				"GIT_CONFIG_KEY_"+n+"=includeIf.hasconfig:remote.*.url:"+form+owner+"/**.path",
				"GIT_CONFIG_VALUE_"+n+"="+file)
		}
	}
	if len(settings) == 0 {
		return command
	}
	settings = append([]string{"env", "GIT_CONFIG_COUNT=" + strconv.Itoa(len(settings)/2)}, settings...)
	if len(command) > 0 && command[0] == "env" {
		command = command[1:]
	}
	return append(settings, command...)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
