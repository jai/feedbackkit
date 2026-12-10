package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestVersionInfo(t *testing.T) {
	origSHA, origTime, origDirty := buildSHA, buildTime, buildDirty
	defer func() { buildSHA, buildTime, buildDirty = origSHA, origTime, origDirty }()
	const at = "2026-01-02T03:04:05Z"
	for _, tc := range []struct{ sha, time, dirty, text, json string }{
		{"abc123", at, "false", "abc123 built=" + at + " dirty=false", `{"sha":"abc123","build_time":"` + at + `","dirty":false}`},
		{"abc123", at, "true", "abc123 built=" + at + " dirty=true", `{"sha":"abc123","build_time":"` + at + `","dirty":true}`},
		{"", "", "", "unknown built=unknown dirty=unknown", `{"sha":"unknown","build_time":"unknown","dirty":null}`},
	} {
		buildSHA, buildTime, buildDirty = tc.sha, tc.time, tc.dirty
		if got := currentVersion().String(); got != tc.text {
			t.Errorf("text = %q, want %q", got, tc.text)
		}
		raw, err := json.Marshal(statusSnapshot{Version: currentVersion()})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"version":`+tc.json) {
			t.Errorf("status JSON = %s, want version %s", raw, tc.json)
		}
	}
}

// The linker ignores a -X name that does not exist, so only a real build shows that the Makefile and the code agree.
func TestMakeBuildEmbedsVersion(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	build := func(vars ...string) string {
		t.Helper()
		bin := filepath.Join(t.TempDir(), "runner")
		args := append([]string{"-C", root, "build", "OUT=" + bin}, vars...)
		if out, err := exec.Command("make", args...).CombinedOutput(); err != nil {
			t.Fatalf("make build: %v\n%s", err, out)
		}
		out, err := exec.Command(bin, "version").Output()
		if err != nil {
			t.Fatalf("version: %v", err)
		}
		return strings.TrimSpace(string(out))
	}

	got := build("GIT_SHA=abc123", "BUILD_TIME=2026-01-02T03:04:05Z", "GIT_DIRTY=true")
	if want := "abc123 built=2026-01-02T03:04:05Z dirty=true"; got != want {
		t.Errorf("version = %q, want %q", got, want)
	}
	head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	want := regexp.MustCompile(`^` + strings.TrimSpace(string(head)) + ` built=\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ dirty=(true|false)$`)
	if got := build(); !want.MatchString(got) {
		t.Errorf("version = %q, want %s", got, want)
	}
}
