package issues

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// CandidateWindow is how far back a new bug is matched against earlier issues.
const CandidateWindow = 180 * 24 * time.Hour

// Tracker triages chats and keeps their issues: GitHub, a judge and the public-repo gate.
type Tracker struct {
	GH    GitHub
	Judge Judge
	Gate  Gate
	Now   func() time.Time
}

// Options change one triage.
type Options struct {
	// FirstSeen is when the chat began, given by hand (`issue open --first-seen`) for a chat whose record keeps no
	// time; zero leaves the report's own.
	FirstSeen time.Time
	// ForceBug skips the bug/request question: someone said it is a bug.
	ForceBug bool
	// Closed is for a chat that already finished (the backfill): a new issue is closed at once, and a closed match is
	// linked without reopening it.
	Closed bool
	// DryRun writes nothing to GitHub. Plan says what would happen.
	DryRun bool
	// KeepOpen, on an unlink, leaves the issue open: another chat still tracks it.
	KeepOpen bool
}

// Outcome is one triage: the decision to keep, the issue text when one was (or would be) opened, and the steps.
type Outcome struct {
	Triage   Triage
	Rendered *Rendered
	Plan     []string
}

// readRepo reads the repo, giving up when ctx ends first (the call itself stops at GHCallTimeout).
func readRepo(ctx context.Context, gh GitHub, repo string) (RepoInfo, error) {
	type answer struct {
		info RepoInfo
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		info, err := gh.Repo(repo)
		done <- answer{info, err}
	}()
	select {
	case a := <-done:
		return a.info, a.err
	case <-ctx.Done():
		return RepoInfo{}, ctx.Err()
	}
}

func (tr Tracker) now() time.Time {
	if tr.Now != nil {
		return tr.Now()
	}
	return time.Now().UTC()
}

// Triage decides what the chat is and, for a bug, opens, reopens or links its issue. A failure leaves the triage
// pending with the error, for a later try; prev carries the attempts and the first try's time.
func (tr Tracker) Triage(ctx context.Context, r Report, repo string, prev *Triage, opt Options) Outcome {
	now := tr.now()
	t := Triage{Status: StatusPending, Repo: repo, Attempts: 1, Since: now}
	if prev != nil {
		t.Attempts = prev.Attempts + 1
		t.Overrides = prev.Overrides
		if !prev.Since.IsZero() {
			t.Since = prev.Since
		}
		// A retry keeps what a person decided when the first try failed.
		if prev.Status != StatusDone {
			opt.ForceBug = opt.ForceBug || prev.Forced
			opt.Closed = opt.Closed || prev.Finished
		}
	}
	t.Forced, t.Finished = opt.ForceBug, opt.Closed
	out := Outcome{}
	if prev != nil && prev.Issue != 0 && prev.Action != "" {
		return tr.resume(*prev, t.Attempts, opt)
	}
	fail := func(err error) Outcome {
		t.Status = StatusPending
		t.Error = clip(err.Error(), 300)
		out.Triage = t
		return out
	}
	done := func() Outcome {
		t.Status = StatusDone
		t.Error = ""
		t.DecidedAt = now
		out.Triage = t
		return out
	}
	if !opt.ForceBug {
		// The workspace that holds the note owns the item: this chat is only its copy, so no issue and no judge.
		if note, ok := FYICopy(r.Text); ok {
			t.Kind, t.Confidence, t.Action = KindAlarm, 1, ActionSkipped
			t.Reason = "FYI copy; workspace note " + note + " owns it"
			t.SkipReason = t.Reason
			return done()
		}
		if kind, ok := Precheck(r.Text); ok {
			t.Kind, t.Confidence, t.Reason = kind, 1, "matched the "+kind+" rule"
			return done()
		}
	}
	// One read of the repo, within the triage's time: what its app is, so the message's words are read in that app's
	// sense, and whether it is private. A failed read leaves the judge the app's name alone and counts as public.
	var info RepoInfo
	var infoErr error = errors.New("the chat names no repo")
	if repo != "" && tr.GH != nil {
		info, infoErr = readRepo(ctx, tr.GH, repo)
	}
	if r.About == "" {
		r.About = info.Description
	}
	c, err := Classify(ctx, tr.Judge, r)
	if err != nil {
		return fail(err)
	}
	t.Kind, t.Confidence, t.Reason = c.Kind, c.Confidence, c.Reason
	if c.ScreenshotsDropped {
		t.Reason += " (screenshots dropped)"
	}
	if opt.ForceBug && t.Kind != KindBug {
		t.Kind, t.Reason = KindBug, "marked a bug by hand ("+c.Reason+")"
	}
	if t.Kind != KindBug {
		return done()
	}
	fields := c.Fields
	if fields.Title == "" {
		fields.Title = "Bug reported from the app"
	}
	t.Fields = &fields
	if repo == "" {
		return fail(errors.New("the chat names no repo"))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	private := infoErr == nil && info.Private // unknown counts as public
	cands, err := tr.GH.Candidates(repo, now.Add(-CandidateWindow))
	if err != nil {
		return fail(fmt.Errorf("list issues: %w", err))
	}
	// An issue the chat was unlinked from is never offered again.
	if prev != nil && len(prev.Overrides) > 0 {
		kept := cands[:0]
		for _, c := range cands {
			if !unlinkedFrom(prev.Overrides, c.Number) {
				kept = append(kept, c)
			}
		}
		cands = kept
	}
	m, err := FindMatch(ctx, tr.Judge, fields, cands)
	if err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	t.MatchConfidence, t.MatchReason = m.Confidence, m.Reason
	if m.Number != 0 && m.Confidence >= LinkAt {
		var cand Candidate
		for _, c := range cands {
			if c.Number == m.Number {
				cand = c
			}
		}
		if err := tr.link(&t, &out, r, repo, cand, opt); err != nil {
			return fail(err)
		}
		return done()
	}
	if m.Number != 0 && m.Confidence >= RelatedAt {
		t.Related = m.Number
	}
	if err := tr.open(&t, &out, r, repo, fields, private, opt); err != nil {
		return fail(err)
	}
	return done()
}

// resume finishes a triage whose issue was already opened, reopened or linked before a later step failed: it never
// asks the judge again or opens a second issue, and keeps the reopened issue's earlier state for an undo.
func (tr Tracker) resume(prev Triage, attempts int, opt Options) Outcome {
	t := prev
	t.Attempts = attempts
	out := Outcome{Plan: []string{fmt.Sprintf("resume %s (%s)", t.IssueRef(), t.Action)}}
	if t.Action == ActionOpened && t.Finished && !opt.DryRun {
		if err := tr.GH.SetState(t.Repo, t.Issue, "closed", "completed"); err != nil {
			t.Status, t.Error = StatusPending, clip("close the finished chat's issue: "+err.Error(), 300)
			out.Triage = t
			return out
		}
	}
	t.Status, t.Error = StatusDone, ""
	if t.DecidedAt.IsZero() {
		t.DecidedAt = tr.now()
	}
	out.Triage = t
	return out
}

// link joins the chat to an earlier issue: a closed one is reopened as a regression, unless the chat already finished.
// The triage names the issue only once the reopen succeeded; a label or comment that fails does not undo it.
func (tr Tracker) link(t *Triage, out *Outcome, r Report, repo string, c Candidate, opt Options) error {
	day := r.At.UTC().Format("2006-01-02")
	if c.State == "closed" && !opt.Closed {
		out.Plan = append(out.Plan, fmt.Sprintf("reopen %s#%d as a regression", repo, c.Number))
		if !opt.DryRun {
			if err := tr.GH.SetState(repo, c.Number, "open", "reopened"); err != nil {
				return fmt.Errorf("reopen: %w", err)
			}
		}
		t.Issue, t.URL = c.Number, IssueURL(repo, c.Number)
		t.Action, t.PriorState, t.PriorReason, t.CycleStart = ActionReopened, c.State, c.StateReason, tr.now()
		if !opt.DryRun {
			_ = tr.GH.AddLabels(repo, c.Number, []string{RegressionLabel})
			_ = tr.GH.Comment(repo, c.Number, fmt.Sprintf("Seen again in Feedback chat %s on %s. Reopened as a regression.", r.Chat, day))
		}
		return nil
	}
	t.Issue, t.URL, t.Action, t.Finished = c.Number, IssueURL(repo, c.Number), ActionLinked, opt.Closed
	// Fixes count from the issue's current open spell: its last reopen, else its creation. Unknown: from now.
	t.CycleStart = tr.now()
	if c.State == "open" && !opt.DryRun {
		if at, err := tr.GH.OpenedAt(repo, c.Number); err == nil && !at.IsZero() {
			t.CycleStart = at
		}
	}
	out.Plan = append(out.Plan, fmt.Sprintf("link to %s#%d (%s)", repo, c.Number, c.State))
	if !opt.DryRun {
		_ = tr.GH.Comment(repo, c.Number, fmt.Sprintf("Also seen in Feedback chat %s on %s.", r.Chat, day))
	}
	return nil
}

// open opens a new issue from the template; for a finished chat it closes it at once.
func (tr Tracker) open(t *Triage, out *Outcome, r Report, repo string, f Fields, private bool, opt Options) error {
	rendered := Render(r, f, private, t.Related, tr.Gate)
	out.Rendered = &rendered
	t.Gated, t.Action = rendered.Gated, ActionOpened
	t.GateFound = nil
	for _, why := range rendered.Why {
		if !slices.Contains(t.GateFound, why) {
			t.GateFound = append(t.GateFound, why)
		}
	}
	out.Plan = append(out.Plan, fmt.Sprintf("open an issue on %s (private=%v, gated=%v)", repo, private, rendered.Gated))
	if opt.Closed {
		out.Plan = append(out.Plan, "close it at once: the chat already finished")
	}
	if opt.DryRun {
		return nil
	}
	issue, err := tr.GH.Create(repo, rendered.Title, rendered.Body, Labels)
	if err != nil {
		return fmt.Errorf("open issue: %w", err)
	}
	t.Issue, t.URL, t.Finished, t.CycleStart = issue.Number, issue.URL, opt.Closed, tr.now()
	if t.URL == "" {
		t.URL = IssueURL(repo, issue.Number)
	}
	if opt.Closed {
		if err := tr.GH.SetState(repo, issue.Number, "closed", "completed"); err != nil {
			return fmt.Errorf("close the finished chat's issue: %w", err)
		}
	}
	return nil
}

// Unlink undoes a false match: the earlier issue goes back to how it was, and the chat gets an issue of its own.
func (tr Tracker) Unlink(ctx context.Context, r Report, t Triage, why string, opt Options) (Outcome, error) {
	if t.Issue == 0 || (t.Action != ActionReopened && t.Action != ActionLinked) {
		return Outcome{}, errors.New("this chat is not linked to an earlier issue")
	}
	if t.Fields == nil {
		return Outcome{}, errors.New("this chat's triage kept no issue fields")
	}
	repo, from := t.Repo, t.Issue
	out := Outcome{}
	out.Plan = append(out.Plan, fmt.Sprintf("unlink %s#%d", repo, from))
	if !opt.DryRun {
		if t.Action == ActionReopened && t.PriorState == "closed" && !opt.KeepOpen {
			reason := t.PriorReason
			if reason != "completed" && reason != "not_planned" {
				reason = "completed"
			}
			if err := tr.GH.SetState(repo, from, "closed", reason); err != nil {
				return Outcome{}, fmt.Errorf("close %s#%d again: %w", repo, from, err)
			}
			_ = tr.GH.RemoveLabel(repo, from, RegressionLabel)
		}
		_ = tr.GH.Comment(repo, from, fmt.Sprintf("Unlinked: Feedback chat %s was a false match.", r.Chat))
	}
	private, err := tr.GH.Private(repo)
	if err != nil {
		private = false
	}
	next := t
	next.Issue, next.URL, next.Action, next.PriorState, next.PriorReason, next.Related = 0, "", "", "", "", from
	// The new issue starts its own life: nothing of the old one's fix, release or audit carries over.
	// A chat that had already finished stays finished: its new issue is opened closed, and it is not written to.
	opt.Closed = opt.Closed || t.Finished
	next.ClosedTag, next.FixCommits, next.NoFixReason, next.Gated, next.GateFound, next.Finished = "", nil, "", false, nil, t.Finished
	next.MatchConfidence, next.MatchReason, next.DecidedAt, next.CycleStart, next.Notified = 0, "", tr.now(), time.Time{}, false
	next.Overrides = append(next.Overrides, Override{At: tr.now(), From: from, Why: why})
	if err := tr.open(&next, &out, r, repo, *t.Fields, private, opt); err != nil {
		// #from is already put back: keep the chat pending, a bug, never to join #from again, so a retry opens its issue.
		next.Status, next.Error, next.Forced, next.Attempts = StatusPending, clip(err.Error(), 300), true, 1
		if next.Issue == 0 {
			next.Action, next.URL = "", "" // nothing created: the retry opens it
		} // else created but not closed: the retry resumes and closes that one
		out.Triage = next
		return out, err
	}
	next.Overrides[len(next.Overrides)-1].To = next.Issue
	out.Triage = next
	return out, nil
}

// Detach gives up the chat's issue when a person moves the chat to issue to: an issue the chat opened is closed as
// not planned, one it reopened goes back to how it was, unless another chat still tracks it (KeepOpen).
func (tr Tracker) Detach(t Triage, chat string, to int, opt Options) ([]string, error) {
	repo, from := t.Repo, t.Issue
	plan := []string{fmt.Sprintf("move %s from %s#%d to #%d", chat, repo, from, to)}
	switch {
	case opt.KeepOpen:
		plan = append(plan, fmt.Sprintf("leave %s#%d open: another chat tracks it", repo, from))
	case t.Action == ActionOpened:
		plan = append(plan, fmt.Sprintf("close %s#%d as not planned: a duplicate of #%d", repo, from, to))
		if !opt.DryRun {
			if err := tr.GH.SetState(repo, from, "closed", "not_planned"); err != nil {
				return plan, fmt.Errorf("close %s#%d: %w", repo, from, err)
			}
		}
	case t.Action == ActionReopened && t.PriorState == "closed":
		reason := t.PriorReason
		if reason != "completed" && reason != "not_planned" {
			reason = "completed"
		}
		plan = append(plan, fmt.Sprintf("close %s#%d again, as it was", repo, from))
		if !opt.DryRun {
			if err := tr.GH.SetState(repo, from, "closed", reason); err != nil {
				return plan, fmt.Errorf("close %s#%d again: %w", repo, from, err)
			}
			_ = tr.GH.RemoveLabel(repo, from, RegressionLabel)
		}
	}
	if !opt.DryRun {
		_ = tr.GH.Comment(repo, from, fmt.Sprintf("Feedback chat %s moved to #%d.", chat, to))
	}
	return plan, nil
}

func unlinkedFrom(overrides []Override, number int) bool {
	for _, o := range overrides {
		if o.From == number {
			return true
		}
	}
	return false
}

// IssueURL is an issue's page.
func IssueURL(repo string, number int) string {
	return fmt.Sprintf("https://github.com/%s/issues/%d", repo, number)
}
