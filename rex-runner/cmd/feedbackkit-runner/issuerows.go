package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// linkChatTo ties a chat to an issue a person names (`issue link`): for a chat whose bug already has an issue that
// matching would not find, such as one without the feedback label.
// With replace, a chat already tracked elsewhere moves: its old issue is given up (issues.Tracker.Detach), then the
// chat is linked to the new one.
func linkChatTo(ctx context.Context, cfg config.Config, chatID, repo string, number int, replace bool, opt issues.Options) (issues.Outcome, error) {
	chatID = chatIDOf(chatID)
	var out issues.Outcome
	var handOff issues.Triage
	defer func() {
		if handOff.Issue != 0 {
			handOffReopen(cfg, chatID, handOff)
		}
	}()
	err := state.WithChatLock(cfg.StateDir, chatID+".triage", func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			return err
		}
		if repo == "" {
			repo = rec.Repo
		}
		if repo == "" {
			return errors.New("the chat names no repo: pass --repo")
		}
		var old *issues.Triage
		if t := rec.Triage; t != nil && t.Issue != 0 {
			if t.Repo == repo && t.Issue == number {
				out = issues.Outcome{Triage: *t, Plan: []string{"already linked"}}
				return nil
			}
			if !replace {
				return fmt.Errorf("chat %s is tracked as %s; pass --replace to move it", chatID, t.IssueRef())
			}
			if t.Repo != repo {
				return fmt.Errorf("chat %s is tracked on %s; a move stays in one repo", chatID, t.Repo)
			}
			cur := *t
			old = &cur
		}
		tr, err := issueTracker(cfg)
		if err != nil {
			return err
		}
		var detachPlan []string
		if old != nil {
			// The target must be a real issue before anything changes.
			target, err := issueGitHub.Get(repo, number)
			if err != nil {
				return fmt.Errorf("read %s#%d: %w", repo, number, err)
			}
			if target.PullRequest {
				return fmt.Errorf("%s#%d is a pull request, not an issue", repo, number)
			}
			// The old issue is given up first: if that fails nothing else has changed, and the same command again
			// finishes the move. Linking last keeps the target's own reopen history.
			dopt := opt
			dopt.KeepOpen = sharedIssue(cfg, chatID, old.Repo, old.Issue)
			detachPlan, err = tr.Detach(*old, chatID, number, dopt)
			if err != nil {
				return fmt.Errorf("the chat stays on %s: %w", old.IssueRef(), err)
			}
			if dopt.KeepOpen && !opt.DryRun && old.Action == issues.ActionReopened && old.PriorState != "" {
				handOff = *old // the chats still on it can put it back
			}
		}
		out, err = tr.LinkTo(ctx, reportOf(rec), rec.Triage, repo, number, opt)
		if err != nil {
			if old != nil {
				return fmt.Errorf("%s was given up, but the link to #%d failed (run the same command again): %w", old.IssueRef(), number, err)
			}
			return err
		}
		out.Plan = append(detachPlan, out.Plan...)
		if old != nil {
			out.Triage.Overrides = append(out.Triage.Overrides, issues.Override{At: issueNow(), From: old.Issue, To: number, Why: "moved by hand"})
		}
		if opt.DryRun {
			return nil
		}
		return saveTriage(cfg, chatID, out.Triage)
	})
	return out, err
}

// rowLedgerFile records the issue each row got, so a rerun of a list never opens a row twice.
const rowLedgerFile = "issue-rows.json"

type rowRecord struct {
	Repo  string    `json:"repo"`
	Issue int       `json:"issue"`
	URL   string    `json:"url"`
	At    time.Time `json:"at"`
	// Pending marks an issue a run set out to open and did not record: the next run reads the repo's issues since
	// At for it before it opens one.
	Pending bool `json:"pending,omitempty"`
}

func loadRowLedger(cfg config.Config) (map[string]rowRecord, error) {
	m := map[string]rowRecord{}
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, rowLedgerFile))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(raw, &m)
}

// rowSource names a list by its full path, so two lists never share row keys. Only a hash of it reaches an issue.
func rowSource(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return filepath.Clean(abs)
}

// listRow is a row as the list gives it; Primary marks the bug a chat's own issue covers, which this path skips.
type listRow struct {
	issues.Row
	Primary bool `json:"primary"`
}

func readRows(path, source string) ([]listRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []listRow
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r listRow
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if err := r.Normalize(source); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if !(r.Primary && r.Chat != "") {
			if err := r.NeedsTitle(); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
		}
		if seen[r.ID] {
			return nil, fmt.Errorf("line %d: row id %s appears twice", n, r.ID)
		}
		seen[r.ID] = true
		rows = append(rows, r)
	}
	return rows, sc.Err()
}

// rowResult is one row's line in the command's output.
type rowResult struct {
	issues.RowOutcome
	Skipped string `json:"skipped,omitempty"`
}

// openRows gives each row of a list that no chat's own issue covers its issue (`issue open --no-chat --from`). At
// most limit rows write to GitHub (0: no limit); each new issue is read back before it is recorded. It stops at the
// first error, with every row before it recorded.
func openRows(ctx context.Context, cfg config.Config, path, source string, limit int, dryRun bool) ([]rowResult, error) {
	if source == "" {
		source = rowSource(path)
	}
	rows, err := readRows(path, source)
	if err != nil {
		return nil, err
	}
	tr, err := issueTracker(cfg)
	if err != nil {
		return nil, err
	}
	var results []rowResult
	writes := 0
	planned := map[string]issues.RowOutcome{} // groups already given their issue in this run
	err = state.WithChatLock(cfg.StateDir, "issue-rows", func() error {
		ledger, err := loadRowLedger(cfg)
		if err != nil {
			return err
		}
		for _, r := range rows {
			key := r.Key(source)
			if r.Primary && r.Chat != "" {
				results = append(results, rowResult{RowOutcome: issues.RowOutcome{Key: key, Repo: r.Repo}, Skipped: "the chat's own bug: `issue open --chat " + r.Chat + "` or `issue link` covers it"})
				continue
			}
			if r.State == "released" && r.ExistingIssue == 0 {
				results = append(results, rowResult{RowOutcome: issues.RowOutcome{Key: key, Repo: r.Repo}, Skipped: "released: no issue wanted"})
				continue
			}
			if rec, ok := ledger[key]; ok && rec.Repo != r.Repo {
				return fmt.Errorf("row %s was recorded for %s, not %s: give this list its own --source", key, rec.Repo, r.Repo)
			}
			if rec, ok := ledger[key]; ok && !rec.Pending {
				done := issues.RowOutcome{Key: key, Repo: rec.Repo, Issue: rec.Issue, URL: rec.URL, Action: "recorded"}
				if r.Group != "" {
					// The list may have moved this row into a group that already has its own issue.
					if g, ok := ledger[r.GroupKey(source)]; ok && !g.Pending && (g.Repo != rec.Repo || g.Issue != rec.Issue) {
						return fmt.Errorf("row %s was recorded as %s#%d, but group %s is %s#%d: the list changed", key, rec.Repo, rec.Issue, r.Group, g.Repo, g.Issue)
					}
					if prev, seen := planned[r.GroupKey(source)]; seen && prev.Issue != rec.Issue {
						return fmt.Errorf("row %s: group %s has #%d and #%d", key, r.Group, prev.Issue, rec.Issue)
					} else if !seen {
						planned[r.GroupKey(source)] = done
						// The group adopts this row's issue: record it, so a later batch's members join it too.
						if g, ok := ledger[r.GroupKey(source)]; ok && g.Pending {
							return fmt.Errorf("group %s has an issue an earlier run may have opened on %s and not recorded: finish that run before row %s joins the group", r.Group, g.Repo, key)
						} else if !ok && !dryRun {
							ledger[r.GroupKey(source)] = rec
							if err := state.WriteAtomic(filepath.Join(cfg.StateDir, rowLedgerFile), ledger); err != nil {
								return err
							}
						}
					}
				}
				results = append(results, rowResult{RowOutcome: done})
				continue
			}
			grouped := r.Group != ""
			if grouped {
				gk := r.GroupKey(source)
				shared, ok := planned[gk]
				if !ok {
					if rec, done := ledger[gk]; done && !rec.Pending {
						shared, ok = issues.RowOutcome{Repo: rec.Repo, Issue: rec.Issue, URL: rec.URL}, true
					}
				}
				if ok {
					if shared.Repo != r.Repo {
						return fmt.Errorf("row %s: group %s spans %s and %s", key, r.Group, shared.Repo, r.Repo)
					}
					if r.ExistingIssue != 0 && r.ExistingIssue != shared.Issue {
						return fmt.Errorf("row %s: group %s already has %s#%d, not #%d", key, r.Group, shared.Repo, shared.Issue, r.ExistingIssue)
					}
					results = append(results, rowResult{RowOutcome: issues.RowOutcome{Key: key, Repo: r.Repo, Issue: shared.Issue, URL: shared.URL, Action: "grouped", Plan: []string{"shares " + gk}}})
					if !dryRun {
						ledger[key] = rowRecord{Repo: r.Repo, Issue: shared.Issue, URL: shared.URL, At: issueNow()}
						if err := state.WriteAtomic(filepath.Join(cfg.StateDir, rowLedgerFile), ledger); err != nil {
							return err
						}
					}
					continue
				}
			}
			if limit > 0 && writes >= limit {
				results = append(results, rowResult{RowOutcome: issues.RowOutcome{Key: key, Repo: r.Repo}, Skipped: "past --limit"})
				continue
			}
			if r.Related == 0 && r.Chat != "" {
				if c, err := state.LoadChat(cfg.StateDir, r.Chat); err == nil && c.Triage != nil && c.Triage.Repo == r.Repo && c.Triage.Issue != 0 {
					r.Related = c.Triage.Issue
				}
			}
			issueKey := key
			if grouped {
				issueKey = r.GroupKey(source) // the issue is the group's: its marker names the group
			}
			var pending time.Time
			if rec, ok := ledger[issueKey]; ok && rec.Pending {
				if rec.Repo != r.Repo {
					return fmt.Errorf("row %s: an issue for it may already be open on %s, not %s: give this list its own --source", key, rec.Repo, r.Repo)
				}
				pending = rec.At
			} else if !dryRun && r.ExistingIssue == 0 {
				// Say what is about to be opened before opening it, so a run that stops after GitHub took it is found.
				ledger[issueKey] = rowRecord{Repo: r.Repo, At: issueNow(), Pending: true}
				if err := state.WriteAtomic(filepath.Join(cfg.StateDir, rowLedgerFile), ledger); err != nil {
					return err
				}
			}
			out, err := tr.OpenRow(ctx, r.Row, issueKey, pending, issues.Options{DryRun: dryRun})
			out.Key = key
			results = append(results, rowResult{RowOutcome: out})
			if err != nil {
				return fmt.Errorf("row %s: %w", key, err)
			}
			if out.Wrote {
				writes++
			}
			if !dryRun && (out.Action == issues.RowCreated || out.Action == issues.RowFound) {
				if err := readBackRow(r.Row, out); err != nil {
					return fmt.Errorf("row %s: %w", key, err)
				}
			}
			if grouped {
				planned[r.GroupKey(source)] = out
			}
			if dryRun {
				continue
			}
			ledger[key] = rowRecord{Repo: out.Repo, Issue: out.Issue, URL: out.URL, At: issueNow()}
			if grouped {
				ledger[r.GroupKey(source)] = ledger[key]
			}
			if err := state.WriteAtomic(filepath.Join(cfg.StateDir, rowLedgerFile), ledger); err != nil {
				return err
			}
		}
		return nil
	})
	return results, err
}

// readBackRow checks a new issue on GitHub: its title, its labels and its state are what was sent.
func readBackRow(row issues.Row, out issues.RowOutcome) error {
	got, err := issueGitHub.Get(out.Repo, out.Issue)
	if err != nil {
		return fmt.Errorf("read back %s#%d: %w", out.Repo, out.Issue, err)
	}
	if out.Rendered != nil && got.Title != out.Rendered.Title {
		return fmt.Errorf("read back %s#%d: the title differs from what was sent", out.Repo, out.Issue)
	}
	for _, l := range append(append([]string(nil), issues.Labels...), row.Labels...) {
		if !slices.ContainsFunc(got.Labels, func(h string) bool { return strings.EqualFold(h, l) }) {
			return fmt.Errorf("read back %s#%d: label %s is missing", out.Repo, out.Issue, l)
		}
	}
	if want := map[bool]string{true: "closed", false: "open"}[row.Closed]; got.State != want {
		return fmt.Errorf("read back %s#%d: it is %s, not %s", out.Repo, out.Issue, got.State, want)
	}
	return nil
}

// rowSummary counts a run's rows per repo and action.
func rowSummary(results []rowResult) []string {
	counts := map[string]int{}
	for _, r := range results {
		what := r.Action
		if r.Skipped != "" {
			what = "skipped"
		}
		counts[r.Repo+" "+what]++
	}
	var lines []string
	for k, n := range counts {
		lines = append(lines, fmt.Sprintf("%s: %d", k, n))
	}
	sort.Strings(lines)
	return lines
}
