package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// fakePreCommit is a stand-in for the pre-commit tool: init-templatedir and install write executable hooks.
const fakePreCommit = `#!/bin/sh
cmd=$1; shift; types=""; dir=""
while [ $# -gt 0 ]; do
  case "$1" in -t) types="$types $2"; shift 2 ;; *) dir=$1; shift ;; esac
done
case "$cmd" in
init-templatedir) d="$dir/hooks" ;;
install) d=$(git rev-parse --git-path hooks) ;;
*) exit 2 ;;
esac
mkdir -p "$d" || exit 1
for t in $types; do printf '#!/bin/sh\n' > "$d/$t" && chmod +x "$d/$t"; done
`

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fake-pre-commit")
	if err != nil {
		panic(err)
	}
	bin := filepath.Join(dir, "pre-commit")
	if err := os.WriteFile(bin, []byte(fakePreCommit), 0o755); err != nil {
		panic(err)
	}
	preCommitCommand = func() (string, error) { return bin, nil }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func withPreCommit(t *testing.T, bin string, err error) {
	t.Helper()
	old := preCommitCommand
	t.Cleanup(func() { preCommitCommand = old })
	preCommitCommand = func() (string, error) { return bin, err }
}

func gitInit(t *testing.T, dir string, withConfig bool) {
	t.Helper()
	if out, err := exec.Command("git", "init", "-q", "--template=", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if withConfig {
		if err := os.WriteFile(filepath.Join(dir, ".pre-commit-config.yaml"), []byte("repos: []\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSpawnGivesTheBuilderAHookTemplate(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	dir, err := ensureHookTemplate(cfg)
	if err != nil || dir != filepath.Join(cfg.StateDir, "git-template") || len(missingHooks(filepath.Join(dir, "hooks"))) != 0 {
		t.Fatalf("%s %v", dir, err)
	}
	cmd := withGitSettings([]string{"claude"}, nil, dir)
	if !strings.Contains(strings.Join(cmd, " "), "init.templateDir") {
		t.Fatalf("the template is not passed: %v", cmd)
	}
	// A clone made from it has both hooks.
	clone := filepath.Join(t.TempDir(), "c")
	if out, err := exec.Command("git", "init", "-q", "--template="+dir, clone).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if m := missingHooks(filepath.Join(clone, ".git", "hooks")); len(m) != 0 {
		t.Fatalf("clone lacks %v", m)
	}
}

func TestSpawnIsRefusedWhenHooksCannotBeInstalled(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	withPreCommit(t, "", os.ErrNotExist)
	err := cmdSpawn(context.Background(), cfg, []string{"--chat", "fb_1", "--app", "demo", "--repo", "owner/repo", "--dry-run"})
	if err == nil || !strings.Contains(err.Error(), "no commit hooks") {
		t.Fatalf("spawn went ahead: %v", err)
	}
}

func TestReportInstallsMissingHooksAndDoneWaitsForThem(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	run := filepath.Join(cfg.RunsDir, "fb_1")
	withHooks, without, plain := filepath.Join(run, "app"), filepath.Join(run, "kit"), filepath.Join(run, "notes")
	for _, d := range []string{withHooks, without, plain} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitInit(t, withHooks, true)
	gitInit(t, without, true)
	gitInit(t, plain, false)
	installed, problems := ensureCloneHooks(run)
	if len(problems) != 0 || len(installed) != 2 {
		t.Fatalf("installed %v, problems %v", installed, problems)
	}
	if _, err := os.Stat(filepath.Join(plain, ".git", "hooks", "pre-push")); err == nil {
		t.Fatal("hooks went into a repo without a pre-commit config")
	}
	// A clone whose hooks cannot be installed holds the done report.
	broken := filepath.Join(run, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, broken, true)
	withPreCommit(t, "/bin/false", nil)
	err := cmdReport(context.Background(), cfg, []string{"--chat", "fb_1", "--status", "done", "--summary", "fixed"})
	if err == nil || !strings.Contains(err.Error(), "without commit hooks") || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("done went through: %v", err)
	}
}

func TestRepairingATemplateKeepsAHookAlreadyThere(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	hooks := filepath.Join(cfg.StateDir, "git-template", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	custom := "#!/bin/sh\necho custom\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(custom), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHookTemplate(cfg); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(hooks, "pre-commit")); string(b) != custom {
		t.Fatalf("the custom hook was replaced: %q", b)
	}
	if len(missingHooks(hooks)) != 0 {
		t.Fatal("pre-push was not added")
	}
}

func TestDoneChecksTheRunFolderSpawnRecorded(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir(), RunsDir: t.TempDir()}
	custom := filepath.Join(cfg.RunsDir, "custom-name")
	clone := filepath.Join(custom, "app")
	if err := os.MkdirAll(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, clone, true)
	if err := state.Save(state.RunManifest{ChatID: "fb_1", Dir: custom, Status: state.StatusActive}); err != nil {
		t.Fatal(err)
	}
	withPreCommit(t, "/bin/false", nil)
	err := cmdReport(context.Background(), cfg, []string{"--chat", "fb_1", "--status", "done", "--summary", "fixed"})
	if err == nil || !strings.Contains(err.Error(), "without commit hooks") {
		t.Fatalf("done went through: %v", err)
	}
}
