package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
	"github.com/jai/feedbackkit/rex-runner/internal/media"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// Issue tracking for bug chats (README "Issues for bug chats"): triage at claim, the gates on delegate, spawn and
// report, closing at the release tag, and the daily audit. Off unless config.json `issues.enabled` is true.

// Variables so tests can stand in for GitHub, the judge and the clock.
var (
	issueGitHub issues.GitHub = issues.GH{Do: issues.GHDo}
	issueJudge                = func(cfg config.Config, s config.IssueSettings) issues.Judge {
		return judgeFor(cfg, s)
	}
	issueNow = func() time.Time { return time.Now().UTC() }
)

const (
	// triageTimeout bounds one triage: one repo read, the judge up to three times (with the screenshots, once more
	// with the words alone when a judge refused them, and the match), and a few GitHub calls.
	triageTimeout = 90 * time.Second
	// maxTriageAttempts stops the serve loop retrying a chat; the audit lists it.
	maxTriageAttempts = 12
	// issueWatchDays is how long after triage a bug's issue is watched for its release.
	issueWatchDays = 90
)

// judgeFor is the configured judges in order (config.json `issues.judge_order`, default codex then claude). Codex runs
// on the default local sign-in; Claude on `issues.config_dir`, else the builder account's config dir.
func judgeFor(cfg config.Config, s config.IssueSettings) issues.FallbackJudge {
	var f issues.FallbackJudge
	for _, name := range s.JudgeOrder {
		switch name {
		case "codex":
			f = append(f, issues.NamedJudge{Name: name, Judge: issues.CodexJudge{Bin: s.Command, Model: s.Model}})
		case "claude":
			dir := s.ConfigDir
			if dir == "" {
				dir = config.LoadRuntimeBuilderConfigDir(cfg.StateDir, cfg.BuilderConfigDir)
			}
			f = append(f, issues.NamedJudge{Name: name, Judge: issues.ClaudeJudge{Bin: s.ClaudeCommand, Model: s.ClaudeModel, ConfigDir: dir}})
		}
	}
	return f
}

func issuesOn(cfg config.Config) bool {
	return config.LoadIssueSettings(cfg.StateDir).Enabled
}

func issueTracker(cfg config.Config) (issues.Tracker, error) {
	s := config.LoadIssueSettings(cfg.StateDir)
	gate, err := issues.NewGate(s.DenyPatterns, s.DenyNames)
	if err != nil {
		return issues.Tracker{}, err
	}
	return issues.Tracker{GH: issueGitHub, Judge: issueJudge(cfg, s), Gate: gate, Now: issueNow}, nil
}

// chatIDOf is the chat a builder or brief names: `fb_x_model` is fb_x.
func chatIDOf(raw string) string {
	if id := baseFeedbackChatID(raw); id != "" {
		return id
	}
	return strings.TrimSpace(raw)
}

// reportOf is the chat as triage reads it: its title and the sender's first message.
func reportOf(rec state.ChatRecord) issues.Report {
	r := rawReportOf(rec)
	// A first-seen time given by hand (`issue open --first-seen`) dates every report of the chat, an undo's too.
	if rec.Triage != nil {
		r.At = firstSeenAt(rec, r.At, rec.Triage.ReportAt)
	}
	return r
}

// rawReportOf is the chat's report from its record alone, before any time given by hand.
func rawReportOf(rec state.ChatRecord) issues.Report {
	r := issues.Report{Chat: rec.ChatID, Title: rec.Title, App: rec.App, At: issueNow()}
	if len(rec.UserMessages) > 0 {
		r.Text = rec.UserMessages[0].Text
		if at, err := time.Parse(time.RFC3339, rec.UserMessages[0].At); err == nil {
			r.At = at
		}
	}
	return r
}

// firstSeenAt is the report's time with a hand-given first-seen applied: it wins when the record keeps no message
// time, or when it is earlier.
func firstSeenAt(rec state.ChatRecord, at, given time.Time) time.Time {
	if !given.IsZero() && (len(rec.UserMessages) == 0 || at.After(given)) {
		return given
	}
	return at
}

var errNoChat = errors.New("no chat record")

// triageChat triages one chat and keeps the decision in its record (not on a dry run). One triage runs per chat at a
// time; a chat already decided is left alone unless opt forces a bug.
func triageChat(ctx context.Context, cfg config.Config, chatID, build, text string, opt issues.Options) (issues.Outcome, error) {
	chatID = chatIDOf(chatID)
	var out issues.Outcome
	err := state.WithChatLock(cfg.StateDir, chatID+".triage", func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			if os.IsNotExist(err) {
				return errNoChat
			}
			return err
		}
		if t := rec.Triage; t != nil && t.Status == issues.StatusDone {
			if !opt.ForceBug {
				out.Triage = *t
				return nil
			}
			if t.Issue != 0 {
				return fmt.Errorf("chat %s is already tracked as %s", chatID, t.IssueRef())
			}
		}
		r := rawReportOf(rec) // a time given by hand is applied once, below
		r.Build = build
		if strings.TrimSpace(text) == "" && rec.Triage != nil {
			text = rec.Triage.ReportText // given by hand on an earlier try
		}
		if strings.TrimSpace(text) != "" {
			r.Text = text
		}
		if opt.FirstSeen.IsZero() && rec.Triage != nil {
			opt.FirstSeen = rec.Triage.ReportAt // given by hand on an earlier try
		}
		r.At = firstSeenAt(rec, r.At, opt.FirstSeen)
		if len(rec.UserMessages) > 0 {
			// The first message's screenshots, which the judge looks at with its words.
			r.Images = media.Images(media.Folder(cfg.RunsDir, chatID), rec.UserMessages[0].ID)
		}
		if strings.TrimSpace(r.Text) == "" {
			r.Text = r.Title // a screenshot or video sent with no words: its title is all there is
		}
		tr, err := issueTracker(cfg)
		if strings.TrimSpace(r.Text) == "" {
			err = fmt.Errorf("the chat has no words to read: `issue open --chat %s --text \"...\"` or `issue skip`", chatID)
		}
		if err != nil {
			prev := rec.Triage
			out.Triage = issues.Triage{Status: issues.StatusPending, Repo: rec.Repo, Error: err.Error(), Since: issueNow(), Attempts: 1}
			if prev != nil {
				out.Triage.Since, out.Triage.Attempts = prev.Since, prev.Attempts+1
			}
		} else {
			tctx, cancel := context.WithTimeout(ctx, triageTimeout)
			out = tr.Triage(tctx, r, rec.Repo, rec.Triage, opt)
			cancel()
		}
		// Once an issue is out, its words and date are what it says: a later --text or --first-seen does not change
		// the record behind it.
		if rec.Triage == nil || rec.Triage.Issue == 0 {
			if strings.TrimSpace(text) != "" {
				out.Triage.ReportText = text
			}
			if !opt.FirstSeen.IsZero() {
				out.Triage.ReportAt = opt.FirstSeen
			}
		}
		if opt.DryRun {
			return nil
		}
		return saveTriage(cfg, chatID, out.Triage)
	})
	return out, err
}

func saveTriage(cfg config.Config, chatID string, t issues.Triage) error {
	return state.WithChatLock(cfg.StateDir, chatID, func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			return err
		}
		rec.Triage = &t
		return state.SaveChat(cfg.StateDir, rec)
	})
}

// triageReply is what the chat is told about its issue; nothing for a chat that has none.
func triageReply(t issues.Triage) string {
	if t.Finished {
		return "" // a chat that already ended is not written to: a post would make it writable again
	}
	switch t.Action {
	case issues.ActionOpened:
		return fmt.Sprintf("I'm tracking this bug as %s: %s", t.IssueRef(), t.URL)
	case issues.ActionReopened:
		return fmt.Sprintf("This looks like a bug that was fixed before, %s, so I reopened it as a regression: %s\nNot the same bug? Reply \"not #%d\".", t.IssueRef(), t.URL, t.Issue)
	case issues.ActionLinked:
		return fmt.Sprintf("This matches a bug already tracked as %s: %s\nNot the same bug? Reply \"not #%d\".", t.IssueRef(), t.URL, t.Issue)
	}
	return ""
}

// triageNote is the coordinator's line about the chat's triage, added to its inbox event.
func triageNote(chatID string, t issues.Triage) string {
	switch {
	case t.Status != issues.StatusDone:
		return fmt.Sprintf(" | Issue triage pending (%s): delegate and spawn wait until `feedbackkit-runner issue triage --chat %s` succeeds, or `issue open` / `issue skip --reason` decides it.", t.Error, chatID)
	case t.Kind == issues.KindBug && t.Issue != 0:
		return fmt.Sprintf(" | Bug %s as %s. Fix commits must say `Refs %s` and change a test; `report --status done` checks this.", t.Action, t.IssueRef(), t.IssueRef())
	case t.SkipReason != "":
		return fmt.Sprintf(" | Triage: %s, skipped (%s), no issue (wrong? `feedbackkit-runner issue open --chat %s`).", t.Kind, t.SkipReason, chatID)
	default:
		return fmt.Sprintf(" | Triage: %s, no issue (wrong? `feedbackkit-runner issue open --chat %s`).", t.Kind, chatID)
	}
}

// postChatNote adds one agent message to the chat and posts the agent side, leaving its live state as it was.
func postChatNote(ctx context.Context, cfg config.Config, wc *worker.Client, chatID, text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if wc == nil {
		if cfg.WorkerURL == "" || cfg.RunnerToken == "" {
			return errors.New("FEEDBACKKIT_URL and FEEDBACKKIT_RUNNER_TOKEN are required to post in the chat")
		}
		wc = worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	}
	return state.WithChatLock(cfg.StateDir, chatID, func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		rec.Messages = append(rec.Messages, state.ChatReply{ID: fmt.Sprintf("issue-%d", now.UnixNano()), Text: text, At: now.Format(time.RFC3339)})
		msgs := make([]worker.AgentMessage, 0, len(rec.Messages))
		for _, m := range rec.Messages {
			msgs = append(msgs, worker.AgentMessage{ID: m.ID, Text: m.Text, At: m.At})
		}
		var activity *string
		if rec.Activity != "" {
			a := rec.Activity
			activity = &a
		}
		if err := wc.PostAgent(ctx, worker.AgentSidePayload{
			App: rec.App, Login: rec.Login, Chat: rec.ChatID, Messages: msgs,
			IsWorking: rec.Working, Activity: activity, Shipped: rec.Shipped, Asks: rec.Asks,
		}); err != nil {
			return err
		}
		return state.SaveChat(cfg.StateDir, rec)
	})
}

// notifyTriage tells the chat of its issue once, and marks it told; a failure is tried again by the serve loop.
func notifyTriage(ctx context.Context, cfg config.Config, wc *worker.Client, chatID string, t issues.Triage, text string) {
	if t.Issue == 0 || t.Notified || text == "" {
		return
	}
	if err := postChatNote(ctx, cfg, wc, chatID, text); err != nil {
		log.Printf("issues: tell %s of %s: %v", chatID, t.IssueRef(), err)
		return
	}
	if err := updateTriage(cfg, chatID, t.Issue, func(cur *issues.Triage) { cur.Notified = true }); err != nil {
		log.Printf("issues: mark %s told: %v", chatID, err)
	}
}

// triageAtClaim triages a new chat as it is claimed and tells the chat; it returns the coordinator's line.
func triageAtClaim(ctx context.Context, cfg config.Config, wc *worker.Client, claimed *worker.ClaimResponse) string {
	out, err := triageChat(ctx, cfg, claimed.Chat, claimed.Build, "", issues.Options{})
	if err != nil {
		log.Printf("triage %s: %v", claimed.Chat, err)
		return fmt.Sprintf(" | Issue triage failed (%v): run `feedbackkit-runner issue triage --chat %s`.", err, claimed.Chat)
	}
	notifyTriage(ctx, cfg, wc, claimed.Chat, out.Triage, triageReply(out.Triage))
	return triageNote(claimed.Chat, out.Triage)
}

var notIssueRe = regexp.MustCompile(`(?i)^\s*not\s+#(\d+)\s*[.!]?\s*$`)

// notIssue reads the sender's "not #N", the undo of a false match.
func notIssue(text string) (int, bool) {
	m := notIssueRe.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	var n int
	_, err := fmt.Sscan(m[1], &n)
	return n, err == nil && n > 0
}

// unlinkChat undoes a false match: the earlier issue goes back to how it was and the chat gets its own issue.
func unlinkChat(ctx context.Context, cfg config.Config, chatID string, number int, why string, opt issues.Options) (issues.Outcome, error) {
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
		t := rec.Triage
		if t == nil || t.Issue == 0 {
			return fmt.Errorf("chat %s is linked to no issue", chatID)
		}
		if number != 0 && t.Issue != number {
			return fmt.Errorf("chat %s is linked to %s, not #%d", chatID, t.IssueRef(), number)
		}
		tr, err := issueTracker(cfg)
		if err != nil {
			return err
		}
		opt.KeepOpen = sharedIssue(cfg, chatID, t.Repo, t.Issue)
		if opt.KeepOpen && !opt.DryRun && t.Action == issues.ActionReopened && t.PriorState != "" {
			handOff = *t
		}
		out, err = tr.Unlink(ctx, reportOf(rec), *t, why, opt)
		if opt.DryRun {
			return err
		}
		if out.Triage.Status != "" {
			// Saved also when the new issue failed: the old one is already put back, and the retry opens the new one.
			if saveErr := saveTriage(cfg, chatID, out.Triage); saveErr != nil && err == nil {
				err = saveErr
			}
		}
		return err
	})
	return out, err
}

// handOffReopen gives the reopen this chat made, and the issue's state before it, to the other chats still on the
// issue, so the last of them to unlink can put the issue back.
func handOffReopen(cfg config.Config, chatID string, from issues.Triage) {
	recs, err := state.ListChats(cfg.StateDir)
	if err != nil {
		return
	}
	for _, rec := range recs {
		o := rec.Triage
		if rec.ChatID == chatID || o == nil || o.Repo != from.Repo || o.Issue != from.Issue || o.PriorState != "" {
			continue
		}
		if err := updateTriage(cfg, rec.ChatID, from.Issue, func(cur *issues.Triage) {
			cur.Action, cur.PriorState, cur.PriorReason = issues.ActionReopened, from.PriorState, from.PriorReason
		}); err != nil {
			log.Printf("issues: hand %s's reopen to %s: %v", from.IssueRef(), rec.ChatID, err)
		}
	}
}

// sharedIssue says whether another chat still tracks repo#number, so an unlink must leave it open.
func sharedIssue(cfg config.Config, chatID, repo string, number int) bool {
	recs, err := state.ListChats(cfg.StateDir)
	if err != nil {
		return true // unknown: keep it open
	}
	for _, rec := range recs {
		o := rec.Triage
		if rec.ChatID != chatID && o != nil && o.Repo == repo && o.Issue == number && o.Status == issues.StatusDone && o.ClosedTag == "" && !o.Finished {
			return true
		}
	}
	return false
}

// unlinkAtReply handles the sender's "not #N"; it returns the coordinator's line.
func unlinkAtReply(ctx context.Context, cfg config.Config, wc *worker.Client, chatID string, number int) string {
	out, err := unlinkChat(ctx, cfg, chatID, number, fmt.Sprintf("the sender replied \"not #%d\"", number), issues.Options{})
	if err != nil {
		return fmt.Sprintf(" | \"not #%d\" was not applied (%v); `feedbackkit-runner issue unlink --chat %s` does it by hand.", number, err, chatID)
	}
	notifyTriage(ctx, cfg, wc, chatID, out.Triage, fmt.Sprintf("Unlinked from #%d. I'm tracking this bug on its own as %s: %s", number, out.Triage.IssueRef(), out.Triage.URL))
	return fmt.Sprintf(" | The sender said this is not #%d: unlinked, now tracked as %s.", number, out.Triage.IssueRef())
}

// requireTriaged is the gate on delegate and spawn: a chat whose triage is not decided may not start work. A chat
// with no record, or one from before issue tracking (no triage at all), passes.
func requireTriaged(cfg config.Config, chatID string) error {
	if !issuesOn(cfg) {
		return nil
	}
	id := chatIDOf(chatID)
	rec, err := state.LoadChat(cfg.StateDir, id)
	if err != nil || rec.Triage == nil || rec.Triage.Status == issues.StatusDone {
		return nil
	}
	return fmt.Errorf("chat %s is not triaged yet (%s). Run `feedbackkit-runner issue triage --chat %s`, or decide it: `issue open --chat %s` for a bug, `issue skip --chat %s --reason \"...\"` for anything else", id, rec.Triage.Error, id, id, id)
}

// issueBriefLine tells a delegated or spawned agent which issue its fix belongs to.
func issueBriefLine(cfg config.Config, chatID string) string {
	if !issuesOn(cfg) {
		return ""
	}
	rec, err := state.LoadChat(cfg.StateDir, chatIDOf(chatID))
	if err != nil || rec.Triage == nil || rec.Triage.Kind != issues.KindBug || rec.Triage.Issue == 0 {
		return ""
	}
	ref := rec.Triage.IssueRef()
	return fmt.Sprintf("\n\nThis bug is tracked as %s (%s). Every fix commit says `Refs %s` (never Fixes or Closes: the issue closes when the fix is in a release), and the fix adds or changes a test, named after the issue where you can. `feedbackkit-runner report --status done` refuses the chat otherwise.", ref, rec.Triage.URL, ref)
}

var shippedCommitURL = regexp.MustCompile(`github\.com/([\w.-]+/[\w.-]+)/commit/([0-9a-f]{40})`)

// fixCommits are the commits that reference the chat's issue and touch a test, and those that only reference it.
// landed holds both kinds, read whole, for the release-clock check.
// unreadCommit is a commit that may fix the chat's issue and that GitHub did not serve.
type unreadCommit struct {
	ref issues.CommitRef
	err error
}

func fixCommits(rec state.ChatRecord) (withTest, withoutTest []string, landed []issues.CommitInfo, unread []unreadCommit, err error) {
	cur := *rec.Triage
	t := &cur
	// The issue may have been closed and reopened since this chat joined it: fixes count from its last reopen.
	reopened := false
	if opened, err := issueGitHub.OpenedAt(t.Repo, t.Issue); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("read when %s was last opened: %w", t.IssueRef(), err)
	} else if opened.After(t.CycleStart) {
		t.CycleStart, reopened = opened, true
	}
	refs, branchErr, err := issueRefs(*t)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("read %s's references: %w", t.IssueRef(), err)
	}
	// An unreadable branch only matters when nothing else proves the fix.
	defer func() {
		if err == nil && len(withTest) == 0 && branchErr != nil {
			err = fmt.Errorf("read %s's references: %w", t.IssueRef(), branchErr)
		}
	}()
	seen := map[string]bool{}
	for _, r := range refs {
		seen[r.Repo+"@"+r.SHA] = true
	}
	// A chat whose issue was opened already fixed (the backfill: `issue open --closed`) shipped its fix before the
	// issue existed, so no commit of that fix can name it. Its own shipped commits count from when the chat began,
	// until the issue reopens: a regression needs a fix of its own. Only an issue this chat's triage opened qualifies:
	// an existing issue it joined has a history of its own, and its fixes must name it.
	own := map[string]bool{}
	alreadyFixed := t.Finished && t.Action == issues.ActionOpened && !t.ReportAt.IsZero() && !reopened
	if len(rec.Shipped) > 0 {
		var s shipped
		if json.Unmarshal(rec.Shipped, &s) == nil {
			for _, c := range s.Commits {
				if m := shippedCommitURL.FindStringSubmatch(c.URL); m != nil {
					own[m[1]+"@"+m[2]] = true
					if !seen[m[1]+"@"+m[2]] {
						seen[m[1]+"@"+m[2]] = true
						refs = append(refs, issues.CommitRef{Repo: m[1], SHA: m[2]})
					}
				}
			}
		}
	}
	for _, r := range refs {
		info, err := issueGitHub.Commit(r.Repo, r.SHA)
		if err != nil {
			// The test check does without it; the release-clock check refuses while it cannot read it.
			unread = append(unread, unreadCommit{ref: r, err: err})
			continue
		}
		names := issues.References(info.Message, r.Repo, t.Repo, t.Issue) && t.InCycle(info.Date)
		shippedSinceBegan := false
		if alreadyFixed && own[r.Repo+"@"+r.SHA] {
			at, err := time.Parse(time.RFC3339, info.Date)
			shippedSinceBegan = err == nil && !at.Before(t.ReportAt)
		}
		if !names && !shippedSinceBegan {
			continue
		}
		landed = append(landed, info)
		ref := r.Repo + "@" + shortSHA(r.SHA)
		if issues.TouchesTest(info.Files) {
			withTest = append(withTest, ref)
		} else {
			withoutTest = append(withoutTest, ref)
		}
	}
	return withTest, withoutTest, landed, unread, nil
}

// GitHub does not always record a reference: commits pushed to a repo's main can leave no `referenced` event on the
// issue they name, so the timeline alone misses fixes. The default branch's own history fills the gap.

// releaseWatched says whether the release sweep looks at t: a bug with an issue not yet closed at a release, not
// finished before it was tracked, decided within the watch window.
func releaseWatched(t *issues.Triage) bool {
	return t != nil && t.Kind == issues.KindBug && t.Issue != 0 && t.ClosedTag == "" && !t.Finished && issueNow().Sub(t.DecidedAt) <= issueWatchDays*24*time.Hour
}

// coversSince says whether a cut-off list, newest first, still reaches back past since: its oldest commit is strictly
// earlier, so no commit left out (all older than the oldest kept, or as old) can fall in the issue's cycle.
func coversSince(list []issues.CommitInfo, since time.Time) bool {
	if len(list) == 0 {
		return false
	}
	at, err := time.Parse(time.RFC3339, list[len(list)-1].Date)
	return err == nil && at.Before(since)
}

// branchSince is when t's issue cycle began, for reading the default branch from.
// Like Triage.InCycle, it falls back to when the triage was decided.
func branchSince(t issues.Triage) time.Time {
	switch {
	case !t.CycleStart.IsZero():
		return t.CycleStart
	case !t.DecidedAt.IsZero():
		return t.DecidedAt
	}
	return issueNow().Add(-issueWatchDays * 24 * time.Hour)
}

// withBranchRefs adds to refs each commit on the issue repo's default branch, since t's cycle began, whose message
// names t's issue. Callers still check each commit's message, date and files.
func withBranchRefs(t issues.Triage, refs []issues.CommitRef, onBranch []issues.CommitInfo) []issues.CommitRef {
	since := branchSince(t)
	seen := map[string]bool{}
	for _, r := range refs {
		seen[r.Repo+"@"+r.SHA] = true
	}
	for _, c := range onBranch {
		at, err := time.Parse(time.RFC3339, c.Date)
		if err != nil || at.Before(since) || seen[c.Repo+"@"+c.SHA] || !issues.References(c.Message, c.Repo, t.Repo, t.Issue) {
			continue
		}
		seen[c.Repo+"@"+c.SHA] = true
		refs = append(refs, issues.CommitRef{Repo: c.Repo, SHA: c.SHA})
	}
	return refs
}

// issueRefs are the commits that may fix t's issue: the timeline's, and the default branch's that name it. A branch
// that cannot be read is returned as branchErr beside what the timeline gave, so a caller can still use that.
func issueRefs(t issues.Triage) (refs []issues.CommitRef, branchErr error, err error) {
	refs, err = issueGitHub.Referencing(t.Repo, t.Issue)
	if err != nil {
		return nil, nil, err
	}
	onBranch, berr := issueGitHub.BranchCommits(t.Repo, branchSince(t))
	if berr != nil {
		// A truncated list still proves what it holds.
		return withBranchRefs(t, refs, onBranch), fmt.Errorf("list %s's default branch: %w", t.Repo, berr), nil
	}
	return withBranchRefs(t, refs, onBranch), nil, nil
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// requireFix is the gate on `report --status done`: a bug chat needs a commit that says `Refs owner/repo#N` and
// changes a test, or a stated reason why there is no fix.
func requireFix(cfg config.Config, chatID, noFixReason string) error {
	if !issuesOn(cfg) {
		return nil
	}
	id := chatIDOf(chatID)
	rec, err := state.LoadChat(cfg.StateDir, id)
	if err != nil || rec.Triage == nil {
		return nil
	}
	t := rec.Triage
	if t.Status != issues.StatusDone {
		return requireTriaged(cfg, id)
	}
	if t.Kind != issues.KindBug {
		return nil
	}
	if reason := strings.TrimSpace(noFixReason); reason != "" {
		return updateTriage(cfg, id, t.Issue, func(cur *issues.Triage) { cur.NoFixReason = reason })
	}
	if t.Issue == 0 {
		return fmt.Errorf("chat %s is a bug with no issue: run `feedbackkit-runner issue open --chat %s` first, or pass --no-fix-reason \"...\"", id, id)
	}
	withTest, withoutTest, landed, unread, err := fixCommits(rec)
	if err != nil {
		return fmt.Errorf("%v; try again, or pass --no-fix-reason \"...\"", err)
	}
	if len(withTest) == 0 {
		msg := fmt.Sprintf("chat %s is tracked as %s, and no commit that says `Refs %s` changes a test file", id, t.IssueRef(), t.IssueRef())
		if len(withoutTest) > 0 {
			msg += " (these reference it with no test: " + strings.Join(withoutTest, ", ") + ")"
		}
		return errors.New(msg + ". Add a test in a commit that says `Refs " + t.IssueRef() + "`, or pass --no-fix-reason \"...\" when nothing was fixed")
	}
	if err := requireReleasable(id, t.IssueRef(), landed, unread); err != nil {
		return err
	}
	return updateTriage(cfg, id, t.Issue, func(cur *issues.Triage) { cur.FixCommits, cur.NoFixReason = withTest, "" })
}

// updateTriage changes the chat's saved triage under its triage lock, and only while it still names issue: an
// unlink that ran meanwhile wins.
func updateTriage(cfg config.Config, chatID string, issue int, change func(*issues.Triage)) error {
	return state.WithChatLock(cfg.StateDir, chatID+".triage", func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			return err
		}
		if rec.Triage == nil || rec.Triage.Issue != issue {
			return fmt.Errorf("chat %s changed issue meanwhile; run the command again", chatID)
		}
		change(rec.Triage)
		return saveTriage(cfg, chatID, *rec.Triage)
	})
}

// closeReleasedIssues closes each tracked bug's issue once a commit that references it is in a release, no commit
// on the default branch that references it waits for one, and no run of its chat is active (liveRunOf). The comment
// names the release tag.
func closeReleasedIssues(ctx context.Context, cfg config.Config) (int, error) {
	recs, err := state.ListChats(cfg.StateDir)
	if err != nil {
		return 0, err
	}
	releases := map[string][]ghRelease{}
	branches := map[string]string{}
	// delivered says whether a tag holds a commit's change: it contains the commit and no revert of it that stands.
	delivered := map[string]bool{}
	histories := map[string][]loggedCommit{}
	files := map[string][]string{}
	closed := 0
	// Each repo's default branch is read once a sweep, from the earliest cycle any of its issues needs.
	// Each issue's cycle is settled first: it may have been closed and reopened since its chat joined it, and fixes
	// count from its last reopen.
	branchFrom := map[string]time.Time{}
	cycles := map[string]time.Time{}
	for _, rec := range recs {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		t := rec.Triage
		if !releaseWatched(t) {
			continue
		}
		opened, err := issueGitHub.OpenedAt(t.Repo, t.Issue)
		if err != nil {
			continue
		}
		c := *t
		if opened.After(c.CycleStart) {
			c.CycleStart = opened
		}
		cycles[rec.ChatID] = c.CycleStart
		if from, ok := branchFrom[t.Repo]; !ok || branchSince(c).Before(from) {
			branchFrom[t.Repo] = branchSince(c)
		}
	}
	branchLog := map[string][]issues.CommitInfo{}
	branchErr := map[string]error{} // a repo is here once read: nil when its list is whole
	for _, rec := range recs {
		if ctx.Err() != nil {
			return closed, ctx.Err()
		}
		t := rec.Triage
		cycle, ok := cycles[rec.ChatID]
		if !releaseWatched(t) || !ok {
			continue
		}
		t.CycleStart = cycle
		refs, err := issueGitHub.Referencing(t.Repo, t.Issue)
		if err != nil {
			log.Printf("issues: references of %s: %v", t.IssueRef(), err)
			continue
		}
		if _, read := branchErr[t.Repo]; !read {
			list, err := issueGitHub.BranchCommits(t.Repo, branchFrom[t.Repo])
			branchLog[t.Repo], branchErr[t.Repo] = list, err
		}
		// A close needs the whole evidence: a cut-off list serves only an issue whose cycle it still reaches.
		if err := branchErr[t.Repo]; err != nil && !(errors.Is(err, issues.ErrBranchTruncated) && coversSince(branchLog[t.Repo], branchSince(*t))) {
			log.Printf("issues: default branch of %s for %s: %v", t.Repo, t.IssueRef(), err)
			continue
		}
		refs = withBranchRefs(*t, refs, branchLog[t.Repo])
		var latest *ghRelease
		waiting := false
		var fixes []issues.CommitRef
		infos := map[string]issues.CommitInfo{}
		for _, r := range refs {
			info, err := issueGitHub.Commit(r.Repo, r.SHA)
			if err != nil {
				waiting = true // evidence we cannot read holds the close back
				break
			}
			if !issues.References(info.Message, r.Repo, t.Repo, t.Issue) || !t.InCycle(info.Date) {
				continue
			}
			fixes = append(fixes, r)
			infos[r.Repo+"@"+r.SHA] = info
		}
		if waiting {
			continue
		}
		messages := map[string]map[string]string{} // repo → full SHA → message, of this issue's fixes
		for _, r := range fixes {
			if messages[r.Repo] == nil {
				messages[r.Repo] = map[string]string{}
			}
			messages[r.Repo][strings.ToLower(r.SHA)] = infos[r.Repo+"@"+r.SHA].Message
		}
		branchRevs := branchHistory(branchLog[t.Repo])
		for _, r := range fixes {
			info := infos[r.Repo+"@"+r.SHA]
			// A revert of another of the issue's fixes takes that fix out; it delivers nothing.
			if undoesAFix(info.Message, messages[r.Repo]) {
				continue
			}
			// A fix the default branch has reverted is no fix until a commit puts it back.
			if r.Repo == t.Repo && !inEffect(r.SHA, branchRevs) {
				continue
			}
			rels, ok := releases[r.Repo]
			if !ok {
				var relErr error
				rels, relErr = fetchRepoReleases(r.Repo)
				if relErr != nil {
					waiting = true
					break
				}
				releases[r.Repo] = rels
			}
			title, _, _ := strings.Cut(info.Message, "\n")
			at := info.Date
			rel, reverted, err := firstDeliveredRelease(r.Repo, rels, worker.UnreleasedCommit{SHA: r.SHA, Title: title, At: &at}, delivered, files, histories)
			if err != nil {
				log.Printf("issues: release history of %s@%s for %s: %v", r.Repo, shortSHA(r.SHA), t.IssueRef(), err)
				waiting = true // a release history we cannot read may hold a revert
				break
			}
			if rel != nil {
				if latest == nil || rel.PublishedAt > latest.PublishedAt {
					latest = rel
				}
				continue
			}
			// Released only with its revert: no fix until a later release delivers it, and nothing to wait on.
			if reverted {
				continue
			}
			branch, ok := branches[r.Repo]
			if !ok {
				branch, _ = issueGitHub.DefaultBranch(r.Repo)
				branches[r.Repo] = branch
			}
			// A commit on the default branch still waits for a release; one we cannot place holds the close too.
			if on, err := onBranch(r.Repo, r.SHA, branch); err != nil || on {
				waiting = true
			}
		}
		if latest == nil || waiting {
			continue
		}
		if done, err := closeAtRelease(cfg, rec.ChatID, *t, t.CycleStart, latest); err != nil {
			log.Printf("issues: close %s at %s: %v", t.IssueRef(), latest.TagName, err)
		} else if done {
			closed++
		}
	}
	return closed, nil
}

// onBranch says whether sha is on branch; an error when that cannot be known.
func onBranch(repo, sha, branch string) (bool, error) {
	if branch == "" {
		return false, fmt.Errorf("%s: default branch unknown", repo)
	}
	raw, err := ghAPI(repo, "repos/"+repo+"/compare/"+sha+"..."+branch)
	if err != nil {
		return false, err
	}
	var cmp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &cmp); err != nil || cmp.Status == "" {
		return false, fmt.Errorf("compare %s...%s: no status", shortSHA(sha), branch)
	}
	return cmp.Status == "ahead" || cmp.Status == "identical", nil
}

// closeAtRelease closes the issue with the tag, under the chat's triage lock and only if the chat still names that
// issue: an unlink that ran meanwhile wins.
func closeAtRelease(cfg config.Config, chatID string, seen issues.Triage, cycle time.Time, rel *ghRelease) (bool, error) {
	done := false
	err := state.WithChatLock(cfg.StateDir, chatID+".triage", func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			return err
		}
		t := rec.Triage
		if t == nil || t.Repo != seen.Repo || t.Issue != seen.Issue || t.ClosedTag != "" {
			return nil
		}
		// A fix can ship in steps (an app change, then a library release and a dependency bump): a release that holds
		// every fix so far closes nothing while a run of the chat still has the work.
		if run, live, err := liveRunOf(cfg.RunsDir, chatID); err != nil || live {
			if live {
				log.Printf("issues: %s is in %s, held: run %s is %s", t.IssueRef(), rel.TagName, run.ChatID, run.Status)
			}
			return err
		}
		// Reopened while the scan read its evidence: that evidence is for an earlier open spell.
		if opened, err := issueGitHub.OpenedAt(t.Repo, t.Issue); err != nil || opened.After(cycle) {
			return err
		}
		issue, err := issueGitHub.Get(t.Repo, t.Issue)
		if err != nil {
			return err
		}
		if err := issueGitHub.Comment(t.Repo, t.Issue, fmt.Sprintf("Fixed in %s: %s", rel.TagName, rel.HTMLURL)); err != nil {
			return err
		}
		if issue.State == "open" {
			if err := issueGitHub.SetState(t.Repo, t.Issue, "closed", "completed"); err != nil {
				return err
			}
		}
		t.ClosedTag = rel.TagName
		done = true
		return saveTriage(cfg, chatID, *t)
	})
	return done, err
}

// liveRunOf finds a run of the chat, its own or a follow-up (`<chat>_x`), whose builder still has the work: one whose
// last report, or its start, left it active or blocked. A run that reported done, stopped, failed, or was handed off,
// kept or reaped after that, holds nothing. A run.json that cannot be read is an error: it may be a live run.
func liveRunOf(runsDir, chatID string) (state.RunManifest, bool, error) {
	runs, err := state.ListAll(runsDir)
	if err != nil {
		return state.RunManifest{}, false, fmt.Errorf("runs of %s: %w", chatID, err)
	}
	for _, m := range runs {
		if m.ChatID != chatID && chatIDOf(m.ChatID) != chatID {
			continue
		}
		if m.Status == state.StatusActive || m.Status == state.StatusBlocked {
			return m, true, nil
		}
	}
	return state.RunManifest{}, false, nil
}

// retryPendingTriage tries each pending chat again, and tells the chat once its triage is decided.
func retryPendingTriage(ctx context.Context, cfg config.Config, wc *worker.Client) {
	recs, err := state.ListChats(cfg.StateDir)
	if err != nil {
		return
	}
	for _, rec := range recs {
		if ctx.Err() != nil {
			return
		}
		t := rec.Triage
		if t != nil && t.Status == issues.StatusDone && t.Issue != 0 && !t.Notified && issueNow().Sub(t.DecidedAt) < 7*24*time.Hour {
			notifyTriage(ctx, cfg, wc, rec.ChatID, *t, triageReply(*t))
			continue
		}
		if t == nil || t.Status == issues.StatusDone || t.Attempts >= maxTriageAttempts {
			continue
		}
		out, err := triageChat(ctx, cfg, rec.ChatID, "", "", issues.Options{})
		if err != nil {
			log.Printf("issues: retry triage %s: %v", rec.ChatID, err)
			continue
		}
		if out.Triage.Status == issues.StatusDone {
			notifyTriage(ctx, cfg, wc, rec.ChatID, out.Triage, triageReply(out.Triage))
			// The coordinator was told this chat waits: tell it the wait is over.
			if _, _, err := appendRoutedEvent(cfg, inbox.Event{
				Kind:    "triage_done",
				ChatID:  rec.ChatID,
				App:     rec.App,
				Repo:    rec.Repo,
				Summary: "Triage of " + rec.ChatID + " is decided on retry; delegate and spawn may go on" + triageNote(rec.ChatID, out.Triage),
			}); err != nil {
				log.Printf("issues: tell the coordinator %s is triaged: %v", rec.ChatID, err)
			}
		}
	}
}

// releaseTagPattern is a release tag: `v1.2.3`, optionally with a component prefix (`ios-v1.2.3`) and a pre-release or
// build suffix.
const releaseTagPattern = `(?:[a-z0-9][a-z0-9._-]*-)?v[0-9]+\.[0-9]+\.[0-9]+(?:[-+][a-z0-9]+(?:[.-][a-z0-9]+)*)*`

// releaseTagEnd is what may follow a tag: the end of a word, a link or a sentence.
const releaseTagEnd = `(?:[\x60\])>\s:,;]|[.!?](?:\s|$)|$)`

// releaseCloseComment matches a release bot's closing comment that names the release a fix shipped in. Release
// automation writes "Included in <tag>", "Released in <tag>", "It shipped in <tag>", "Release tags: <tag>" or "First
// release tags containing it: <tag>", the runner writes "Fixed in <tag>: <URL>", and any of them may link the tag's
// release page, which on its own names the release too.
var releaseCloseComment = regexp.MustCompile(`(?im)` +
	`(?:(?:^|[.!?][ \t]+)[ \t]*(?:included|fixed|released|(?:it )?shipped) in` +
	`|(?:^|[^a-z])(?:first )?release tags(?: containing it)?[ \t]*:)` +
	`[ \t]+\[?\x60?` + releaseTagPattern + releaseTagEnd +
	`|/releases/tag/` + releaseTagPattern + releaseTagEnd)

// issueAudit lists the gaps in issue tracking over the last days: one line each.
func issueAudit(cfg config.Config, days int) []string {
	recs, err := state.ListChats(cfg.StateDir)
	if err != nil {
		return []string{"chat records unreadable: " + err.Error()}
	}
	since := issueNow().Add(-time.Duration(days) * 24 * time.Hour)
	var lines []string
	for _, rec := range recs {
		t := rec.Triage
		if t == nil || t.Since.Before(since) {
			continue
		}
		id := rec.ChatID
		switch {
		case t.Status != issues.StatusDone:
			lines = append(lines, fmt.Sprintf("%s: triage pending after %d tries (%s)", id, t.Attempts, t.Error))
			continue
		case t.Kind != issues.KindBug:
			continue
		case t.Issue == 0:
			lines = append(lines, fmt.Sprintf("%s: bug with no issue", id))
			continue
		}
		if t.Finished {
			continue
		}
		issue, issueErr := issueGitHub.Get(t.Repo, t.Issue)
		closed := issueErr == nil && issue.State == "closed"
		if closed && issue.StateReason == "not_planned" {
			continue
		}
		if t.NoFixReason != "" {
			lines = append(lines, fmt.Sprintf("%s: %s reported done without a fix commit: %s", id, t.IssueRef(), t.NoFixReason))
		}
		if closed && t.ClosedTag == "" {
			comments, err := issueGitHub.CycleComments(t.Repo, t.Issue)
			if err != nil {
				log.Printf("issues: audit could not read comments on %s: %v", t.IssueRef(), err)
			} else {
				start := t.CycleStart
				if start.IsZero() {
					start = t.DecidedAt
				}
				hasRelease := slices.ContainsFunc(comments, func(comment issues.IssueComment) bool {
					return !start.IsZero() && comment.CreatedAt.After(start) &&
						comment.Author == "jai-agents[bot]" && releaseCloseComment.MatchString(comment.Body)
				})
				if !hasRelease {
					lines = append(lines, fmt.Sprintf("%s: %s is closed with no release tag", id, t.IssueRef()))
				}
			}
		}
		if len(t.FixCommits) > 0 && !fixNamesIssue(rec) {
			lines = append(lines, fmt.Sprintf("%s: warning, the fix for %s has no test named after the issue", id, t.IssueRef()))
		}
	}
	sort.Strings(lines)
	return lines
}

// fixNamesIssue says whether any fix commit's test names the issue.
func fixNamesIssue(rec state.ChatRecord) bool {
	t := rec.Triage
	refs, branchErr, err := issueRefs(*t)
	if err != nil || branchErr != nil {
		return true // unknown: no warning
	}
	for _, r := range refs {
		info, err := issueGitHub.Commit(r.Repo, r.SHA)
		if err == nil && issues.References(info.Message, r.Repo, t.Repo, t.Issue) && t.InCycle(info.Date) && issues.NamesIssueInTest(info.Files, t.Issue) {
			return true
		}
	}
	return false
}

// auditDue says whether today's audit (in the configured zone, from the configured hour) has yet to run.
func auditDue(cfg config.Config, now time.Time) (string, bool) {
	s := config.LoadIssueSettings(cfg.StateDir)
	loc, err := time.LoadLocation(s.AuditTZ)
	if err != nil {
		loc = time.UTC
	}
	local := now.In(loc)
	day := local.Format("2006-01-02")
	if local.Hour() < *s.AuditHour {
		return day, false
	}
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, "issue-audit.json"))
	if err == nil {
		var last struct {
			Day string `json:"day"`
		}
		if json.Unmarshal(raw, &last) == nil && last.Day == day {
			return day, false
		}
	}
	return day, true
}

// runIssueAudit writes the audit to `<runs dir>/_issue-audit/<day>.md` and, when it found gaps, sends the
// orchestrator one event that names the file.
func runIssueAudit(cfg config.Config, day string, days int) (string, []string, error) {
	lines := issueAudit(cfg, days)
	mark := func() error {
		return state.WriteAtomic(filepath.Join(cfg.StateDir, "issue-audit.json"), map[string]any{"day": day, "gaps": len(lines)})
	}
	if len(lines) == 0 {
		return "", nil, mark()
	}
	dir := filepath.Join(cfg.RunsDir, "_issue-audit")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", lines, err
	}
	path := filepath.Join(dir, day+".md")
	body := fmt.Sprintf("# Issue audit %s (last %d days)\n\n- %s\n", day, days, strings.Join(lines, "\n- "))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return "", lines, err
	}
	if _, _, err := appendRoutedEvent(cfg, inbox.Event{
		Kind:    "issue_audit",
		Summary: fmt.Sprintf("Daily issue audit: %d gap(s) in bug-chat issues. First: %s. Full list: %s", len(lines), lines[0], path),
	}); err != nil {
		return path, lines, err
	}
	return path, lines, mark()
}

// issueChores is the serve loop's issue tracking tick: pending triage, issues to close, and the daily audit.
func issueChores(ctx context.Context, cfg config.Config, wc *worker.Client) {
	if !issuesOn(cfg) {
		return
	}
	retryPendingTriage(ctx, cfg, wc)
	if n, err := closeReleasedIssues(ctx, cfg); err != nil {
		log.Printf("issues: close released: %v", err)
	} else if n > 0 {
		log.Printf("issues: closed %d issue(s) at their release tag", n)
	}
	if day, due := auditDue(cfg, issueNow()); due {
		if path, lines, err := runIssueAudit(cfg, day, 7); err != nil {
			log.Printf("issues: audit: %v", err)
		} else if len(lines) > 0 {
			log.Printf("issues: audit found %d gap(s): %s", len(lines), path)
		}
	}
}

// cmdIssue is `feedbackkit-runner issue <show|triage|open|skip|unlink|audit|close-released>`.
func cmdIssue(ctx context.Context, cfg config.Config, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: issue <show|triage|open|skip|unlink|audit|close-released> [flags]")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("issue "+sub, flag.ExitOnError)
	chatID := fs.String("chat", "", "feedback chat ID (fb_...)")
	reason := fs.String("reason", "", "skip: why the chat needs no issue")
	text := fs.String("text", "", "open/triage: the report's text, when the chat record keeps none")
	closed := fs.Bool("closed", false, "open: the chat already finished; the new issue is closed at once and a closed match is not reopened")
	dryRun := fs.Bool("dry-run", false, "open/triage/unlink: write nothing; print the decision and the issue text")
	quiet := fs.Bool("no-reply", false, "open/triage/unlink: do not post in the chat")
	days := fs.Int("days", 7, "audit: how many days back")
	issueNum := fs.Int("issue", 0, "link: the issue to tie the chat to")
	repoFlag := fs.String("repo", "", "link: the issue's repo (owner/name); default the chat's")
	replace := fs.Bool("replace", false, "link: move a chat already tracked elsewhere; its old issue is closed as a duplicate, or put back as it was")
	noChat := fs.Bool("no-chat", false, "open: give each row of --from its issue, for bugs no chat's own issue covers")
	from := fs.String("from", "", "open --no-chat: the list, one JSON row a line")
	source := fs.String("source", "", "open --no-chat: the list's name in each issue's marker; default the list's full path")
	limit := fs.Int("limit", 0, "open --no-chat: write at most this many rows (0: all)")
	firstSeen := fs.String("first-seen", "", "open/triage: when the chat began (RFC 3339 or YYYY-MM-DD), for a record that keeps no time")
	_ = fs.Parse(rest)

	needChat := func() error {
		if strings.TrimSpace(*chatID) == "" {
			return errors.New("--chat is required")
		}
		return nil
	}
	print := func(out issues.Outcome) error {
		res := map[string]any{"triage": out.Triage, "plan": out.Plan}
		if out.Rendered != nil {
			res["issue"] = map[string]any{"title": out.Rendered.Title, "body": out.Rendered.Body, "gated": out.Rendered.Gated, "gate_found": out.Rendered.Why}
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	tell := func(out issues.Outcome, text string) {
		if *dryRun {
			return
		}
		if *quiet || *closed {
			// Not told on purpose: mark it, so the serve loop does not tell it later.
			if out.Triage.Issue != 0 {
				if err := updateTriage(cfg, chatIDOf(*chatID), out.Triage.Issue, func(cur *issues.Triage) { cur.Notified = true }); err != nil {
					fmt.Fprintf(os.Stderr, "issue: could not mark the chat as not to be told: %v\n", err)
				}
			}
			return
		}
		notifyTriage(ctx, cfg, nil, chatIDOf(*chatID), out.Triage, text)
	}
	switch sub {
	case "show":
		if err := needChat(); err != nil {
			return err
		}
		rec, err := state.LoadChat(cfg.StateDir, chatIDOf(*chatID))
		if err != nil {
			return err
		}
		return print(issues.Outcome{Triage: derefTriage(rec.Triage)})
	case "link":
		if err := needChat(); err != nil {
			return err
		}
		if *issueNum <= 0 {
			return errors.New("--issue is required")
		}
		out, err := linkChatTo(ctx, cfg, *chatID, strings.TrimSpace(*repoFlag), *issueNum, *replace, issues.Options{Closed: *closed, DryRun: *dryRun})
		if err != nil {
			return err
		}
		tell(out, triageReply(out.Triage))
		return print(out)
	case "triage", "open":
		if sub == "open" && *noChat {
			if strings.TrimSpace(*from) == "" {
				return errors.New("--from is required with --no-chat")
			}
			results, err := openRows(ctx, cfg, *from, strings.TrimSpace(*source), *limit, *dryRun)
			b, _ := json.MarshalIndent(map[string]any{"rows": results, "summary": rowSummary(results), "dry_run": *dryRun}, "", "  ")
			fmt.Println(string(b))
			return err
		}
		if err := needChat(); err != nil {
			return err
		}
		opt := issues.Options{ForceBug: sub == "open", Closed: *closed, DryRun: *dryRun}
		if s := strings.TrimSpace(*firstSeen); s != "" {
			at, err := time.Parse(time.RFC3339, s)
			if err != nil {
				if at, err = time.Parse("2006-01-02", s); err != nil {
					return fmt.Errorf("--first-seen %q: want RFC 3339 or YYYY-MM-DD", s)
				}
			}
			if at.After(issueNow()) {
				return fmt.Errorf("--first-seen %s is in the future", s)
			}
			opt.FirstSeen = at.UTC()
		}
		out, err := triageChat(ctx, cfg, *chatID, "", *text, opt)
		if err != nil {
			return err
		}
		if out.Triage.Status != issues.StatusDone {
			_ = print(out)
			return fmt.Errorf("triage is still pending: %s", out.Triage.Error)
		}
		tell(out, triageReply(out.Triage))
		return print(out)
	case "skip":
		if err := needChat(); err != nil {
			return err
		}
		if strings.TrimSpace(*reason) == "" {
			return errors.New("--reason is required")
		}
		id := chatIDOf(*chatID)
		var t issues.Triage
		// Under the triage lock, so a triage in flight cannot open an issue over the skip, or the other way round.
		if err := state.WithChatLock(cfg.StateDir, id+".triage", func() error {
			rec, err := state.LoadChat(cfg.StateDir, id)
			if err != nil {
				return err
			}
			t = derefTriage(rec.Triage)
			if t.Issue != 0 {
				return fmt.Errorf("chat %s is tracked as %s; unlink it first", id, t.IssueRef())
			}
			if t.Since.IsZero() {
				t.Since = issueNow()
			}
			if t.Kind == "" || t.Kind == issues.KindBug {
				t.Kind = issues.KindRequest
			}
			t.Status, t.Action, t.SkipReason, t.Error, t.DecidedAt, t.Repo, t.Forced = issues.StatusDone, issues.ActionSkipped, strings.TrimSpace(*reason), "", issueNow(), rec.Repo, false
			return saveTriage(cfg, id, t)
		}); err != nil {
			return err
		}
		return print(issues.Outcome{Triage: t})
	case "unlink":
		if err := needChat(); err != nil {
			return err
		}
		out, err := unlinkChat(ctx, cfg, *chatID, 0, "unlinked by hand", issues.Options{DryRun: *dryRun})
		if err != nil {
			return err
		}
		tell(out, fmt.Sprintf("That was not the same bug. I'm tracking this one on its own as %s: %s", out.Triage.IssueRef(), out.Triage.URL))
		return print(out)
	case "audit":
		lines := issueAudit(cfg, *days)
		if len(lines) == 0 {
			fmt.Println("issue audit: no gaps")
			return nil
		}
		fmt.Printf("issue audit: %d gap(s)\n- %s\n", len(lines), strings.Join(lines, "\n- "))
		return nil
	case "close-released":
		n, err := closeReleasedIssues(ctx, cfg)
		fmt.Printf("closed %d issue(s) at their release tag\n", n)
		return err
	}
	return fmt.Errorf("unknown issue command %q", sub)
}

func derefTriage(t *issues.Triage) issues.Triage {
	if t == nil {
		return issues.Triage{}
	}
	return *t
}
