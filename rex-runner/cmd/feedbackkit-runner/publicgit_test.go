package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	publicCloneURL = "https://github.com/example/public-kit.git"
	botEmail       = "builder@example.com"
	ownerEmail     = "owner@example.com"
)

func setupPublicGit(t *testing.T) (template, bare string, git func(dir string, args ...string) string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	root := t.TempDir()
	template = filepath.Join(root, "template")
	hooks := filepath.Join(template, "hooks")
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	prePush, err := os.ReadFile("../../git-template/hooks/pre-push")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), prePush, 0o755); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(root, "config.json")
	if err := os.WriteFile(policy, []byte(`{"public_git":{
		"repos":["example/public-kit"],
		"identity":{"name":"Example Builder","email":"builder@example.com"},
		"allowed_emails":["builder@example.com","owner@example.com"]
	}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("python3", "../../git-template/configure.py", policy, template).CombinedOutput(); err != nil {
		t.Fatalf("configure public policy: %v\n%s", err, out)
	}
	git = func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	bare = filepath.Join(root, "remote.git")
	seed := filepath.Join(root, "seed")
	git(root, "init", "-q", "--bare", "--initial-branch=main", bare)
	git(root, "init", "-q", "--initial-branch=main", seed)
	git(seed, "-c", "user.name=Historical author", "-c", "user.email=historical@example.com", "commit", "-q", "--allow-empty", "-m", "Already public")
	git(seed, "push", bare, "main")
	return template, bare, git
}

func TestPublicBuilderIdentityIsPersistedAndOverridesOwnerSettings(t *testing.T) {
	template, bare, git := setupPublicGit(t)
	for _, tc := range []struct {
		name, url, wantName, wantEmail string
	}{
		{"HTTPS", publicCloneURL, "Example Builder", botEmail},
		{"SSH", "git@github.com:example/public-kit", "Example Builder", botEmail},
		{"case insensitive repository", "https://github.com/Example/Public-Kit.git", "Example Builder", botEmail},
		{"unlisted repo", "git@github.com:example/public-kit-private.git", "Local", "local@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			clone := filepath.Join(root, "clone")
			global := filepath.Join(root, "global")
			owner := filepath.Join(root, "owner")
			if err := os.WriteFile(global, []byte("[user]\n  name = Local\n  email = local@example.com\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(owner, []byte("[user]\n  name = Owner\n  email = configured-owner@example.com\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_GLOBAL", global)
			git(root, "-c", "url.file://"+bare+".insteadOf="+tc.url, "clone", "-q", "--no-checkout", "--template="+template, tc.url, clone)
			if name, email := git(clone, "config", "user.name"), git(clone, "config", "user.email"); name != tc.wantName || email != tc.wantEmail {
				t.Fatalf("clone identity = %q <%s>, want %q <%s>", name, email, tc.wantName, tc.wantEmail)
			}
			wrapped := withGitSettings([]string{"git", "-C", clone, "config", "user.email"}, map[string]string{"example": owner}, template)
			got, err := exec.Command(wrapped[0], wrapped[1:]...).CombinedOutput()
			want := tc.wantEmail
			if want != botEmail {
				want = "configured-owner@example.com"
			}
			if err != nil || strings.TrimSpace(string(got)) != want {
				t.Fatalf("builder identity = %q, %v, want %q", got, err, want)
			}
		})
	}
}

func TestPublicPrePushChecksNewAuthorAndCommitterEmails(t *testing.T) {
	for _, tc := range []struct {
		name, author, committer, ref string
		public, blocked              bool
	}{
		{"both allowed on a new branch with old remote history", botEmail, ownerEmail, "refs/heads/validation", true, false},
		{"unapproved author", "private@example.com", botEmail, "refs/heads/validation", true, true},
		{"unapproved committer on tag", botEmail, "private@example.com", "refs/tags/test-release", true, true},
		{"unlisted destination", "private@example.com", "private@example.com", "refs/heads/validation", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			template, bare, git := setupPublicGit(t)
			root := t.TempDir()
			clone := filepath.Join(root, "clone")
			url := publicCloneURL
			if !tc.public {
				url = "https://github.com/example/private-kit.git"
			}
			rewrite := "url.file://" + bare + ".insteadOf"
			git(root, "-c", rewrite+"="+url, "clone", "-q", "--template="+template, url, clone)
			git(clone, "config", rewrite, url)
			t.Setenv("GIT_AUTHOR_NAME", "Author")
			t.Setenv("GIT_AUTHOR_EMAIL", tc.author)
			t.Setenv("GIT_COMMITTER_NAME", "Committer")
			t.Setenv("GIT_COMMITTER_EMAIL", tc.committer)
			git(clone, "commit", "-q", "--allow-empty", "-m", "New commit")
			cmd := exec.Command("git", "-C", clone, "push", "origin", "HEAD:"+tc.ref)
			output, err := cmd.CombinedOutput()
			if tc.blocked != (err != nil) || (tc.blocked && !strings.Contains(string(output), "public-repo allowlist")) {
				t.Fatalf("push err=%v, output=%s, want blocked=%v", err, output, tc.blocked)
			}
			exists := exec.Command("git", "-C", bare, "show-ref", "--verify", "--quiet", tc.ref).Run() == nil
			if exists == tc.blocked {
				t.Fatalf("destination ref exists=%v, want %v", exists, !tc.blocked)
			}
		})
	}
}

func TestPublicPrePushChecksAnnotatedTaggersOnPublicCommits(t *testing.T) {
	template, bare, git := setupPublicGit(t)
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	rewrite := "url.file://" + bare + ".insteadOf"
	git(root, "-c", rewrite+"="+publicCloneURL, "clone", "-q", "--template="+template, publicCloneURL, clone)
	git(clone, "config", rewrite, publicCloneURL)
	for _, tc := range []struct {
		name, email string
		blocked     bool
	}{
		{"bad-tagger", "private@example.com", true},
		{"allowed-tagger", botEmail, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git(clone, "-c", "user.name=Tagger", "-c", "user.email="+tc.email, "tag", "-a", tc.name, "-m", "Test release")
			ref := "refs/tags/" + tc.name
			out, err := exec.Command("git", "-C", clone, "push", "origin", ref).CombinedOutput()
			if tc.blocked != (err != nil) || (tc.blocked && !strings.Contains(string(out), "tagger email")) {
				t.Fatalf("push err=%v, output=%s, want blocked=%v", err, out, tc.blocked)
			}
			exists := exec.Command("git", "-C", bare, "show-ref", "--verify", "--quiet", ref).Run() == nil
			if exists == tc.blocked {
				t.Fatalf("destination tag exists=%v, want %v", exists, !tc.blocked)
			}
		})
	}
}
