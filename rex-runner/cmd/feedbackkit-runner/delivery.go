package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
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
//   - after typing, the batch is acked only when the tab's OSC 7501 status moves to working, blocked
//     or done after the send (the agent's turn started). Until then the batch stays pending: later
//     drains look for that evidence again and re-send only after deliveryResendAfter.

var errAgentNotLive = errors.New("agent not live in tab")

var (
	// deliveryWait is how long one drain waits for the agent to take a batch before leaving it pending.
	deliveryWait = 20 * time.Second
	// deliveryPoll is how often the drain reads the tab's status while it waits.
	deliveryPoll = time.Second
	// deliveryResendAfter is how long a pending batch waits for late evidence before it is typed again.
	deliveryResendAfter = 2 * time.Minute
	// deliveryMaxSends caps how often one batch is typed before the runner alerts and stops re-sending.
	deliveryMaxSends = 3
	// deliveryNow is the clock, replaceable in tests.
	deliveryNow = time.Now
)

// agentProgramNames lists the foreground program names that count as the tab's agent.
func agentProgramNames(agent string) []string {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "agy", "antigravity":
		return []string{"antigravity", "agy"}
	case "codex":
		return []string{"codex"}
	default:
		// Claude Code renames its process to its version, so argv[0] (`claude`) is what matches.
		return []string{"claude", "claude-switch"}
	}
}

// agentLiveReason returns "" when the agent runs in the tab and can take input, otherwise why not.
func agentLiveReason(proc *rex.BlockProcessInfo, screen, agent string) string {
	if proc == nil || proc.Foreground == nil || (proc.Foreground.Name == "" && proc.Foreground.Argv0 == "") {
		return "no program in the tab (exited)"
	}
	fg := proc.Foreground
	if fg.IsShell() {
		return fmt.Sprintf("a shell (%s) is in the foreground, not the agent", fg.Name)
	}
	if !fg.Is(agentProgramNames(agent)...) {
		return fmt.Sprintf("%q is in the foreground, not the agent", fg.Name)
	}
	if reason := coordinatorDownReason(screen); reason != "" {
		return "the agent's screen shows " + reason
	}
	return ""
}

// pendingDelivery is a batch typed into a tab whose take has not been confirmed yet.
type pendingDelivery struct {
	blockID  string
	nextLine int
	count    int
	sentAt   time.Time
	sends    int
	alerted  bool
}

var (
	pendingMu sync.Mutex
	pending   = map[inbox.Target]*pendingDelivery{}
)

func getPending(target inbox.Target) *pendingDelivery {
	pendingMu.Lock()
	defer pendingMu.Unlock()
	if p := pending[target]; p != nil {
		cp := *p
		return &cp
	}
	return nil
}

func setPending(target inbox.Target, p *pendingDelivery) {
	pendingMu.Lock()
	defer pendingMu.Unlock()
	if p == nil {
		delete(pending, target)
		return
	}
	cp := *p
	pending[target] = &cp
}

// takenSince reports whether the tab's status shows a turn that started after since.
func takenSince(records []rex.ProgramStatusRecord, since time.Time) bool {
	for _, r := range records {
		switch r.State {
		case "working", "blocked", "done":
			if r.UpdatedAt.After(since) {
				return true
			}
		}
	}
	return false
}

// waitTaken polls the tab's status until the agent takes the batch sent at since, or wait runs out.
func waitTaken(ctx context.Context, rc *rex.Client, sessionID, blockID string, since time.Time, wait time.Duration) bool {
	deadline := deliveryNow().Add(wait)
	for {
		if recs, err := rc.ProgramStatus(ctx, sessionID, blockID); err == nil && takenSince(recs, since) {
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

var alertDelivery = func(msg string) { alertCoordinatorDown(msg) }

// deliverBatch types the pending events into a live agent and acks them once the agent has taken them.
// It returns how many events were acked.
func deliverBatch(ctx context.Context, rc *rex.Client, spec persistentTabSpec, tab rex.CreatedWindow, q *inbox.Queue, events []inbox.Event, nextLine int, screen string) (int, error) {
	// A batch typed earlier: ack it if the agent has taken it since; otherwise wait or re-send.
	if p := getPending(spec.Target); p != nil {
		if p.blockID == tab.BlockID {
			if recs, err := rc.ProgramStatus(ctx, tab.SessionID, tab.BlockID); err == nil && takenSince(recs, p.sentAt) {
				if err := q.Ack(p.nextLine); err != nil {
					return 0, err
				}
				setPending(spec.Target, nil)
				log.Printf("%s took the batch of %d event(s) sent %s ago", spec.Role, p.count, deliveryNow().Sub(p.sentAt).Round(time.Second))
				return p.count, nil
			}
			if deliveryNow().Sub(p.sentAt) < deliveryResendAfter {
				return 0, nil
			}
			if p.sends >= deliveryMaxSends {
				if !p.alerted {
					alertDelivery(fmt.Sprintf("%s has not taken %d inbox event(s) after %d sends; kept queued", spec.Role, len(events), p.sends))
					p.alerted = true
					setPending(spec.Target, p)
				}
				return 0, nil
			}
		}
		// Re-send: the tab changed (relaunched agent) or the agent never took the batch.
	}

	proc, err := rc.BlockProcess(ctx, tab.SessionID, tab.BlockID)
	if err != nil {
		return 0, fmt.Errorf("read %s process before drain: %w", spec.Role, err)
	}
	if reason := agentLiveReason(proc, screen, spec.Agent); reason != "" {
		return 0, fmt.Errorf("%w (%s: %s); %d event(s) kept", errAgentNotLive, spec.Role, reason, len(events))
	}

	sends := 1
	if p := getPending(spec.Target); p != nil && p.blockID == tab.BlockID {
		sends = p.sends + 1
	}
	msg := inbox.FormatBatchFor(spec.Target, events)
	sentAt := deliveryNow()
	if err := rc.SendPrompt(ctx, tab.SessionID, tab.BlockID, msg); err != nil {
		return 0, err
	}
	p := &pendingDelivery{blockID: tab.BlockID, nextLine: nextLine, count: len(events), sentAt: sentAt, sends: sends}
	if !waitTaken(ctx, rc, tab.SessionID, tab.BlockID, sentAt, deliveryWait) {
		setPending(spec.Target, p)
		log.Printf("%s has not taken the batch of %d event(s) yet (send %d); kept queued", spec.Role, len(events), sends)
		return 0, nil
	}
	if err := q.Ack(nextLine); err != nil {
		setPending(spec.Target, p)
		return 0, err
	}
	setPending(spec.Target, nil)
	return len(events), nil
}
