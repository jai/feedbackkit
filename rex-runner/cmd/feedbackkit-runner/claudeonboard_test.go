package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func readJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return doc
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPreseedClaudeOnboardingSetsFlagsAndKeepsOtherKeys(t *testing.T) {
	dir := t.TempDir()
	statePath, settingsPath := filepath.Join(dir, ".claude.json"), filepath.Join(dir, "settings.json")
	writeFile(t, statePath, `{"oauthAccount":{"emailAddress":"user@example.com"},"projects":{"/runs":{"hasTrustDialogAccepted":true}},"hasCompletedOnboarding":false,"lastOnboardingVersion":"2.1.300","numStartups":7}`)
	writeFile(t, settingsPath, `{"model":"opus","permissions":{"allow":["Bash(ls:*)"]}}`)

	if err := preseedClaudeOnboarding(dir, "2.1.346"); err != nil {
		t.Fatal(err)
	}
	st := readJSONFile(t, statePath)
	if st["hasCompletedOnboarding"] != true || st["lastOnboardingVersion"] != "2.1.346" {
		t.Fatalf("onboarding not recorded: %v", st)
	}
	if st["numStartups"] != float64(7) || st["oauthAccount"].(map[string]any)["emailAddress"] != "user@example.com" ||
		st["projects"].(map[string]any)["/runs"].(map[string]any)["hasTrustDialogAccepted"] != true {
		t.Fatalf("other keys of .claude.json lost: %v", st)
	}
	se := readJSONFile(t, settingsPath)
	if se["theme"] != "dark" || se["skipDangerousModePermissionPrompt"] != true {
		t.Fatalf("settings not seeded: %v", se)
	}
	if se["model"] != "opus" || se["permissions"].(map[string]any)["allow"].([]any)[0] != "Bash(ls:*)" {
		t.Fatalf("other keys of settings.json lost: %v", se)
	}
	// The originals are backed up before the first change.
	if raw, err := os.ReadFile(statePath + claudePreseedBackup); err != nil || !strings.Contains(string(raw), `"lastOnboardingVersion":"2.1.300"`) {
		t.Fatalf("state backup: %q %v", raw, err)
	}
	if raw, err := os.ReadFile(settingsPath + claudePreseedBackup); err != nil || string(raw) != `{"model":"opus","permissions":{"allow":["Bash(ls:*)"]}}` {
		t.Fatalf("settings backup: %q %v", raw, err)
	}
	if _, err := os.Stat(statePath + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("lock left behind: %v", err)
	}
}

func TestPreseedClaudeOnboardingKeepsAnExistingTheme(t *testing.T) {
	for name, tc := range map[string]struct{ state, settings, want string }{
		"theme in settings":          {`{}`, `{"theme":"light"}`, "light"},
		"theme only in .claude.json": {`{"theme":"light-daltonized"}`, `{}`, "light-daltonized"},
		"no theme":                   {`{}`, ``, "dark"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, ".claude.json"), tc.state)
			if tc.settings != "" {
				writeFile(t, filepath.Join(dir, "settings.json"), tc.settings)
			}
			if err := preseedClaudeOnboarding(dir, "2.1.346"); err != nil {
				t.Fatal(err)
			}
			if got := readJSONFile(t, filepath.Join(dir, "settings.json"))["theme"]; got != tc.want {
				t.Fatalf("theme = %v, want %s", got, tc.want)
			}
		})
	}
}

func TestPreseedClaudeOnboardingIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	statePath, settingsPath := filepath.Join(dir, ".claude.json"), filepath.Join(dir, "settings.json")
	writeFile(t, statePath, `{"numStartups":1}`)
	if err := preseedClaudeOnboarding(dir, "2.1.346"); err != nil {
		t.Fatal(err)
	}
	// A rewrite renames a new file into place, so the same file and content mean nothing was written.
	before := map[string]os.FileInfo{}
	content := map[string]string{}
	for _, p := range []string{statePath, settingsPath} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		before[p] = info
		raw, _ := os.ReadFile(p)
		content[p] = string(raw)
	}
	if err := preseedClaudeOnboarding(dir, "2.1.346"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{statePath, settingsPath} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(p)
		if !os.SameFile(info, before[p]) || string(raw) != content[p] {
			t.Fatalf("%s rewritten on a second run", p)
		}
	}
	// A newer Claude Code moves the recorded version on, and nothing else.
	if err := preseedClaudeOnboarding(dir, "2.1.347"); err != nil {
		t.Fatal(err)
	}
	if got := readJSONFile(t, statePath)["lastOnboardingVersion"]; got != "2.1.347" {
		t.Fatalf("version = %v", got)
	}
	// An older Claude Code on the runner's PATH never moves the recorded version back.
	if err := preseedClaudeOnboarding(dir, "2.1.300"); err != nil {
		t.Fatal(err)
	}
	if got := readJSONFile(t, statePath)["lastOnboardingVersion"]; got != "2.1.347" {
		t.Fatalf("version moved back to %v", got)
	}
	// An unknown version leaves the recorded one alone.
	if err := preseedClaudeOnboarding(dir, ""); err != nil {
		t.Fatal(err)
	}
	if got := readJSONFile(t, statePath)["lastOnboardingVersion"]; got != "2.1.347" {
		t.Fatalf("version after unknown = %v", got)
	}
	// The backup holds the file as it was before the first change, not a later one.
	if raw, _ := os.ReadFile(statePath + claudePreseedBackup); string(raw) != `{"numStartups":1}` {
		t.Fatalf("backup overwritten: %q", raw)
	}
}

func TestPreseedClaudeOnboardingRefusesMalformedFiles(t *testing.T) {
	for name, tc := range map[string]struct{ state, settings string }{
		"malformed .claude.json":  {`{"numStartups":1,`, `{"theme":"light"}`},
		"null .claude.json":       {`null`, `{"theme":"light"}`},
		"array settings.json":     {`{"numStartups":1}`, `["theme"]`},
		"malformed settings.json": {`{"numStartups":1}`, `{"theme":`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			statePath, settingsPath := filepath.Join(dir, ".claude.json"), filepath.Join(dir, "settings.json")
			writeFile(t, statePath, tc.state)
			writeFile(t, settingsPath, tc.settings)
			if err := preseedClaudeOnboarding(dir, "2.1.346"); err == nil {
				t.Fatal("malformed file accepted")
			}
			for path, want := range map[string]string{statePath: tc.state, settingsPath: tc.settings} {
				if raw, _ := os.ReadFile(path); string(raw) != want {
					// A valid .claude.json may be seeded before settings.json is refused; it must still parse.
					if path == statePath && json.Valid([]byte(tc.state)) && tc.state != "null" {
						continue
					}
					t.Fatalf("%s overwritten: %q", path, raw)
				}
			}
		})
	}
}

func TestPreseedClaudeOnboardingNeedsASignedInAccount(t *testing.T) {
	dir := t.TempDir()
	if err := preseedClaudeOnboarding(dir, "2.1.346"); !os.IsNotExist(err) {
		t.Fatalf("err = %v, want not exist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("settings.json created for an account with no .claude.json")
	}
}

func TestParseClaudeVersion(t *testing.T) {
	for in, want := range map[string]string{
		"2.1.346 (Claude Code)\n": "2.1.346",
		"v2.2.0-beta.1\n":         "2.2.0-beta.1",
		"command not found":       "",
	} {
		if got := parseClaudeVersion(in); got != want {
			t.Errorf("parseClaudeVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "claude-first-run", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestClaudeFirstRunScreen(t *testing.T) {
	for fixture, want := range map[string][2]string{
		"theme-picker.txt":             {claudeFirstRunStall, "theme picker"},
		"security-notes.txt":           {claudeFirstRunStall, "security notes"},
		"bypass-permissions.txt":       {claudeFirstRunStall, "bypass permissions warning"},
		"autocompact-announcement.txt": {claudeAnnouncementStall, "changed-default announcement"},
		"lsp-plugin.txt":               {claudePluginPromptStall, "lsp plugin install prompt"},
		"working-quotes-first-run.txt": {"", ""},
	} {
		if stall, name := claudeFirstRunScreen(readFixture(t, fixture), true); stall != want[0] || name != want[1] {
			t.Errorf("%s: got %q %q, want %q", fixture, stall, name, want)
		}
	}
	if stall, name := claudeFirstRunScreen("Use Claude Code\u2019s terminal setup?\n ❯ Yes, use recommended settings\n   No, maybe later with /terminal-setup\n", false); stall != claudeFirstRunStall || name != "terminal setup" {
		t.Errorf("terminal setup: %q %q", stall, name)
	}
}

func TestStuckReasonNamesClaudeFirstRunStall(t *testing.T) {
	old := transcriptExists
	defer func() { transcriptExists = old }()
	now := time.Now()
	m := state.RunManifest{Agent: "claude", SessionID: "s", CreatedAt: now.Add(-30 * time.Second)}

	// The first-run screens come before the transcript; theme picker and security notes show no dialog footer.
	transcriptExists = func(string) bool { return false }
	for _, fixture := range []string{"theme-picker.txt", "security-notes.txt", "bypass-permissions.txt"} {
		if got := stuckReason(m, readFixture(t, fixture), now); !strings.HasPrefix(got, "stall=claude_first_run: ") {
			t.Errorf("%s: %q", fixture, got)
		}
	}
	// Later in a session, announcements and plugin prompts are named too, as they show a dialog footer.
	transcriptExists = func(string) bool { return true }
	for fixture, want := range map[string]string{
		"lsp-plugin.txt":               "stall=claude_plugin_prompt: ",
		"autocompact-announcement.txt": "stall=claude_announcement: ",
	} {
		if got := stuckReason(m, readFixture(t, fixture), now); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %q", fixture, got)
		}
	}
	// A working builder whose transcript exists is not stalled, whatever its conversation quotes.
	if got := stuckReason(m, readFixture(t, "theme-picker.txt"), now); got != "" {
		t.Errorf("working builder with a transcript flagged: %q", got)
	}
	if got := stuckReason(m, readFixture(t, "working-quotes-first-run.txt"), now); got != "" {
		t.Errorf("working builder flagged: %q", got)
	}
	// Other agents keep the generic reason.
	transcriptExists = func(string) bool { return false }
	if got := stuckReason(state.RunManifest{Agent: "codex"}, readFixture(t, "bypass-permissions.txt"), now); strings.Contains(got, "stall=") {
		t.Errorf("codex pane named as a Claude stall: %q", got)
	}
}

func TestBuilderBuildHostRule(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.json"), `{"build_host":{"ssh":"build-host-1","lock":"/tmp/shared-build.lock"}}`)
	h := loadBuildHost(dir)
	got := builderBuildHostRule(h, false)
	for _, want := range []string{
		"\n- No builds, test suites or CI on this runner's host.",
		"`ssh build-host-1`",
		"`/usr/bin/lockf -k /tmp/shared-build.lock taskpolicy -b <cmd>`",
		"1-min load is under 80 and the 5-min under 100",
		"over 100 for 60 s",
		"GitHub-hosted CI for UI",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rule missing %q: %q", want, got)
		}
	}
	if got := builderBuildHostRule(h, true); strings.Contains(got, "No builds") || !strings.Contains(got, "lockf -k /tmp/shared-build.lock") {
		t.Errorf("worker rule: %q", got)
	}
	// With nothing configured the rule names no host.
	plain := builderBuildHostRule(loadBuildHost(t.TempDir()), false)
	if !strings.Contains(plain, "No builds, test suites or CI on this runner's host") || strings.Contains(plain, "ssh") ||
		!strings.Contains(plain, "the build host your brief or the Orchestrator names") {
		t.Errorf("unconfigured rule: %q", plain)
	}
}

func TestPRHub188BuilderBuildHostCommand(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.json"), `{"build_host":{"lock":"/tmp/example-build.lock","command":" builder-build "}}`)
	h := loadBuildHost(dir)
	for _, onWorker := range []bool{false, true} {
		got := builderBuildHostRule(h, onWorker)
		for _, want := range []string{
			"inside the checkout",
			"`builder-build [--sim] -- <cmd>`",
			"use `--sim` for simulator commands",
			"shared lock",
			"load gate",
			"build products when HEAD changes",
			"GitHub-hosted CI for UI",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("worker=%v: rule missing %q: %q", onWorker, want, got)
			}
		}
		if strings.Contains(got, "lockf") || strings.Contains(got, "/tmp/example-build.lock") {
			t.Errorf("worker=%v: rule still tells builders to take the lock directly: %q", onWorker, got)
		}
		if strings.Contains(got, "No builds, test suites or CI on this runner's host") == onWorker {
			t.Errorf("worker=%v: wrong host restriction: %q", onWorker, got)
		}
	}
	writeFile(t, filepath.Join(dir, "config.json"), `{"build_host":{"command":"custom-build"}}`)
	if got := builderBuildHostRule(loadBuildHost(dir), false); !strings.Contains(got, "`custom-build [--sim] -- <cmd>`") {
		t.Errorf("rule ignores custom command: %q", got)
	}
	// An explicitly blank command behaves like the legacy configuration.
	writeFile(t, filepath.Join(dir, "config.json"), `{"build_host":{"lock":"/tmp/example-build.lock","command":" "}}`)
	blank := loadBuildHost(dir)
	writeFile(t, filepath.Join(dir, "config.json"), `{"build_host":{"lock":"/tmp/example-build.lock"}}`)
	legacy := loadBuildHost(dir)
	for _, onWorker := range []bool{false, true} {
		if got, want := builderBuildHostRule(blank, onWorker), builderBuildHostRule(legacy, onWorker); got != want {
			t.Errorf("worker=%v: blank command changed legacy rule: %q; want %q", onWorker, got, want)
		}
	}
}

func TestPreseedClaudeOnboardingKeepsSymlinksShapesAndText(t *testing.T) {
	dir, real := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(dir, ".claude.json"), `{}`)
	target := filepath.Join(real, "settings.json")
	writeFile(t, target, `{"theme":{"base":"dark","accent":"blue"},"hooks":{"Stop":[{"command":"run 2>&1 && done <x>"}]}}`)
	if err := os.Symlink(target, filepath.Join(dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := preseedClaudeOnboarding(dir, "2.1.346"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "settings.json")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("settings.json link replaced: %v %v", info, err)
	}
	raw, _ := os.ReadFile(target)
	if !strings.Contains(string(raw), `run 2>&1 && done <x>`) {
		t.Fatalf("hook text escaped or lost: %s", raw)
	}
	doc := readJSONFile(t, target)
	if theme, ok := doc["theme"].(map[string]any); !ok || theme["accent"] != "blue" {
		t.Fatalf("non-string theme replaced: %v", doc["theme"])
	}
	if doc["skipDangerousModePermissionPrompt"] != true {
		t.Fatalf("flag not set through the link: %v", doc)
	}
}

func TestNewerClaudeVersion(t *testing.T) {
	for _, tc := range []struct {
		version, recorded string
		want              bool
	}{
		{"2.1.346", "2.1.300", true},
		{"2.1.346", "2.1.346", false},
		{"2.1.300", "2.1.346", false},
		{"2.10.0", "2.9.9", true},
		{"2.1.346", "", true},
		{"2.1.346", "garbage", true},
		{"", "2.1.346", false},
	} {
		if got := newerClaudeVersion(tc.version, tc.recorded); got != tc.want {
			t.Errorf("newerClaudeVersion(%q, %q) = %v", tc.version, tc.recorded, got)
		}
	}
}

func TestStuckReasonLeavesOrdinaryDialogsAndCountdownsUnnamed(t *testing.T) {
	old := transcriptExists
	defer func() { transcriptExists = old }()
	transcriptExists = func(string) bool { return true }
	now := time.Now()
	m := state.RunManifest{Agent: "claude", SessionID: "s", CreatedAt: now.Add(-time.Hour)}
	conversation := "⏺ The request timeout now defaults to 30s after this change.\n\n"
	rule := " " + strings.Repeat("─", 40) + "\n"
	question := conversation + rule + "  Which branch should I use?\n  ❯ 1. main\n    2. release\n\n  enter to confirm · esc to cancel\n"
	if got := stuckReason(m, question, now); strings.Contains(got, "stall=") || !strings.Contains(got, "prompt") {
		t.Errorf("question dialog with announcement words above it: %q", got)
	}
	countdown := conversation + rule + "  Allow this command? Claude Code will automatically block this request in 30s\n  ❯ Yes\n    No\n\n  enter to confirm · esc to cancel\n"
	if got := stuckReason(m, countdown, now); got != "" {
		t.Errorf("self-clearing prompt flagged: %q", got)
	}
	// Announcement text with no dialog footer is conversation, even before the transcript exists.
	transcriptExists = func(string) bool { return false }
	m.CreatedAt = now
	if got := stuckReason(m, "Autocompact now defaults to 400k tokens\n  Apply (all models)\n  Keep 1M\n", now); got != "" {
		t.Errorf("footerless announcement text flagged: %q", got)
	}
}
