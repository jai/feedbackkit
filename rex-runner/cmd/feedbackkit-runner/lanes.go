package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
)

// ghLanesAPI is GitHub through `gh api`, as the jai-agents app for repo when `jai-agents-token` gives a token.
type ghLanesAPI struct {
	ctx  context.Context
	repo string
	tok  string
}

func (a *ghLanesAPI) appToken() string { return a.tok }

type cachedLanesToken struct {
	value string
	until time.Time
}

// jai-agents-token prints only the one-hour token. Leave ten minutes
// for minting and clock skew when no expiry timestamp is available.
const lanesTokenLifetime = 50 * time.Minute

var lanesTokens sync.Map

func newGHLanesAPI(ctx context.Context, repo string) *ghLanesAPI {
	a := &ghLanesAPI{ctx: ctx, repo: repo}
	if cached, ok := lanesTokens.Load(repo); ok {
		token := cached.(cachedLanesToken)
		if time.Now().Before(token.until) {
			a.tok = token.value
			return a
		}
		lanesTokens.Delete(repo)
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if tok, err := exec.CommandContext(tctx, "jai-agents-token", repo).Output(); err == nil {
		a.tok = strings.TrimSpace(string(tok))
		if a.tok != "" {
			lanesTokens.Store(repo, cachedLanesToken{value: a.tok, until: time.Now().Add(lanesTokenLifetime)})
		}
	}
	return a
}

func (a *ghLanesAPI) run(method, path, accept string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	gh := "/opt/homebrew/bin/gh"
	if _, err := os.Stat(gh); err != nil {
		gh = "gh"
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	args := []string{"api", "-X", method, path, "-H", "Accept: " + accept, "-H", "X-GitHub-Api-Version: 2022-11-28"}
	if body != nil {
		args = append(args, "--input", "-")
	}
	cmd := exec.CommandContext(ctx, gh, args...)
	cmd.Env = os.Environ()
	if a.tok != "" {
		cmd.Env = append(cmd.Env, "GH_TOKEN="+a.tok)
	}
	if body != nil {
		cmd.Stdin = bytes.NewReader(body)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "HTTP 401") {
			lanesTokens.Delete(a.repo)
		}
		msg := strings.TrimSpace(stderr.String() + " " + string(out))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("gh api %s %s: %w: %s", method, path, err, msg)
	}
	return out, nil
}

func (a *ghLanesAPI) Get(path, accept string) ([]byte, error) { return a.run("GET", path, accept, nil) }
func (a *ghLanesAPI) Post(path string, body []byte) ([]byte, error) {
	return a.run("POST", path, "", body)
}

// newLanesAPI is a variable so tests can serve GitHub from fixtures.
var newLanesAPI = func(ctx context.Context, repo string) lanes.API { return newGHLanesAPI(ctx, repo) }

func exitLanes(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := cmdLanes(ctx, args, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "feedbackkit-runner lanes: %v\n", err)
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	return 0
}

const lanesUsage = "usage: feedbackkit-runner lanes --repo <owner/repo> --base <sha|ref> --head <sha|ref> [--dispatch --ref <branch> [--mac-lane <file>]] [--json]"

// cmdLanes prints every workflow a merge of --head into the repo's default branch starts, read from the workflows'
// own push filters through the GitHub API, and with --dispatch starts Mac lanes within the budget on --ref.
func cmdLanes(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lanes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, lanesUsage)
		fmt.Fprintln(stderr, `
Lists every workflow whose on.push filter matches the default branch and the base...head diff (a squash merge's
files): what a merge to the default branch starts. Lanes without workflow_dispatch can't run before the merge and are
flagged. --dispatch runs all non-Mac lanes and the Mac lanes that fit on --ref (a pushed branch at head) and prints
the run ids. It starts none when a selected lane can't be dispatched or --ref isn't at --head.
Mac builder lanes need an open slot in the repo and no active Mac release. Use --mac-lane to run a single named Mac lane.
Workflows named for side effects (release, deploy, publish, notify,
upload, sync, cleanup) are never dispatched, unless the name starts with test- or lint- (lint-release-clock.yml runs).`)
		fs.PrintDefaults()
	}
	repo := fs.String("repo", "", "owner/repo")
	base := fs.String("base", "", "base commit, branch or tag (accepts ^ and ~N), usually the default branch")
	head := fs.String("head", "", "head commit, branch or tag (accepts ^ and ~N)")
	dispatch := fs.Bool("dispatch", false, "run non-Mac lanes and Mac lanes within budget on --ref")
	pool := fs.Int("mac-pool-size", lanes.DefaultMacPoolSize, "Mac runner count when the repository runner list is unavailable")
	poolRepos := fs.String("mac-pool-repos", defaultMacPoolRepos, "comma-separated repositories sharing the xcode-27 pool")
	macLane := fs.String("mac-lane", "", "dispatch just this Mac workflow file (requires --dispatch)")
	ref := fs.String("ref", "", "branch to dispatch on (with --dispatch)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	budget, err := parseMacPool(*pool, *poolRepos)
	if err != nil {
		return err
	}
	if fs.NArg() != 0 || !strings.Contains(*repo, "/") || *base == "" || *head == "" || *dispatch != (*ref != "") || (*macLane != "" && !*dispatch) {
		return errors.New(lanesUsage)
	}
	api := newLanesAPI(ctx, *repo)
	result, err := lanes.Read(api, *repo, *base, *head)
	if err != nil {
		return err
	}
	var runs []lanes.Run
	var dispatchErr error
	if *dispatch {
		runs, dispatchErr = dispatchLanes(&poolAPI{ctx: ctx, clients: map[string]lanes.API{strings.ToLower(*repo): api}}, result, *ref, *macLane, budget)
	}
	if *asJSON {
		out := struct {
			lanes.Result
			Undispatchable []string    `json:"undispatchable"`
			Ref            string      `json:"ref,omitempty"`
			Runs           []lanes.Run `json:"runs,omitempty"`
			Error          string      `json:"error,omitempty"`
		}{Result: result, Undispatchable: lanes.Refused(result.Lanes), Ref: *ref, Runs: runs}
		if out.Undispatchable == nil {
			out.Undispatchable = []string{}
		}
		if dispatchErr != nil {
			out.Error = dispatchErr.Error()
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return err
		}
		return dispatchErr
	}
	for _, l := range result.Lanes {
		switch {
		case l.BaseOnly:
			fmt.Fprintf(stdout, "%s\tonly in base: this diff removes it\n", l.File)
		case !l.Dispatch:
			fmt.Fprintf(stdout, "%s\tNO workflow_dispatch: can't run before the merge\n", l.File)
		case l.Mac:
			fmt.Fprintf(stdout, "%s\tMac\n", l.File)
		default:
			fmt.Fprintln(stdout, l.File)
		}
	}
	short := func(s string) string { return s[:12] }
	fmt.Fprintf(stderr, "%d lane(s) a merge to %s starts: %s...%s (merge base %s), %d changed file(s)\n",
		len(result.Lanes), result.DefaultBranch, short(result.Base), short(result.Head), short(result.MergeBase), result.Files)
	for _, r := range runs {
		if r.Waiting {
			fmt.Fprintf(stdout, "waiting for Mac slot: %s (rerun with --mac-lane %s when free)\n", r.File, r.File)
			continue
		}
		if r.Error != "" {
			fmt.Fprintf(stdout, "FAILED %s on %s: %s\n", r.File, *ref, r.Error)
			continue
		}
		fmt.Fprintf(stdout, "dispatched %s on %s: run %d %s\n", r.File, *ref, r.ID, r.URL)
	}
	return dispatchErr
}

// A local lock keeps two lanes commands from both observing an empty queue
// before either has posted. Direct gh dispatches are handled by serve.
func macDispatchLock() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte("xcode-27"))
	return filepath.Join(cache, "feedbackkit-runner", "mac-dispatch", fmt.Sprintf("%x.lock", key)), nil
}

func dispatchLanes(api lanes.API, result lanes.Result, ref, macLane string, pool lanes.MacPool) ([]lanes.Run, error) {
	if macLane != "" {
		var selected []lanes.Lane
		for _, lane := range result.Lanes {
			if lane.Mac && lane.File == macLane {
				selected = append(selected, lane)
			}
		}
		if len(selected) != 1 {
			return nil, fmt.Errorf("nothing was started: %q is not a Mac lane in this diff", macLane)
		}
		result.Lanes = selected
	}
	for _, lane := range result.Lanes {
		if !lane.Mac {
			continue
		}
		path, err := macDispatchLock()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return nil, fmt.Errorf("nothing was started: Mac dispatch lock for %s: %w", result.Repo, err)
		}
		// Wake the local guard on its next minute tick, including after
		// a partial dispatch or a lost response to the POST.
		defer func() {
			now := time.Now()
			_ = os.Chtimes(path, now, now)
		}()
		break
	}
	return lanes.Dispatch(api, result.Repo, ref, result.Head, result.Lanes, pool, time.Now, func() { time.Sleep(3 * time.Second) })
}
