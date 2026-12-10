package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
)

// fakeClaudeSwitch is a claude-switch that logs its arguments and answers `pick` with output and exit code.
func fakeClaudeSwitch(t *testing.T, output string, exitCode string) (bin, argLog string) {
	t.Helper()
	dir := t.TempDir()
	bin, argLog = filepath.Join(dir, "claude-switch"), filepath.Join(dir, "args")
	script := "#!/bin/sh\necho \"$@\" >> '" + argLog + "'\ncat <<'EOF'\n" + output + "\nEOF\nexit " + exitCode + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argLog
}

const pickedWithReading = `{"account":"second","candidates":[{"name":"second","state":"usable"},{"name":"first","state":"unknown"}]}`

// The picked account is used only when claude-switch answers with a reading for it. Every other answer leaves the
// configured account in place, for builders and for tabs.
func TestNewSessionsUsePickElseConfiguredAccount(t *testing.T) {
	for _, tc := range []struct{ name, output, exitCode, picked string }{
		{"reading", pickedWithReading, "0", "second"},
		{"low on quota", `{"account":"second","candidates":[{"name":"second","state":"low"}]}`, "0", "second"},
		{"no readings", `{"account":"first","candidates":[{"name":"first","state":"unknown"}]}`, "0", ""},
		{"no account can be used", `{"account":"","candidates":[{"name":"first","state":"out"}]}`, "1", ""},
		{"fails after an answer", pickedWithReading, "1", ""},
		{"version without pick", "unknown subcommand", "2", ""},
		{"account missing from candidates", `{"account":"second","candidates":[]}`, "0", ""},
		{"empty", "", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, argLog := fakeClaudeSwitch(t, tc.output, tc.exitCode)
			cfg := config.Config{ClaudeSwitchBin: bin, BuilderConfigDir: "/home/x/.claude-two", StateDir: t.TempDir()}

			launch := newBuilderLaunch(context.Background(), cfg, "claude-opus-5-5")
			want := claudeLaunch{ConfigDir: "/home/x/.claude-two"}
			if tc.picked != "" {
				want.SwitchBin, want.Account = bin, tc.picked
			}
			if launch != want {
				t.Errorf("builder launch = %+v, want %+v", launch, want)
			}

			tabAccount := tc.picked
			if tabAccount == "" {
				tabAccount = "configured"
			}
			spec := persistentTabSpec{Agent: "claude", Launcher: "configured", Model: "claude-opus-5-5"}
			if cmd := strings.Join(tabCommand(cfg, spec, "sid", false), " "); !strings.Contains(cmd, bin+" run --account "+tabAccount+" -- ") {
				t.Errorf("tab command = %q, want account %q", cmd, tabAccount)
			}

			raw, err := os.ReadFile(argLog)
			if err != nil {
				t.Fatal(err)
			}
			if call := "pick --json --for new --model claude-opus-5-5\n"; string(raw) != call+call {
				t.Errorf("claude-switch was called with %q", raw)
			}
		})
	}
}

func TestPickWithoutClaudeSwitchUsesConfiguredAccount(t *testing.T) {
	cfg := config.Config{ClaudeSwitchBin: filepath.Join(t.TempDir(), "missing")}
	if got := pickClaudeAccount(context.Background(), cfg, ""); got != "" {
		t.Fatalf("picked %q without claude-switch", got)
	}
}

// A resumed tab leaves the choice to `claude-switch resume`, which keeps the session on its account. Asking pick here
// could move it.
func TestResumedTabDoesNotPick(t *testing.T) {
	bin, argLog := fakeClaudeSwitch(t, pickedWithReading, "0")
	spec := persistentTabSpec{Agent: "claude", Launcher: "configured", Model: "claude-opus-5-5"}
	cmd := strings.Join(tabCommand(config.Config{ClaudeSwitchBin: bin}, spec, "sid", true), " ")
	if !strings.Contains(cmd, bin+" resume sid --next -- ") || strings.Contains(cmd, "--account") {
		t.Fatalf("command = %q", cmd)
	}
	if _, err := os.Stat(argLog); !os.IsNotExist(err) {
		t.Fatal("claude-switch was asked to pick for a resumed tab")
	}
}

func TestBuilderCommandThroughClaudeSwitch(t *testing.T) {
	launch := claudeLaunch{SwitchBin: "/opt/claude-switch", Account: "second", ConfigDir: "/home/x/.claude-two"}
	start, err := builderCommand("claude", "claude-opus-5-5", "", "sid", "do it", launch, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{
		"env", "REX_SESSION_NAMING=false", "/opt/claude-switch", "run", "--account", "second",
		"--config-dir", "/home/x/.claude-two", "--",
		"--dangerously-skip-permissions", "--model", "claude-opus-5-5", "--session-id", "sid", "do it",
	}; !reflect.DeepEqual(start, want) {
		t.Errorf("start = %q, want %q", start, want)
	}
	resume, err := builderCommand("claude", "claude-opus-5-5", "", "sid", "", launch, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{
		"env", "REX_SESSION_NAMING=false", "/opt/claude-switch", "resume", "sid", "--next",
		"--config-dir", "/home/x/.claude-two", "--",
		"--dangerously-skip-permissions", "--model", "claude-opus-5-5",
	}; !reflect.DeepEqual(resume, want) {
		t.Errorf("resume = %q, want %q", resume, want)
	}
	launch.ConfigDir = ""
	plain, err := builderCommand("claude", "", "", "sid", "", launch, false)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plain, "--config-dir") {
		t.Errorf("without a configured folder = %q", plain)
	}
}

// A builder is resumed through claude-switch only if it was started through it, and in the configured folder either way.
func TestBuilderLaunchOnResumeFollowsManifest(t *testing.T) {
	cfg := config.Config{ClaudeSwitchBin: "/opt/claude-switch", BuilderConfigDir: "/home/x/.claude-two", StateDir: t.TempDir()}
	if got, want := builderLaunch(cfg, ""), (claudeLaunch{ConfigDir: "/home/x/.claude-two"}); got != want {
		t.Errorf("without an account = %+v, want %+v", got, want)
	}
	if got, want := builderLaunch(cfg, "second"), (claudeLaunch{SwitchBin: "/opt/claude-switch", Account: "second", ConfigDir: "/home/x/.claude-two"}); got != want {
		t.Errorf("with an account = %+v, want %+v", got, want)
	}
}

// The limit belongs to the account the session runs on, which claude-switch knows; the configured one may differ.
func TestScanSessionLimitNamesNoAccount(t *testing.T) {
	bin, argLog := fakeClaudeSwitch(t, "", "0")
	scanSessionLimit(context.Background(), config.Config{ClaudeSwitchBin: bin, CoordLauncher: "configured"}, "sid")
	raw, err := os.ReadFile(argLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "limits --scan-session sid\n" {
		t.Fatalf("called with %q", raw)
	}
}
