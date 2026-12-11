package issues

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// LinkTo ties a chat to an issue a person names: no model, no matching. A closed issue is reopened as a regression
// unless the chat already finished. The issue gets the feedback and bug labels it lacks.
func (tr Tracker) LinkTo(ctx context.Context, r Report, prev *Triage, repo string, number int, opt Options) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	issue, err := tr.GH.Get(repo, number)
	if err != nil {
		return Outcome{}, fmt.Errorf("read %s#%d: %w", repo, number, err)
	}
	if issue.PullRequest {
		return Outcome{}, fmt.Errorf("%s#%d is a pull request, not an issue", repo, number)
	}
	t := Triage{Status: StatusPending, Kind: KindBug, Repo: repo, Attempts: 1, Since: tr.now(), Forced: true}
	if prev != nil && prev.Finished {
		opt.Closed = true // a chat that had already finished stays finished: nothing is reopened, nothing posted
	}
	if prev != nil {
		t.Attempts, t.Overrides = prev.Attempts+1, prev.Overrides
		t.ReportText, t.ReportAt = prev.ReportText, prev.ReportAt // what was given by hand stays with the chat
		if !prev.Since.IsZero() {
			t.Since = prev.Since
		}
	}
	// The chat's own words stay its fields, so an undo opens its own issue from them.
	switch {
	case prev != nil && prev.Fields != nil:
		t.Fields = prev.Fields
	case strings.TrimSpace(r.Text) != "" || strings.TrimSpace(r.Title) != "":
		title := oneLine(r.Title, 80)
		if title == "" {
			title = oneLine(r.Text, 80)
		}
		t.Fields = &Fields{Title: title, Symptom: oneLine(r.Text, 300)}
	default:
		t.Fields = &Fields{Title: issue.Title}
	}
	out := Outcome{}
	if missing := missingLabels(issue.Labels, Labels); len(missing) > 0 {
		out.Plan = append(out.Plan, fmt.Sprintf("label %s#%d %s", repo, number, strings.Join(missing, ",")))
		if !opt.DryRun {
			if err := tr.GH.AddLabels(repo, number, missing); err != nil {
				return Outcome{}, fmt.Errorf("label %s#%d: %w", repo, number, err)
			}
		}
	}
	c := Candidate{Number: issue.Number, Title: issue.Title, State: issue.State, StateReason: issue.StateReason}
	if err := tr.link(&t, &out, r, repo, c, opt); err != nil {
		return Outcome{}, err
	}
	if issue.URL != "" {
		t.URL = issue.URL
	}
	t.Status, t.MatchConfidence, t.MatchReason, t.DecidedAt = StatusDone, 1, "linked by hand", tr.now()
	out.Triage = t
	return out, nil
}

func missingLabels(have, want []string) []string {
	var missing []string
	for _, l := range want {
		// GitHub matches label names without case and returns its own spelling.
		if !slices.ContainsFunc(have, func(h string) bool { return strings.EqualFold(h, l) }) {
			missing = append(missing, l)
		}
	}
	return missing
}

// Row is one bug from a list (a ledger) that no chat's own issue covers: a bug an agent found, or a second bug
// raised in a chat whose issue is about another. Its words go through the same template and gate as a chat's.
type Row struct {
	// ID is the row's name in its list; with the list's source it names the issue, so a rerun never opens it twice.
	ID  string `json:"id"`
	Row int    `json:"row"`
	// Chat is the chat the bug was raised in, if any. A row whose chat's own issue is this bug is not a row: link
	// the chat instead.
	Chat          string    `json:"chat"`
	Repo          string    `json:"repo"`
	ExistingIssue int       `json:"existing_issue"`
	Related       int       `json:"related"`
	Title         string    `json:"title"`
	Symptom       string    `json:"symptom"`
	Expected      string    `json:"expected"`
	Area          string    `json:"area"`
	Platform      string    `json:"platform"`
	Labels        []string  `json:"labels"`
	Closed        bool      `json:"closed"`
	FirstSeen     time.Time `json:"first_seen"`
	// Group joins rows that are one bug: they share one issue, written from the group's first row.
	Group string `json:"group"`
	// State is the list's word for where the bug stands. Only "released" (fixed and released) changes anything: it
	// wants no issue. Others, such as "open" or "on-main", are kept as the list's own information.
	State string `json:"state"`
}

// GroupKey names a group's shared issue.
// Its ':' never appears in a row ID, so a group and a row never share a key.
func (row Row) GroupKey(source string) string { return source + "#group:" + row.Group }

var (
	rowIDRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	sourceRe = regexp.MustCompile(`^[A-Za-z0-9._/ -]{1,300}$`)
	labelRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{0,49}$`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	chatRe   = regexp.MustCompile(`^fb_[0-9a-f]{16}$`)
	stateRe  = regexp.MustCompile(`^[a-z][a-z-]{0,30}$`)
)

// Key names the row across lists.
func (row Row) Key(source string) string { return source + "#" + row.ID }

// Normalize fills ID from Row and checks the parts that reach an issue without passing the gate.
func (row *Row) Normalize(source string) error {
	if row.ID == "" && row.Row > 0 {
		row.ID = fmt.Sprintf("row-%d", row.Row)
	}
	switch {
	case !sourceRe.MatchString(source):
		return fmt.Errorf("source %q: letters, digits and ._/- only", source)
	case !rowIDRe.MatchString(row.ID):
		return fmt.Errorf("row id %q: letters, digits and ._- only", row.ID)
	case !repoRe.MatchString(row.Repo):
		return fmt.Errorf("row %s: repo %q is not owner/name", row.ID, row.Repo)
	case row.Chat != "" && !chatRe.MatchString(row.Chat):
		return fmt.Errorf("row %s: chat %q is not a chat ID", row.ID, row.Chat)
	case row.Group != "" && !rowIDRe.MatchString(row.Group):
		return fmt.Errorf("row %s: group %q: letters, digits and ._- only", row.ID, row.Group)
	case row.State != "" && !stateRe.MatchString(row.State):
		return fmt.Errorf("row %s: state %q: lower-case letters and - only", row.ID, row.State)
	case row.ExistingIssue < 0 || row.Related < 0:
		return fmt.Errorf("row %s: issue numbers cannot be negative", row.ID)
	}
	for _, l := range row.Labels {
		if !labelRe.MatchString(l) {
			return fmt.Errorf("row %s: label %q: lower-case letters, digits and :._- only", row.ID, l)
		}
	}
	return nil
}

// NeedsTitle says why a row that may open an issue cannot: it has no title.
func (row Row) NeedsTitle() error {
	if row.ExistingIssue == 0 && row.State != "released" && strings.TrimSpace(row.Title) == "" {
		return fmt.Errorf("row %s: a new issue needs a title", row.ID)
	}
	return nil
}

// RowMarker is the hidden line that ties an issue to its row. It holds a hash of the key, never the key: list and
// row names would reach a public issue without passing the gate.
func RowMarker(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("<!-- feedbackkit-row: %s -->", hex.EncodeToString(sum[:12]))
}

// RenderRow writes a row's issue from the fixed template, through the gate. key is the row's or its group's.
func RenderRow(row Row, key string, private bool, g Gate) Rendered {
	seen := "**First seen:** " + row.FirstSeen.UTC().Format("2006-01-02")
	if row.FirstSeen.IsZero() {
		seen = "**First seen:** unknown"
	}
	if row.Chat != "" {
		seen += ", in Feedback chat " + row.Chat
	}
	f := Fields{Title: row.Title, Symptom: row.Symptom, Expected: row.Expected, Area: row.Area, Platform: row.Platform}
	return render(f, private, row.Related, g, seen+".", RowMarker(key), "")
}

// RowOutcome is what one row did, or would do.
type RowOutcome struct {
	Key    string `json:"key"`
	Repo   string `json:"repo"`
	Issue  int    `json:"issue,omitempty"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action"`
	// Wrote says the row changed GitHub; it counts toward a run's limit.
	Wrote    bool      `json:"wrote,omitempty"`
	Plan     []string  `json:"plan"`
	Rendered *Rendered `json:"rendered,omitempty"`
}

// Row actions.
const (
	RowCreated  = "created"
	RowLabelled = "labelled"
	RowExisting = "existing"
	RowFound    = "found"
)

// OpenRow gives a row its issue: an existing one gets the labels it lacks; otherwise an issue that already carries
// the row's marker is reused, and only then is one opened (closed at once when the row says so). DryRun writes
// nothing.
// pending, when set, is when an earlier run set out to open this row's issue and may have: the repo's issues since
// then are read whole for the row's marker before a new one is opened.
func (tr Tracker) OpenRow(ctx context.Context, row Row, key string, pending time.Time, opt Options) (RowOutcome, error) {
	out := RowOutcome{Key: key, Repo: row.Repo}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	// A label is published as it is, on any repo: it passes the gate or the row stops.
	for _, l := range row.Labels {
		if len(tr.Gate.Check(l)) > 0 {
			return out, fmt.Errorf("label %q fails the privacy gate", l)
		}
	}
	if err := row.NeedsTitle(); err != nil {
		return out, err
	}
	labels := append(append([]string(nil), Labels...), row.Labels...)
	if row.ExistingIssue > 0 {
		issue, err := tr.GH.Get(row.Repo, row.ExistingIssue)
		if err != nil {
			return out, fmt.Errorf("read %s#%d: %w", row.Repo, row.ExistingIssue, err)
		}
		if issue.PullRequest {
			return out, fmt.Errorf("%s#%d is a pull request, not an issue", row.Repo, row.ExistingIssue)
		}
		out.Issue, out.URL, out.Action = issue.Number, issue.URL, RowExisting
		if missing := missingLabels(issue.Labels, labels); len(missing) > 0 {
			out.Action, out.Wrote = RowLabelled, true
			out.Plan = append(out.Plan, fmt.Sprintf("label %s#%d %s", row.Repo, issue.Number, strings.Join(missing, ",")))
			if !opt.DryRun {
				if err := tr.GH.AddLabels(row.Repo, issue.Number, missing); err != nil {
					return out, fmt.Errorf("label %s#%d: %w", row.Repo, issue.Number, err)
				}
			}
		}
		return out, nil
	}
	if n, err := tr.findRow(row.Repo, key, pending); err != nil {
		return out, err
	} else if n > 0 {
		out.Issue, out.URL, out.Action = n, IssueURL(row.Repo, n), RowFound
		out.Plan = append(out.Plan, fmt.Sprintf("%s#%d already carries this row", row.Repo, n))
		// A run that stopped after opening it may not have finished: close it if the row says so.
		if row.Closed {
			issue, err := tr.GH.Get(row.Repo, n)
			if err != nil {
				return out, fmt.Errorf("read %s#%d: %w", row.Repo, n, err)
			}
			if issue.State != "closed" {
				out.Plan = append(out.Plan, "close it: the bug is already fixed")
				out.Wrote = true
				if !opt.DryRun {
					if err := tr.GH.SetState(row.Repo, n, "closed", "completed"); err != nil {
						return out, fmt.Errorf("close %s#%d: %w", row.Repo, n, err)
					}
				}
			}
		}
		return out, nil
	}
	private, err := tr.GH.Private(row.Repo)
	if err != nil {
		private = false // unknown counts as public
	}
	rendered := RenderRow(row, key, private, tr.Gate)
	out.Rendered, out.Action, out.Wrote = &rendered, RowCreated, true
	out.Plan = append(out.Plan, fmt.Sprintf("open an issue on %s (private=%v, gated=%v)", row.Repo, private, rendered.Gated))
	if row.Closed {
		out.Plan = append(out.Plan, "close it at once: the bug is already fixed")
	}
	if opt.DryRun {
		return out, nil
	}
	issue, err := tr.GH.Create(row.Repo, rendered.Title, rendered.Body, labels)
	if err != nil {
		return out, fmt.Errorf("open issue: %w", err)
	}
	out.Issue, out.URL = issue.Number, issue.URL
	if out.URL == "" {
		out.URL = IssueURL(row.Repo, issue.Number)
	}
	if row.Closed {
		if err := tr.GH.SetState(row.Repo, issue.Number, "closed", "completed"); err != nil {
			return out, fmt.Errorf("close %s#%d: %w", row.Repo, issue.Number, err)
		}
	}
	return out, nil
}

// findRow looks for an issue that already carries the row's marker: one opened by a run that stopped before it
// could record it. Only a run that set out to open it can have, so with no pending time there is nothing to find.
func (tr Tracker) findRow(repo, key string, pending time.Time) (int, error) {
	if pending.IsZero() {
		return 0, nil
	}
	cands, err := tr.GH.CreatedSince(repo, pending.Add(-time.Minute))
	if err != nil {
		return 0, fmt.Errorf("list issues: %w", err)
	}
	marker := RowMarker(key)
	for _, c := range cands {
		if strings.Contains(c.Body, marker) {
			return c.Number, nil
		}
	}
	return 0, nil
}
