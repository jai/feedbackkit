package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// deliveryRex is a fake Rex pane: its foreground program, screen and OSC 7501 status are set by the test.
type deliveryRex struct {
	mu         sync.Mutex
	foreground string // JSON of the `foreground` object, or "null"
	lastExit   string // JSON of `last_exit`, or "null"
	screen     string
	status     []rex.ProgramStatusRecord
	onPaste    func() // the batch lands in the input box
	onSend     func() // Enter submits the batch and the agent starts its turn
	sends      []string
	enters     int
	pasteErr   error
	enterErr   error
}

func (d *deliveryRex) client() *rex.Client {
	return &rex.Client{Bin: "rex", Exec: func(_ context.Context, stdin []byte, _ string, args ...string) ([]byte, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		joined := strings.Join(args, " ")
		switch {
		case joined == "ls --json":
			return []byte(`{"sessions":[{"session_id":"sess-1","label":"feedback-loop"}]}`), nil
		case strings.HasPrefix(joined, "window ls"):
			return []byte(`{"windows":[{"window_id":"win-main","label":"fable-coordinator","focused_block_id":"blk-main"}]}`), nil
		case strings.HasPrefix(joined, "capture "):
			if d.screen == "" {
				return []byte("❯ \n"), nil
			}
			return []byte(d.screen), nil
		case strings.HasPrefix(joined, "block call") && strings.HasSuffix(joined, " process"):
			return []byte(fmt.Sprintf(`{"foreground":%s,"last_exit":%s}`, d.foreground, d.lastExit)), nil
		case strings.HasPrefix(joined, "block call") && strings.HasSuffix(joined, " program_status"):
			recs := make([]string, 0, len(d.status))
			for _, r := range d.status {
				recs = append(recs, fmt.Sprintf(`{"id":%q,"state":%q,"msg":%q,"updated_at":%q}`, r.ID, r.State, r.Msg, r.UpdatedAt.Format(time.RFC3339Nano)))
			}
			return []byte(`{"records":[` + strings.Join(recs, ",") + `]}`), nil
		case joined == "api call -s sess-1 block.event -":
			d.sends = append(d.sends, pastedText(stdin))
			if d.onPaste != nil {
				d.onPaste()
			}
			return nil, d.pasteErr
		case joined == "send-key -s sess-1 -b blk-main enter":
			d.enters++
			if d.onSend != nil {
				d.onSend()
			}
			return nil, d.enterErr
		}
		return nil, fmt.Errorf("unexpected rex call: %v", args)
	}}
}

// pastedText is the text of the paste event the runner sends to Rex.
func pastedText(stdin []byte) string {
	var call struct {
		Event struct {
			Payload struct {
				Text string `json:"text"`
			} `json:"payload"`
		} `json:"event"`
	}
	if err := json.Unmarshal(stdin, &call); err != nil {
		return "not a paste: " + err.Error()
	}
	return call.Event.Payload.Text
}

const claudeFG = `{"pid":10,"name":"2.1.337","argv0":"claude"}`

func deliveryTestSetup(t *testing.T) (config.Config, *inbox.Queue, *time.Time) {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Config{
		SessionName: "feedback-loop",
		CoordWindow: "fable-coordinator",
		CoordDir:    filepath.Join(tmp, "coord"),
		StateDir:    filepath.Join(tmp, "state"),
		RunsDir:     filepath.Join(tmp, "runs"),
	}
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	previousAlert, previousTimes := sendDrainAlert, alertedAt
	t.Cleanup(func() { sendDrainAlert, alertedAt = previousAlert, previousTimes })
	alertedAt = make(map[string]time.Time)
	sendDrainAlert = func(string) {}
	origNow, origWait, origPoll, origAlert := deliveryNow, deliveryWait, deliveryPoll, alertDelivery
	deliveryNow = func() time.Time { return now }
	deliveryWait, deliveryPoll = 0, time.Millisecond
	alertDelivery = func(string) {}
	t.Cleanup(func() {
		deliveryNow, deliveryWait, deliveryPoll, alertDelivery = origNow, origWait, origPoll, origAlert
	})
	q := inbox.ForTarget(cfg.StateDir, inbox.TargetMain)
	if _, err := q.Append(inbox.Event{Kind: "user_reply", ChatID: "fb_1", Summary: "hello"}); err != nil {
		t.Fatal(err)
	}
	return cfg, q, &now
}

func pendingCount(t *testing.T, q *inbox.Queue) int {
	t.Helper()
	evs, _, err := q.Pending()
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

func TestAgentLiveReason(t *testing.T) {
	fg := func(name, argv0 string) *rex.BlockProcessInfo {
		return &rex.BlockProcessInfo{Foreground: &rex.BlockForeground{Name: name, Argv0: argv0}}
	}
	cases := []struct {
		name   string
		proc   *rex.BlockProcessInfo
		screen string
		agent  string
		live   bool
	}{
		{"claude by argv0", fg("2.1.337", "claude"), "> \n", "", true},
		{"claude-switch parent", fg("claude-switch", "/x/claude-switch"), "> \n", "claude", true},
		{"antigravity for agy", fg("antigravity", "/opt/homebrew/Caskroom/a/antigravity"), "> \n", "agy", true},
		{"login shell", fg("zsh", "-zsh"), "user@host ~ %\n", "agy", false},
		{"exited pane", &rex.BlockProcessInfo{LastExit: &rex.BlockExitInfo{ExitCode: 0}}, "", "claude", false},
		{"another agent than configured", fg("2.1.337", "claude"), "> \n", "agy", true},
		{"codex", fg("codex", "codex"), "> \n", "claude", true},
		{"other program", fg("vim", "vim"), "~\n", "claude", false},
		{"rate limited screen", fg("2.1.337", "claude"), "You've hit your limit\n", "claude", false},
	}
	for _, c := range cases {
		got := agentLiveReason(c.proc, coordinatorDownReason(c.screen, nil)) == ""
		if got != c.live {
			t.Errorf("%s: live=%v, want %v (%q)", c.name, got, c.live, agentLiveReason(c.proc, coordinatorDownReason(c.screen, nil)))
		}
	}
}

func TestDrainKeepsEventsWhenTabRunsAShell(t *testing.T) {
	cfg, q, _ := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: `{"pid":9,"name":"zsh","argv0":"-zsh"}`, lastExit: "null", screen: "user@host ~ %\n"}
	n, err := drainInbox(context.Background(), cfg, fake.client())
	if n != 0 || !errors.Is(err, errAgentNotLive) {
		t.Fatalf("n=%d err=%v, want 0 and errAgentNotLive", n, err)
	}
	if len(fake.sends) != 0 {
		t.Fatalf("typed into a shell: %q", fake.sends)
	}
	if pendingCount(t, q) != 1 {
		t.Fatal("event was not kept queued")
	}
}

func TestAHungRexCommandIsStoppedAndNotRetriedAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, q, _ := deliveryTestSetup(t)
		deliveryNow = time.Now
		fake := &deliveryRex{foreground: claudeFG, lastExit: "null"}
		rc := fake.client()
		run := rc.Exec
		enters := 0
		rc.Exec = func(ctx context.Context, in []byte, name string, args ...string) ([]byte, error) {
			if args[0] != "send-key" {
				return run(ctx, in, name, args...)
			}
			enters++
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if n, err := drainInbox(t.Context(), cfg, rc); !errors.Is(err, context.DeadlineExceeded) || n != 0 || pendingCount(t, q) != 1 {
			t.Fatalf("timeout: acked=%d err=%v", n, err)
		}
		time.Sleep(deliveryResendAfter - time.Second)
		if n, err := drainInbox(t.Context(), cfg, rc); n != 0 || err != nil || enters != 1 {
			t.Fatalf("retried too soon after timeout: acked=%d enters=%d err=%v", n, enters, err)
		}
	})
}

func TestDrainAcksOnlyAfterTheAgentStartsItsTurn(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n",
		status: []rex.ProgramStatusRecord{{State: "idle", UpdatedAt: now.Add(-time.Minute)}}}
	recordedBeforeTyping := false
	fake.onSend = func() {
		pending := getPending(q)
		recordedBeforeTyping = pending != nil && pending.Entered
		fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}}
	}
	n, err := drainInbox(context.Background(), cfg, fake.client())
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v, want 1 acked", n, err)
	}
	if !recordedBeforeTyping || getPending(q) != nil {
		t.Fatal("the batch must be recorded as pending before it is typed, and cleared once taken")
	}
	if len(fake.sends) != 1 || !strings.Contains(fake.sends[0], "[user_reply]") || pendingCount(t, q) != 0 {
		t.Fatalf("sends=%q pending=%d", fake.sends, pendingCount(t, q))
	}
}

func TestDrainLeavesUnconfirmedBatchPendingThenAcksOnLateTurn(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n",
		status: []rex.ProgramStatusRecord{{State: "done", UpdatedAt: now.Add(-time.Minute)}}}
	rc := fake.client()
	if n, err := drainInbox(context.Background(), cfg, rc); err != nil || n != 0 {
		t.Fatalf("first drain: n=%d err=%v, want 0 (not taken yet)", n, err)
	}
	if pendingCount(t, q) != 1 {
		t.Fatal("unconfirmed batch was acked")
	}
	if p := getPending(q); p == nil || p.Sends != 1 || p.Count != 1 {
		t.Fatalf("pending batch not saved for the next process: %+v", p)
	}
	// A drain before the resend delay neither types again nor acks.
	*now = now.Add(30 * time.Second)
	if n, _ := drainInbox(context.Background(), cfg, rc); n != 0 || len(fake.sends) != 1 {
		t.Fatalf("second drain: n=%d sends=%d, want 0 and 1", n, len(fake.sends))
	}
	// The agent's turn starts late: the next drain acks without typing again.
	fake.mu.Lock()
	fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}}
	fake.mu.Unlock()
	*now = now.Add(5 * time.Second)
	if n, err := drainInbox(context.Background(), cfg, rc); err != nil || n != 1 || len(fake.sends) != 1 {
		t.Fatalf("late ack: n=%d err=%v sends=%d", n, err, len(fake.sends))
	}
	if pendingCount(t, q) != 0 || getPending(q) != nil {
		t.Fatal("batch still queued or pending after the agent took it")
	}
}

func TestDrainWaitsWhileTheAgentIsMidTurn(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n",
		status: []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(-time.Second)}}}
	if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 0 || err != nil {
		t.Fatalf("n=%d err=%v, want 0 and no error", n, err)
	}
	if len(fake.sends) != 0 || pendingCount(t, q) != 1 {
		t.Fatalf("typed into a busy agent: sends=%q pending=%d", fake.sends, pendingCount(t, q))
	}
}

func TestDrainRequiresPositiveForegroundPID(t *testing.T) {
	cfg, q, _ := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: `{"name":"codex"}`, lastExit: "null"}
	n, err := drainInbox(context.Background(), cfg, fake.client())
	if n != 0 || !errors.Is(err, errAgentNotLive) || len(fake.sends) != 0 || pendingCount(t, q) != 1 || getPending(q) != nil {
		t.Fatalf("invalid PID reached delivery: n=%d err=%v sends=%v", n, err, fake.sends)
	}
}

func TestDrainRestoresPreviousAttemptWhenEnterWasNotPressed(t *testing.T) {
	for name, set := range map[string]func(*deliveryRex){
		"paste refused":            func(d *deliveryRex) { d.pasteErr = errors.New("exit status 1") },
		"agent exited after paste": func(d *deliveryRex) { d.onPaste = func() { d.foreground = `{"pid":9,"name":"zsh","argv0":"-zsh"}` } },
		"agent replaced after paste": func(d *deliveryRex) {
			d.onPaste = func() { d.foreground = `{"pid":11,"name":"codex"}` }
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, q, now := deliveryTestSetup(t)
			alerts := 0
			sendDrainAlert = func(string) { alerts++ }
			old := &pendingDelivery{BlockID: "blk-main", NextLine: 1, Count: 1, SentAt: now.Add(-deliveryResendAfter), Sends: 1, Entered: true}
			if err := setPending(q, old); err != nil {
				t.Fatal(err)
			}
			fake := &deliveryRex{foreground: claudeFG, lastExit: "null"}
			set(fake)
			if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 0 || err == nil || len(fake.sends) != 1 || fake.enters != 0 {
				t.Fatalf("n=%d err=%v sends=%d enters=%d", n, err, len(fake.sends), fake.enters)
			}
			if p := getPending(q); p == nil || *p != *old || pendingCount(t, q) != 1 || alerts != 1 {
				t.Fatalf("old attempt lost: %+v alerts=%d", p, alerts)
			}
		})
	}
}

func TestDrainWaitsAfterAnUnconfirmedEnter(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", enterErr: errors.New("connection lost")}
	rc := fake.client()
	if n, err := drainInbox(context.Background(), cfg, rc); n != 0 || err == nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if p := getPending(q); p == nil || !p.Entered || p.Submitted || p.Sends != 1 {
		t.Fatalf("ambiguous submission not pending: %+v", p)
	}
	fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}}
	if n, err := drainInbox(context.Background(), cfg, rc); n != 0 || err != nil || len(fake.sends) != 1 || pendingCount(t, q) != 1 {
		t.Fatalf("unrelated turn after an uncertain send: acked=%d err=%v sends=%v", n, err, fake.sends)
	}
	*now = now.Add(deliveryResendAfter + time.Second)
	fake.enterErr, fake.status = nil, nil
	fake.onSend = func() { fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}} }
	if n, err := drainInbox(context.Background(), cfg, rc); n != 1 || err != nil || len(fake.sends) != 2 || pendingCount(t, q) != 0 {
		t.Fatalf("confirmed retry: n=%d err=%v sends=%v", n, err, fake.sends)
	}
}

func TestDrainRequiresProofAcrossRestart(t *testing.T) {
	for _, failure := range []string{"in flight", "old runner", "replaced process", "replaced before first poll"} {
		t.Run(failure, func(t *testing.T) {
			cfg, q, now := deliveryTestSetup(t)
			fake := &deliveryRex{foreground: claudeFG, lastExit: "null"}
			var inflight *pendingDelivery
			fake.onSend = func() {
				inflight = getPending(q)
				if failure == "replaced before first poll" {
					fake.foreground = `{"pid":11,"name":"codex"}`
					fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}}
				}
			}
			if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 0 || err != nil || inflight == nil {
				t.Fatalf("initial send: acked=%d err=%v pending=%+v", n, err, inflight)
			}
			switch failure {
			case "in flight":
				if err := setPending(q, inflight); err != nil {
					t.Fatal(err)
				}
			case "old runner":
				if err := setPending(q, &pendingDelivery{BlockID: "blk-main", NextLine: 1, Count: 1, SentAt: *now, Sends: 1, Entered: true}); err != nil {
					t.Fatal(err)
				}
			case "replaced process":
				fake.foreground = `{"pid":11,"name":"codex"}`
			}
			fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}}
			if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 0 || err != nil || pendingCount(t, q) != 1 || len(fake.sends) != 1 {
				t.Fatalf("unrelated turn after restart: acked=%d err=%v pending=%+v", n, err, getPending(q))
			}
		})
	}
}

func TestDrainWarnsOnceAndPreservesDraft(t *testing.T) {
	cfg, q, _ := deliveryTestSetup(t)
	var alerts []string
	sendDrainAlert = func(msg string) { alerts = append(alerts, msg) }
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "❯ a half-written reply\n"}
	for range 2 {
		if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 0 || err != nil || pendingCount(t, q) != 1 || getPending(q) != nil || len(fake.sends) != 0 {
			t.Fatalf("draft displaced: n=%d err=%v pending=%v", n, err, getPending(q))
		}
	}
	if len(alerts) != 1 || !strings.Contains(alerts[0], "coordinator") || !strings.Contains(alerts[0], "Send your draft") {
		t.Fatalf("alerts: %v", alerts)
	}
}

func TestDrainPastesTheWholeBatchThenPressesEnter(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: `{"pid":42,"name":"codex"}`, lastExit: "null"}
	fake.onPaste = func() {
		if fake.enters != 0 {
			t.Error("Enter came before the paste")
		}
	}
	fake.onSend = func() { fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}} }
	events, _, err := q.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 1 || err != nil || fake.enters != 1 {
		t.Fatalf("n=%d err=%v enters=%d", n, err, fake.enters)
	}
	if len(fake.sends) != 1 || fake.sends[0] != inbox.FormatBatchFor(inbox.TargetMain, events) {
		t.Fatalf("pasted %q", fake.sends)
	}
}

func TestDrainSkipsWhileAnotherProcessDelivers(t *testing.T) {
	cfg, q, _ := deliveryTestSetup(t)
	unlock, ok, err := lockDelivery(q)
	if err != nil || !ok {
		t.Fatalf("lock: ok=%v err=%v", ok, err)
	}
	defer unlock()
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n"}
	if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 0 || err != nil || len(fake.sends) != 0 {
		t.Fatalf("n=%d err=%v sends=%d, want nothing done", n, err, len(fake.sends))
	}
}

func TestDrainNeverGivesUpOnABatch(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	alerts := 0
	alertDelivery = func(string) { alerts++ }
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null"}
	rc := fake.client()
	drain := func() {
		t.Helper()
		if _, err := drainInbox(context.Background(), cfg, rc); err != nil {
			t.Fatal(err)
		}
	}
	for range deliveryMaxSends + 2 {
		drain()
		*now = now.Add(deliveryResendAfter + time.Second)
	}
	if len(fake.sends) != deliveryMaxSends || alerts != 1 || pendingCount(t, q) != 1 {
		t.Fatalf("quick sends=%d alerts=%d pending=%d", len(fake.sends), alerts, pendingCount(t, q))
	}
	// Each hour it alerts again and tries once more, until the agent takes the batch.
	*now = now.Add(deliverySlowRetry)
	drain()
	*now = now.Add(deliveryResendAfter + time.Second)
	drain()
	drain()
	if len(fake.sends) != deliveryMaxSends+1 || alerts != 2 {
		t.Fatalf("after an hour: sends=%d alerts=%d", len(fake.sends), alerts)
	}
	fake.onSend = func() { fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}} }
	*now = now.Add(deliverySlowRetry)
	drain()
	if pendingCount(t, q) != 0 || getPending(q) != nil {
		t.Fatal("the batch is still queued after the agent took it")
	}
}

// The older runner left this record behind when it gave up on 15 Dec 2026.
func TestDrainResumesABatchAnOlderRunnerGaveUpOn(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	if err := setPending(q, &pendingDelivery{BlockID: "blk-main", SessionID: "sess-1", PID: 10, NextLine: 1, Count: 1,
		SentAt: now.Add(-7 * 24 * time.Hour), RetryAfter: now.Add(-7 * 24 * time.Hour), Sends: 3, Alerted: true, Entered: true}); err != nil {
		t.Fatal(err)
	}
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null"}
	fake.onSend = func() { fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}} }
	if n, err := drainInbox(context.Background(), cfg, fake.client()); n != 1 || err != nil || pendingCount(t, q) != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestWatchdogRelaunchesOnlyAfterShellPersists(t *testing.T) {
	fake := &deliveryRex{foreground: `{"pid":9,"name":"zsh","argv0":"-zsh"}`, lastExit: "null"}
	rc := fake.client()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	w := newCoordWatchdog()
	w.now = func() time.Time { return now }
	tab := rex.CreatedWindow{SessionID: "sess-1", WindowID: "win-main", BlockID: "blk-main"}
	if r := w.processDownReason(context.Background(), rc, tab); r != "" {
		t.Fatalf("first sighting: %q, want grace", r)
	}
	now = now.Add(processDownGrace - time.Second)
	if r := w.processDownReason(context.Background(), rc, tab); r != "" {
		t.Fatalf("inside grace: %q", r)
	}
	now = now.Add(2 * time.Second)
	if r := w.processDownReason(context.Background(), rc, tab); r != "exited" {
		t.Fatalf("after grace: %q, want exited", r)
	}
	// An agent in the foreground clears the clock.
	fake.foreground = claudeFG
	if r := w.processDownReason(context.Background(), rc, tab); r != "" {
		t.Fatalf("live agent: %q", r)
	}
}

func TestDrainRetypesABatchThatNeverReachedEnter(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	// A runner died after recording the batch but before Enter; then an unrelated turn ran in the tab.
	if err := setPending(q, &pendingDelivery{BlockID: "blk-main", NextLine: 1, Count: 1, SentAt: now.Add(-time.Minute), Sends: 1}); err != nil {
		t.Fatal(err)
	}
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n",
		status: []rex.ProgramStatusRecord{{State: "done", UpdatedAt: now.Add(-time.Second)}}}
	fake.onSend = func() { fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}} }
	n, err := drainInbox(context.Background(), cfg, fake.client())
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v, want the batch typed again and acked", n, err)
	}
	if len(fake.sends) != 1 || !strings.Contains(fake.sends[0], "[user_reply]") {
		t.Fatalf("sends=%q, want exactly one paste", fake.sends)
	}
	if pendingCount(t, q) != 0 {
		t.Fatal("event still queued")
	}
}

// Every pairing of the agent's own status with a background task's, against what delivery may do with it.
func TestOnlyTheAgentsOwnTurnHoldsTheInbox(t *testing.T) {
	sent := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	own := []struct {
		state, msg  string
		busy, taken bool
	}{
		{"idle", "", false, false},
		{"clear", "", false, false},
		{"error", "no such model", false, false},
		{"done", "", false, true},
		{"working", "", true, true},
		{"working", "Running tests", true, true},
		{"working", "Checking why 1 shell still running", true, true},
		{"working", "1 shell still running for the build", true, true},
		{"working", "1 shell still running", false, false},
		{"working", "12 shells still running", false, false},
		{"blocked", "1 shell still running", true, true},
	}
	for _, o := range own {
		for _, task := range []string{"", "idle", "working", "done", "error", "blocked"} {
			records := []rex.ProgramStatusRecord{{State: o.state, Msg: o.msg, UpdatedAt: sent.Add(time.Second)}}
			if task != "" {
				records = append([]rex.ProgramStatusRecord{{ID: "b1", State: task, Title: "Wait", UpdatedAt: sent.Add(time.Second)}}, records...)
			}
			if got, want := busy(records), o.busy || task == "blocked"; got != want {
				t.Errorf("busy(%s %q, task %q) = %v, want %v", o.state, o.msg, task, got, want)
			}
			if got := takenSince(records, sent); got != o.taken {
				t.Errorf("takenSince(%s %q, task %q) = %v, want %v", o.state, o.msg, task, got, o.taken)
			}
			if takenSince(records, sent.Add(time.Second)) {
				t.Errorf("a status from before the send counts as the batch's turn (%s %q)", o.state, o.msg)
			}
		}
		state, ok := agentStateOf(rex.ProgramStatusEvent{State: o.state, Msg: o.msg})
		if !ok || (o.state != "error" && readyForInbox(state) == o.busy) {
			t.Errorf("the stream and the tab disagree on %s %q: %q", o.state, o.msg, state)
		}
		if _, ok := agentStateOf(rex.ProgramStatusEvent{ID: "b1", State: o.state, Msg: o.msg}); ok {
			t.Errorf("a background task's %s counts as the agent's", o.state)
		}
	}
	// An agent that names every record: they are all its own.
	if named := []rex.ProgramStatusRecord{{ID: "main", State: "working", UpdatedAt: sent.Add(time.Second)}}; !busy(named) || !takenSince(named, sent) {
		t.Error("a working agent with only named records reads as resting")
	}
}

// A resting agent whose timer shell runs on gets its events, and they are acked on the turn they start.
func TestDrainDeliversWhileOnlyAShellRuns(t *testing.T) {
	for name, resting := range map[string]rex.ProgramStatusRecord{
		"shell in the agent's status": {State: "working", Msg: "1 shell still running"},
		"turn done":                   {State: "done"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, q, now := deliveryTestSetup(t)
			resting.UpdatedAt = now.Add(-time.Minute)
			shell := rex.ProgramStatusRecord{ID: "b1", State: "working", Title: "Wait 25 minutes", UpdatedAt: now.Add(-time.Minute)}
			fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n", status: []rex.ProgramStatusRecord{resting, shell}}
			fake.onSend = func() {
				fake.status = []rex.ProgramStatusRecord{{State: "working", Msg: "Reading", UpdatedAt: now.Add(time.Second)}, shell}
			}
			if n, err := drainInbox(context.Background(), cfg, fake.client()); err != nil || n != 1 {
				t.Fatalf("n=%d err=%v, want 1 acked", n, err)
			}
			if len(fake.sends) != 1 || pendingCount(t, q) != 0 {
				t.Fatalf("sends=%q pending=%d", fake.sends, pendingCount(t, q))
			}
		})
	}
}

// A shell that ends after the send changes the resting status without a turn: the batch must stay queued.
func TestAShellEndingDoesNotAckABatch(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{foreground: claudeFG, lastExit: "null", screen: "> \n",
		status: []rex.ProgramStatusRecord{{State: "working", Msg: "2 shells still running", UpdatedAt: now.Add(-time.Minute)}}}
	fake.onSend = func() {
		fake.status = []rex.ProgramStatusRecord{
			{State: "working", Msg: "1 shell still running", UpdatedAt: now.Add(time.Second)},
			{ID: "b1", State: "done", UpdatedAt: now.Add(time.Second)},
		}
	}
	if n, err := drainInbox(context.Background(), cfg, fake.client()); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v, want 0 acked", n, err)
	}
	if pendingCount(t, q) != 1 || getPending(q) == nil {
		t.Fatal("the batch was dropped without a turn")
	}
}

func TestDrainDeliversPastAResumedLimitBanner(t *testing.T) {
	cfg, q, now := deliveryTestSetup(t)
	fake := &deliveryRex{
		foreground: claudeFG, lastExit: "null",
		screen: "You've hit your weekly limit · resets Dec 16 at 2am\n❯\n",
		status: []rex.ProgramStatusRecord{{State: "idle"}},
	}
	if err := withTabLimitBaseline(cfg.StateDir, mainTabSpec(cfg), func(path string) error {
		return state.WriteAtomic(path, tabLimitBaseline{BlockID: "blk-main", LaunchedAt: *now})
	}); err != nil {
		t.Fatal(err)
	}
	fake.onSend = func() { fake.status = []rex.ProgramStatusRecord{{State: "working", UpdatedAt: now.Add(time.Second)}} }
	if n, err := drainInbox(context.Background(), cfg, fake.client()); err != nil || n != 1 || pendingCount(t, q) != 0 {
		t.Fatalf("resumed banner blocked delivery: acked=%d err=%v", n, err)
	}
	if _, err := q.Append(inbox.Event{Kind: "user_reply", ChatID: "fb_1", Summary: "second message"}); err != nil {
		t.Fatal(err)
	}
	fake.status = []rex.ProgramStatusRecord{{State: "idle"}}
	fake.screen = "You've hit your weekly limit · resets Dec 17 at 2am\n❯\n"
	if n, err := drainInbox(context.Background(), cfg, fake.client()); !errors.Is(err, errAgentNotLive) || n != 0 || pendingCount(t, q) != 1 {
		t.Fatalf("fresh banner failed to hold delivery: acked=%d err=%v", n, err)
	}
}
