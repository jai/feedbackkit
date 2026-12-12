package main

import (
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var gitOwnerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// githubRemoteForms are the ways a clone can name its GitHub remote, up to the owner. The third carries a login or token.
var githubRemoteForms = []string{
	"git@github.com:",
	"https://github.com/",
	"https://*@github.com/",
	"ssh://git@github.com/",
}

// withGitSettings adds git settings to a builder's environment, where they win over the machine's and the clone's config.
// Builders make their own clones, so the settings cannot be put there.
//
// includes maps a GitHub owner to the full path of a config file that git also reads in every clone of that owner's repos,
// such as one with the commit address; other owners' clones are not affected. templateDir is the full path of a folder
// git copies into each new clone's .git, such as one with commit hooks; empty leaves git's own template.
func withGitSettings(command []string, includes map[string]string, templateDir string) []string {
	var settings []string
	set := func(key, value string) {
		n := strconv.Itoa(len(settings) / 2)
		settings = append(settings, "GIT_CONFIG_KEY_"+n+"="+key, "GIT_CONFIG_VALUE_"+n+"="+value)
	}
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
			set("includeIf.hasconfig:remote.*.url:"+form+owner+"/**.path", file)
		}
	}
	if templateDir != "" {
		// git only warns about a missing template, so clones would silently come without their hooks.
		if info, err := os.Stat(templateDir); !filepath.IsAbs(templateDir) || err != nil || !info.IsDir() {
			log.Printf("git_template_dir: skipped %q: it needs the full path of a folder", templateDir)
		} else {
			set("init.templateDir", templateDir)
			// The clone retains its conditional include outside the builder. In the builder,
			// apply it again after owner-wide settings so public identity still wins.
			publicIncludes := filepath.Join(templateDir, "feedbackkit-public.gitconfig")
			if info, err := os.Stat(publicIncludes); err == nil && info.Mode().IsRegular() {
				set("include.path", publicIncludes)
			}
		}
	}
	if len(settings) == 0 {
		return command
	}
	settings = append([]string{"env", "GIT_CONFIG_COUNT=" + strconv.Itoa(len(settings)/2)}, settings...)
	if templateDir != "" {
		command = codexGitSettings(command, settings[1:])
	}
	if len(command) > 0 && command[0] == "env" {
		// BSD env requires its options before variable assignments.
		i := 1
		for i+1 < len(command) && command[i] == "-u" {
			i += 2
		}
		args := append(slices.Clone(command[:i]), settings[1:]...)
		return append(args, command[i:]...)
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

// Codex may start tool shells with inherit=none. Pass only the Git settings we
// generated to those shells, leaving the rest of the account's policy intact.
func codexGitSettings(command, settings []string) []string {
	for i := 0; i < len(command); i++ {
		if command[i] == "env" || strings.Contains(command[i], "=") {
			continue
		}
		if command[i] == "-u" {
			i++
			continue
		}
		if command[i] != "codex" {
			break
		}
		result := slices.Clone(command[:i+1])
		for _, assignment := range settings {
			key, value, _ := strings.Cut(assignment, "=")
			result = append(result, "-c", "shell_environment_policy.set."+key+"="+strconv.Quote(value))
		}
		return append(result, command[i+1:]...)
	}
	return command
}
