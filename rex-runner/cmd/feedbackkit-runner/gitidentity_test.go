package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
)

// Runs real git through the wrapped command, in clones with each form of remote.
func TestWithGitIncludesSetsTheAddressOnlyForTheOwnersClones(t *testing.T) {
	const machine, own, local = "machine@example.com", "own@example.com", "local@example.com"
	tmp := t.TempDir()
	write := func(name, address string) string {
		path := filepath.Join(tmp, name)
		if err := os.WriteFile(path, []byte("[user]\n\temail = "+address+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("GIT_CONFIG_GLOBAL", write("machine.gitconfig", machine))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	includes := map[string]string{"acme": write("own.gitconfig", own)}

	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for i, tc := range []struct{ remote, local, want string }{
		{"git@github.com:acme/app.git", "", own},
		{"https://github.com/acme/app.git", "", own},
		{"https://someone@github.com/acme/app", "", own},
		{"https://someone:secret@github.com/acme/app.git", "", own},
		{"ssh://git@github.com/acme/app.git", "", own},
		{"git@github.com:acme/app.git", local, own},
		{"git@github.com:other/app.git", "", machine},
		{"git@github.com:other/app.git", local, local},
		{"git@github.com:acme-labs/app.git", "", machine},
		{"https://github.com/other/acme/app.git", "", machine},
		{"https://github.com.example.com/acme/app.git", "", machine},
		{"", "", machine},
	} {
		dir := filepath.Join(tmp, "clone", string(rune('a'+i)))
		git("init", "-q", dir)
		if tc.remote != "" {
			git("-C", dir, "remote", "add", "origin", tc.remote)
		}
		if tc.local != "" {
			git("-C", dir, "config", "user.email", tc.local)
		}
		cmd := withGitIncludes([]string{"git", "-C", dir, "config", "user.email"}, includes)
		out, err := exec.Command(cmd[0], cmd[1:]...).Output()
		if err != nil {
			t.Fatalf("remote %q: %v", tc.remote, err)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Errorf("remote %q, own setting %q: address = %q, want %q", tc.remote, tc.local, got, tc.want)
		}
	}
}

func TestWithGitIncludesCommand(t *testing.T) {
	file := filepath.Join(t.TempDir(), "own.gitconfig")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	codex := []string{"codex", "--yolo", "do it"}
	for name, includes := range map[string]map[string]string{
		"none":          nil,
		"relative path": {"acme": "own.gitconfig"},
		"missing file":  {"acme": file + ".missing"},
		"not an owner":  {"acme/**": file},
	} {
		if got := withGitIncludes(codex, includes); !slices.Equal(got, codex) {
			t.Errorf("%s: command = %q, want it unchanged", name, got)
		}
	}
	for _, command := range [][]string{codex, {"env", "REX_SESSION_NAMING=false", "claude", "do it"}} {
		got := withGitIncludes(command, map[string]string{"beta": file, "acme": file})
		tail := command
		if command[0] == "env" {
			tail = command[1:]
		}
		if got[0] != "env" || got[1] != "GIT_CONFIG_COUNT=8" || slices.Contains(got[1:], "env") || !slices.Equal(got[len(got)-len(tail):], tail) {
			t.Errorf("command = %q", got)
		}
	}
}

func TestLoadRuntimeGitIncludes(t *testing.T) {
	dir := t.TempDir()
	if got := config.LoadRuntimeGitIncludes(dir); len(got) != 0 {
		t.Errorf("no config file: %v", got)
	}
	raw := `{"builder_agent":"claude","git_includes":{"acme":" /private/own.gitconfig ","empty":""}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got := config.LoadRuntimeGitIncludes(dir)
	if len(got) != 1 || got["acme"] != "/private/own.gitconfig" {
		t.Errorf("includes = %v", got)
	}
}
