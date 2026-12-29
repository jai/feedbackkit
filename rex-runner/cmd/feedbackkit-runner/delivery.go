package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
)

// Inbox delivery only types into a live agent, and only acks once the agent has taken the batch.
//
// After the 7 Dec 2026 reboot the runner typed four events into a bare zsh (the coordinator had not
// come back yet) and acked them at once, so they were lost. Now:
//   - before typing, the tab's foreground program must be the agent (not a shell, not an exited pane)
//     and its screen must not show an exit or a usage limit; otherwise the events stay queued and the
//     watchdog relaunches the agent;
//   - a batch is typed only into an agent at rest (no turn in progress; a shell it left running is not one),
//     and only while its input box is empty and the same foreground PID holds the tab, before the paste and before Enter;
//   - after Enter, the same agent must show a later OSC 7501 status of
//     working, blocked or done before the batch is acked. Until then the batch stays pending, in a
//     file next to the inbox: later drains, also from a restarted runner, look for that evidence again
//     and re-send only after deliveryResendAfter. A file lock keeps two processes from delivering at once.

// inboxSubmitTimeout bounds the five Rex commands of one submission, each up to 10s.
const inboxSubmitTimeout = time.Minute

var errAgentNotLive = errors.New("agent not live in tab")
var errInboxDraft = errors.New("waiting for an empty agent input box")

var (
	// deliveryWait is how long one drain waits for the agent to take a batch before leaving it pending.
	deliveryWait = 20 * time.Second
	// deliveryPoll is how often the drain reads the tab's status while it waits.
	deliveryPoll = time.Second
	// deliveryResendAfter is how long a pending batch waits for late evidence before it is typed again.
	deliveryResendAfter = 2 * time.Minute
	// deliveryMaxSends is how often one batch is typed deliveryResendAfter apart. Then the runner alerts and types it
	// once every deliverySlowRetry, with an alert each time. It never stops: on 15 Dec 2026 it did, after three failed
	// sends, and no Feedback was answered for a week.
	deliveryMaxSends  = 3
	deliverySlowRetry = time.Hour
	// deliveryNow is the clock, replaceable in tests.
	deliveryNow = time.Now
)

// agentProgramNames lists the foreground program names that count as a coding agent. Any of them can
// take the batch, not only the configured one: the tab may run a different agent than the config names
// (an operator switched it by hand), and the check only has to keep text out of shells and other programs.
// Claude Code renames its process to its version, so argv[0] (`claude`) is what matches it.
var agentProgramNames = []string{"claude", "claude-switch", "antigravity", "agy", "codex"}

// agentLiveReason returns "" when the agent runs in the tab and can take input, otherwise why not.
func agentLiveReason(proc *rex.BlockProcessInfo, downReason string) string {
	if proc == nil || proc.Foreground == nil || (proc.Foreground.Name == "" && proc.Foreground.Argv0 == "") {
		return "no program in the tab (exited)"
	}
	fg := proc.Foreground
	if fg.IsShell() {
		return fmt.Sprintf("a shell (%s) is in the foreground, not the agent", fg.Name)
	}
	if !fg.Is(agentProgramNames...) {
		return fmt.Sprintf("%q is in the foreground, not a coding agent", fg.Name)
	}
	if downReason != "" {
		return "the agent's screen shows " + downReason
	}
	return ""
}

// pendingDelivery is a batch typed into a tab whose take has not been confirmed yet. It is kept in a
// file next to the inbox, so a restarted runner or a separate `drain` sees it and does not type it again.
type pendingDelivery struct {
	BlockID    string    `json:"block_id"`
	NextLine   int       `json:"next_line"`
	Count      int       `json:"count"`
	SentAt     time.Time `json:"sent_at"`
	RetryAfter time.Time `json:"retry_after,omitzero"`
	Sends      int       `json:"sends"`
	Alerted    bool      `json:"alerted,omitempty"`
	// Entered means Enter was possible, so wait before retrying. Older
	// records without Entered were paste-only and can retry immediately.
	Entered bool `json:"entered,omitempty"`
	// Only a confirmed Enter allows a turn to count as a receipt.
	Submitted bool   `json:"submitted,omitempty"`
	SessionID string `json:"rex_session_id,omitempty"`
	PID       int    `json:"foreground_pid,omitempty"`
}

func pendingPath(q *inbox.Queue) string {
	return filepath.Join(q.Dir, q.Prefix+"delivery-pending.json")
}

func getPending(q *inbox.Queue) *pendingDelivery {
	raw, err := os.ReadFile(pendingPath(q))
	if err != nil {
		return nil
	}
	var p pendingDelivery
	if json.Unmarshal(raw, &p) != nil || p.BlockID == "" {
		return nil
	}
	return &p
}

func setPending(q *inbox.Queue, p *pendingDelivery) error {
	path := pendingPath(q)
	if p == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(q.Dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// lockDelivery takes the target's delivery lock without waiting. ok is false when another process
// (a `drain`, or the serve daemon) is delivering to the same tab.
func lockDelivery(q *inbox.Queue) (unlock func(), ok bool, err error) {
	if err := os.MkdirAll(q.Dir, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(q.Dir, q.Prefix+"delivery.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lock delivery: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true, nil
}

// shellStillRunning is Claude Code's own status while its turn is over and shells it started run on. It says "working",
// but the agent is at rest and takes input.
var shellStillRunning = regexp.MustCompile(`^\d+ shells? still running$`)

// agentState is a program's own status as delivery reads it: "idle" for an agent that only has shells running.
func agentState(state, msg string) string {
	if state == "working" && shellStillRunning.MatchString(strings.TrimSpace(msg)) {
		return "idle"
	}
	return state
}

// readyForInbox reports whether an agent that just came to this state is worth a drain at once.
func readyForInbox(state string) bool {
	return state == "idle" || state == "done" || state == "clear"
}

// agentStateOf is the tab's new state after a status event. ok is false for a background task's event, which says
// nothing of the agent's own turn.
func agentStateOf(ev rex.ProgramStatusEvent) (state string, ok bool) {
	if ev.ID != "" {
		return "", false
	}
	return agentState(ev.State, ev.Msg), true
}

// ownRecords are the agent's own status records, without its background tasks' (those have an ID). An agent that
// names every record has no such split: all of them are its own.
func ownRecords(records []rex.ProgramStatusRecord) []rex.ProgramStatusRecord {
	var own []rex.ProgramStatusRecord
	for _, r := range records {
		if r.ID == "" {
			own = append(own, r)
		}
	}
	if own == nil {
		return records
	}
	return own
}

// busy reports whether the tab's status shows a turn in progress, or a background task that asks for something. A
// batch is typed only into an agent at rest, so any status change of its own after the send belongs to the turn the
// batch started.
func busy(records []rex.ProgramStatusRecord) bool {
	for _, r := range records {
		if r.State == "blocked" {
			return true
		}
	}
	for _, r := range ownRecords(records) {
		if agentState(r.State, r.Msg) == "working" {
			return true
		}
	}
	return false
}

// takenSince reports whether the agent's own status changed to working, blocked or done after since. Because a batch
// is only typed into an agent at rest (see busy), such a change is the turn the batch started. "1 shell still running"
// is no such change: it also moves when a shell ends, so it never acks a batch.
func takenSince(records []rex.ProgramStatusRecord, since time.Time) bool {
	for _, r := range ownRecords(records) {
		switch agentState(r.State, r.Msg) {
		case "working", "blocked", "done":
			if r.UpdatedAt.After(since) {
				return true
			}
		}
	}
	return false
}

// A status change can belong to an unrelated turn or a replacement process.
// Check both the saved confirmation and the live recipient on every ack path.
func (p *pendingDelivery) taken(ctx context.Context, rc *rex.Client, tab rex.CreatedWindow) bool {
	if !p.Submitted || p.SessionID == "" || p.SessionID != tab.SessionID || p.BlockID != tab.BlockID || p.PID <= 0 {
		return false
	}
	recs, err := rc.ProgramStatus(ctx, tab.SessionID, tab.BlockID)
	if err != nil || !takenSince(recs, p.SentAt) {
		return false
	}
	proc, err := rc.BlockProcess(ctx, tab.SessionID, tab.BlockID)
	return err == nil && agentLiveReason(proc, "") == "" && proc.Foreground.PID == p.PID
}

func (p *pendingDelivery) waitTaken(ctx context.Context, rc *rex.Client, tab rex.CreatedWindow, wait time.Duration) bool {
	deadline := deliveryNow().Add(wait)
	for {
		if p.taken(ctx, rc, tab) {
			return true
		}
		if !deliveryNow().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(deliveryPoll):
		}
	}
}

// submitInbox pastes text into the tab and presses Enter, only while the agent with this PID is in the foreground and
// its input box is empty. entered is false when Enter was certainly not pressed. Only a nil error confirms submission.
func submitInbox(ctx context.Context, rc *rex.Client, tab rex.CreatedWindow, pid int, text string) (entered bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, inboxSubmitTimeout)
	defer cancel()
	sameAgent := func() error {
		proc, err := rc.BlockProcess(ctx, tab.SessionID, tab.BlockID)
		if err != nil {
			return err
		}
		if reason := agentLiveReason(proc, ""); reason != "" {
			return fmt.Errorf("%w: %s", errAgentNotLive, reason)
		}
		if proc.Foreground.PID != pid {
			return fmt.Errorf("%w: another process took the foreground", errAgentNotLive)
		}
		return nil
	}
	draft, err := rc.Draft(ctx, tab.SessionID, tab.BlockID)
	if err != nil {
		return false, fmt.Errorf("read the input box: %w", err)
	}
	if draft != "" {
		return false, errInboxDraft
	}
	if err := sameAgent(); err != nil {
		return false, err
	}
	if text == "/exit" && !builderPaneIdle(ctx, rc, tab.SessionID, tab.BlockID, pid) {
		return false, errors.New("builder no longer idle before paste")
	}
	// A turn can start while the paste is in flight. Even a timed-out
	// submission needs a bounded chance to retract the command.
	abort := func(cause error) (bool, error) {
		if text == "/exit" {
			undoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxSubmitTimeout)
			defer cancel()
			if err := rc.UndoExit(undoCtx, tab.SessionID, tab.BlockID, pid); err != nil {
				return false, errors.Join(cause, err)
			}
		}
		return false, cause
	}
	if err := rc.Paste(ctx, tab.SessionID, tab.BlockID, text); err != nil {
		return abort(fmt.Errorf("paste inbox: %w", err))
	}
	// An agent that exited meanwhile must not have a shell run the text.
	if err := sameAgent(); err != nil {
		return abort(err)
	}
	if text == "/exit" {
		if err := rc.CheckExitDraft(ctx, tab.SessionID, tab.BlockID); err != nil {
			return abort(err)
		}
		if !builderPaneIdle(ctx, rc, tab.SessionID, tab.BlockID, pid) {
			return abort(errors.New("builder no longer idle"))
		}
	}
	if err := rc.PressEnter(ctx, tab.SessionID, tab.BlockID); err != nil {
		return true, fmt.Errorf("submit inbox: %w", err)
	}
	return true, nil
}

var alertDelivery = func(msg string) { alertCoordinatorDown(msg) }

// deliverBatch types the pending events into a live agent at rest and acks them once the agent has
// taken them. It returns how many events were acked. The caller holds the target's delivery lock.
func deliverBatch(ctx context.Context, rc *rex.Client, spec persistentTabSpec, tab rex.CreatedWindow, q *inbox.Queue, events []inbox.Event, nextLine int, downReason string) (int, error) {
	// A batch typed earlier: ack it if the agent has taken it since; otherwise wait or re-send.
	p := getPending(q)
	if p != nil && p.BlockID == tab.BlockID && p.Entered {
		if p.taken(ctx, rc, tab) {
			if err := q.Ack(p.NextLine); err != nil {
				return 0, err
			}
			_ = setPending(q, nil)
			log.Printf("%s took the batch of %d event(s) sent %s ago", spec.Role, p.Count, deliveryNow().Sub(p.SentAt).Round(time.Second))
			return p.Count, nil
		}
		retryAfter := p.RetryAfter
		if retryAfter.IsZero() { // Pending record from an older runner.
			retryAfter = p.SentAt.Add(deliveryResendAfter)
		}
		if deliveryNow().Before(retryAfter) {
			return 0, nil
		}
		if p.Sends >= deliveryMaxSends && !p.Alerted {
			alertDelivery(fmt.Sprintf("%s has not taken %d inbox event(s) after %d sends; kept queued", spec.Role, len(events), p.Sends))
			p.Alerted = true
			p.RetryAfter = deliveryNow().Add(deliverySlowRetry)
			return 0, setPending(q, p)
		}
	}
	// Otherwise (re-)send: nothing pending, the tab changed (a relaunched agent), or no take was seen.

	proc, err := rc.BlockProcess(ctx, tab.SessionID, tab.BlockID)
	if err != nil {
		return 0, fmt.Errorf("read %s process before drain: %w", spec.Role, err)
	}
	if reason := agentLiveReason(proc, downReason); reason != "" {
		return 0, fmt.Errorf("%w (%s: %s); %d event(s) kept", errAgentNotLive, spec.Role, reason, len(events))
	}
	if proc.Foreground.PID <= 0 {
		return 0, fmt.Errorf("%w (%s: missing foreground PID)", errAgentNotLive, spec.Role)
	}
	recs, err := rc.ProgramStatus(ctx, tab.SessionID, tab.BlockID)
	if err != nil {
		return 0, fmt.Errorf("read %s status before drain: %w", spec.Role, err)
	}
	if busy(recs) {
		return 0, nil // the serve loop drains again when the turn ends
	}

	sends := 1
	if p != nil && p.BlockID == tab.BlockID {
		sends = p.Sends + 1
	}
	pid := proc.Foreground.PID
	sentAt := deliveryNow()
	// Recorded first: a runner that dies here may have pressed Enter. Only a definite refusal restores the previous
	// attempt.
	np := &pendingDelivery{
		SessionID: tab.SessionID, BlockID: tab.BlockID, PID: pid,
		NextLine: nextLine, Count: len(events), SentAt: sentAt, Sends: sends, Entered: true,
		RetryAfter: sentAt.Add(inboxSubmitTimeout + deliveryResendAfter),
	}
	if err := setPending(q, np); err != nil {
		return 0, err
	}
	mayHaveEntered, err := submitInbox(ctx, rc, tab, pid, inbox.FormatBatchFor(spec.Target, events))
	if !mayHaveEntered {
		restoreErr := setPending(q, p)
		if errors.Is(err, errInboxDraft) {
			alertBlockedDrain(spec.Role, len(events), "Send your draft or save it and clear the Rex input box to resume delivery.")
			return 0, restoreErr
		}
		err = errors.Join(err, restoreErr)
	} else {
		// Keep the original turn baseline but wait a full retry interval
		// from completion, even when Rex did not confirm Enter.
		np.Submitted = err == nil
		np.RetryAfter = deliveryNow().Add(deliveryResendAfter)
		err = errors.Join(err, setPending(q, np))
	}
	if err != nil {
		alertBlockedDrain(spec.Role, len(events), "Inbox delivery could not be confirmed. Check the Rex tab.")
		return 0, err
	}
	if !np.waitTaken(ctx, rc, tab, deliveryWait) {
		log.Printf("%s has not taken the batch of %d event(s) yet (send %d); kept queued", spec.Role, len(events), sends)
		return 0, nil
	}
	if err := q.Ack(nextLine); err != nil {
		return 0, err
	}
	_ = setPending(q, nil)
	return len(events), nil
}
