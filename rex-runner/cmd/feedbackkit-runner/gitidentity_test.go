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
func TestWithGitSettingsSetsTheAddressOnlyForTheOwnersClones(t *testing.T) {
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
	t.Setenv("GIT_CONFIG_COUNT", "0") // the tests may run in a builder, which has settings of its own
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
		cmd := withGitSettings([]string{"git", "-C", dir, "config", "user.email"}, includes, "")
		out, err := exec.Command(cmd[0], cmd[1:]...).Output()
		if err != nil {
			t.Fatalf("remote %q: %v", tc.remote, err)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Errorf("remote %q, own setting %q: address = %q, want %q", tc.remote, tc.local, got, tc.want)
		}
	}
}

func TestWithGitSettingsCommand(t *testing.T) {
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
		if got := withGitSettings(codex, includes, ""); !slices.Equal(got, codex) {
			t.Errorf("%s: command = %q, want it unchanged", name, got)
		}
	}
	for _, command := range [][]string{codex, {"env", "REX_SESSION_NAMING=false", "claude", "do it"}} {
		got := withGitSettings(command, map[string]string{"beta": file, "acme": file}, "")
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

// Runs real git through the wrapped command: a clone gets the template's hook, and the owner's address still applies.
func TestWithGitSettingsGivesNewClonesTheTemplatesHooks(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")

	template := filepath.Join(tmp, "template")
	ran := filepath.Join(tmp, "hook-ran")
	if err := os.MkdirAll(filepath.Join(template, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hook := "#!/bin/sh\ntouch '" + ran + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(template, "hooks", "pre-commit"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(tmp, "own.gitconfig")
	if err := os.WriteFile(identity, []byte("[user]\n\tname = Own\n\temail = own@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(tmp, "source.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", source).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		name, template string
		hooked         bool
	}{
		{"with a template", template, true},
		{"without one", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(ran)
			clone := filepath.Join(t.TempDir(), "clone")
			git := func(args ...string) error {
				cmd := withGitSettings(append([]string{"git"}, args...), map[string]string{"acme": identity}, tc.template)
				out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput()
				t.Logf("git %v: %s", args, out)
				return err
			}
			if err := git("clone", "-q", source, clone); err != nil {
				t.Fatal(err)
			}
			if err := git("-C", clone, "remote", "set-url", "origin", "git@github.com:acme/app.git"); err != nil {
				t.Fatal(err)
			}
			// The hook fails, so the commit goes through only where there is no hook.
			if err := git("-C", clone, "commit", "-q", "--allow-empty", "-m", "test"); (err != nil) != tc.hooked {
				t.Errorf("commit error = %v, want a hook: %v", err, tc.hooked)
			}
			if _, err := os.Stat(ran); (err == nil) != tc.hooked {
				t.Errorf("the hook ran: %v, want %v", err == nil, tc.hooked)
			}
		})
	}
}

func TestWithGitSettingsSkipsATemplateThatIsNotAFolder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("folder", 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	command := []string{"codex", "do it"}
	for _, template := range []string{"", "folder", file, filepath.Join(dir, "missing")} {
		if got := withGitSettings(command, nil, template); !slices.Equal(got, command) {
			t.Errorf("template %q: command = %q, want it unchanged", template, got)
		}
	}
	want := []string{"env", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=init.templateDir", "GIT_CONFIG_VALUE_0=" + dir, "codex", "-c", `shell_environment_policy.set.GIT_CONFIG_COUNT="1"`, "-c", `shell_environment_policy.set.GIT_CONFIG_KEY_0="init.templateDir"`, "-c", `shell_environment_policy.set.GIT_CONFIG_VALUE_0="` + dir + `"`, "do it"}
	if got := withGitSettings(command, nil, dir); !slices.Equal(got, want) {
		t.Errorf("command = %q, want %q", got, want)
	}
}

func TestLoadRuntimeGitTemplateDir(t *testing.T) {
	dir := t.TempDir()
	if got := config.LoadRuntimeGitTemplateDir(dir); got != "" {
		t.Errorf("no config file: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"git_template_dir":" /private/git-template "}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := config.LoadRuntimeGitTemplateDir(dir); got != "/private/git-template" {
		t.Errorf("template dir = %q", got)
	}
}

func TestCodexGitTemplateWithIsolatedShell(t *testing.T) {
	dir := t.TempDir()
	original := []string{"env", "-u", "OPENAI_API_KEY", "CODEX_HOME=local", "codex", "--yolo", "task"}
	cmd := withGitSettings(original, nil, dir)
	for _, setting := range []string{`shell_environment_policy.set.GIT_CONFIG_COUNT="1"`, `shell_environment_policy.set.GIT_CONFIG_KEY_0="init.templateDir"`, `shell_environment_policy.set.GIT_CONFIG_VALUE_0="` + dir + `"`} {
		if !slices.Contains(cmd, setting) {
			t.Fatal(cmd)
		}
	}
	if cmd[len(cmd)-1] != "task" || strings.Contains(strings.Join(cmd, " "), "set.CODEX_HOME") {
		t.Fatal(cmd)
	}
}
