package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// The Worker identifies the shipped run. Verify the reported revision
// independently: an evaluation outcome alone says nothing about ancestry.
var reportedPull = regexp.MustCompile(`^https://github.com/([\w.-]+/[\w.-]+)/pull/([0-9]+)(?:/files)?$`)

func verifyWindowCommit(ctx context.Context, m state.RunManifest, head string) error {
	return verifyReportedRevision(ctx, m, head, func(repo, path string) ([]byte, error) {
		return issues.GHDo(repo, "GET", path, nil)
	})
}

func verifyReportedRevision(ctx context.Context, m state.RunManifest, head string, lookup func(string, string) ([]byte, error)) error {
	contains := func(base, tip string) bool {
		if ctx.Err() != nil {
			return false
		}
		raw, err := lookup(m.Repo, "repos/"+m.Repo+"/compare/"+base+"..."+tip)
		var cmp struct {
			Status string `json:"status"`
		}
		return err == nil && json.Unmarshal(raw, &cmp) == nil && (cmp.Status == "ahead" || cmp.Status == "identical")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ref := strings.TrimSuffix(strings.TrimSpace(m.PR), "/")
	sha := extractCommitSHA(ref)
	if head == "" {
		return errors.New("missing checkout HEAD")
	}
	var reviewed string
	if pull := reportedPull.FindStringSubmatch(ref); pull != nil && pull[1] == m.Repo {
		raw, err := lookup(m.Repo, "repos/"+m.Repo+"/pulls/"+pull[2])
		if err != nil {
			return err
		}
		var pr struct {
			Merged bool   `json:"merged"`
			SHA    string `json:"merge_commit_sha"`
			Head   struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		if json.Unmarshal(raw, &pr) != nil || !pr.Merged {
			return errors.New("reported pull request not merged")
		}
		sha = pr.SHA
		reviewed = pr.Head.SHA
	} else if !bareSHARe.MatchString(ref) && ref != m.Repo+"@"+sha && ref != "https://github.com/"+m.Repo+"/commit/"+sha {
		return errors.New("unverified report reference")
	}
	if !bareSHARe.MatchString(sha) || !repoCommitRefRe.MatchString(m.Repo+"@"+sha) {
		return errors.New("missing reported commit")
	}
	if head != sha {
		if reviewed != "" {
			if head != reviewed {
				return errors.New("checkout differs from merged pull request")
			}
		} else {
			if !bareSHARe.MatchString(head) {
				return errors.New("invalid checkout HEAD")
			}
			if !contains(head, sha) {
				return errors.New("checkout HEAD not included in reported commit")
			}
		}
	}
	branch, err := issueGitHub.DefaultBranch(m.Repo)
	if err != nil {
		return err
	}
	if !contains(sha, branch) {
		return errors.New("reported commit not verified on default branch")
	}
	return nil
}

func reportingPID(ctx context.Context, rc *rex.Client, m state.RunManifest) int {
	if m.RexBlockID == "" || m.RexBlockID != os.Getenv("REX_BLOCK") {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	proc, err := rc.BlockProcess(ctx, m.RexSessionID, m.RexBlockID)
	if err != nil || proc == nil || proc.Foreground == nil || !matchesBuilderAgent(m.Agent, proc.Foreground) {
		return 0
	}
	return proc.Foreground.PID
}

func supportsAgentExit(agent string) bool {
	switch agent {
	case "codex", "claude":
		return true
	default:
		return false
	}
}

func matchesBuilderAgent(agent string, fg *rex.BlockForeground) bool {
	switch agent {
	case "codex":
		return fg.Is("codex")
	case "claude":
		return fg.Is("claude", "claude-switch")
	case "agy":
		return fg.Is("agy", "antigravity")
	}
	return false
}

func windowChecks(cfg config.Config, rc *rex.Client, processes func(context.Context, state.RunManifest, int) error) *reaper.WindowChecks {
	// Only the over-budget path uses a snapshot. Every action still
	// requires fresh, cross-session identity checks.
	live := map[string]map[string]bool{}
	return &reaper.WindowChecks{
		Live: func(ctx context.Context, m state.RunManifest) bool {
			if m.Host != "" {
				return true
			}
			if live[m.RexSessionID] == nil {
				live[m.RexSessionID] = map[string]bool{}
				windows, err := rc.ListWindows(ctx, m.RexSessionID)
				if err != nil {
					return false
				}
				for _, w := range windows {
					live[m.RexSessionID][w.WindowID] = true
				}
			}
			return live[m.RexSessionID][m.RexWindowID]
		},
		VerifyCommit: verifyWindowCommit,
		Inspect: func(ctx context.Context, m state.RunManifest) (reaper.BuilderWindow, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if !runID.MatchString(m.ChatID) || m.ChatID == mainTabSpec(cfg).WindowLabel || m.ChatID == orchestratorTabSpec(cfg).WindowLabel {
				return reaper.BuilderWindow{}, errors.New("protected window label")
			}
			runs, err := state.ListAll(cfg.RunsDir)
			if err != nil {
				return reaper.BuilderWindow{}, err
			}
			for _, other := range runs {
				if other.Dir == m.Dir || other.Host != m.Host || (other.RexSessionID != "" && other.RexSessionID != m.RexSessionID) || other.Status == state.StatusReaped {
					continue
				}
				if other.RexBlockID == m.RexBlockID || other.RexWindowID == m.RexWindowID {
					return reaper.BuilderWindow{}, errors.New("window claimed by another run")
				}
			}
			win, err := inspectBuilder(ctx, rc, m, true)
			if err != nil || !win.Present {
				return win, err
			}
			return win, processes(ctx, m, win.IdlePID)
		},
		SubmitExit: func(ctx context.Context, m state.RunManifest, pid int) error {
			tab := rex.CreatedWindow{SessionID: m.RexSessionID, WindowID: m.RexWindowID, BlockID: m.RexBlockID}
			_, err := submitInbox(ctx, rc, tab, pid, "/exit")
			return err
		},
		WaitForExit: func(ctx context.Context, m state.RunManifest, pid int) error {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			for {
				proc, err := rc.BlockProcess(ctx, m.RexSessionID, m.RexBlockID)
				if err != nil || proc == nil {
					return errors.New("builder exit unconfirmed")
				}
				if proc.Foreground == nil {
					if proc.LastExit != nil {
						return nil
					}
					return errors.New("builder exit unconfirmed")
				}
				if proc.Foreground.PID != pid {
					return errors.New("foreground changed while exiting")
				}
				select {
				case <-ctx.Done():
					return errors.New("builder exit unconfirmed")
				case <-time.After(100 * time.Millisecond):
				}
			}
		},
	}
}

// A targeted close uses the same authorization as the managed sweep.
func reportedWindowOptions(cfg config.Config, rc *rex.Client) reaper.Options {
	return reaper.Options{
		RunsDir: cfg.RunsDir, WindowOnly: true,
		Check:       cleanupGuard(worker.NewClient(cfg.WorkerURL, cfg.RunnerToken), worker.CleanupRequest{}),
		Windows:     windowChecks(cfg, rc, checkLiveProcesses),
		CloseWindow: rc.CloseWindow,
	}
}

func closeReportedWindow(ctx context.Context, cfg config.Config, opts reaper.Options, m state.RunManifest) (string, error) {
	if m.Status != state.StatusDone || m.Host != "" || m.Worker || !runID.MatchString(m.ChatID) || filepath.Base(m.Dir) != m.ChatID {
		return "", errors.New("not a local done builder")
	}
	if m.RexBlockID != "" && os.Getenv("REX_BLOCK") == m.RexBlockID {
		return "", errors.New("agent still in its reporting turn")
	}
	if cfg.RunnerToken == "" || cfg.WorkerURL == "" {
		return "", errors.New("shipment verification unavailable")
	}
	inventory, err := reaper.ReadRemoteInventory(cfg.RunsDir)
	if err != nil {
		return "", err
	}
	if remoteInventoryOverlaps(inventory, m.App, m.ChatID, false) {
		return "", errors.New("overlapping remote inventory")
	}
	opts.Match = func(run state.RunManifest) bool { return run == m }
	ds, err := reaper.Sweep(ctx, opts)
	if err != nil {
		return "", err
	}
	if len(ds) != 1 {
		return "", errors.New("window missing, changed or ineligible")
	}
	if ds[0].Action != "window" {
		return "", errors.New(ds[0].Reason)
	}
	return ds[0].Reason, nil
}
