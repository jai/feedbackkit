package inbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// Target identifies which persistent Rex tab's FIFO inbox owns an event.
type Target string

const (
	TargetMain         Target = "main"         // Tab 1: Coordinator Main (inbox.jsonl)
	TargetOrchestrator Target = "orchestrator" // Tab 2: Orchestrator (orchestrator.inbox.jsonl)
)

// Route maps an event kind to its owning inbox target.
// In 2-layer mode (threeLayer=false), every event goes to TargetMain.
// In 3-layer mode (threeLayer=true), Tab 1 (TargetMain) receives only user
// messages and clean orchestrator handbacks while Tab 2 (TargetOrchestrator)
// absorbs delegations and all builder lifecycle chatter.
func Route(threeLayer bool, kind string) Target {
	if !threeLayer {
		return TargetMain
	}
	switch kind {
	case "main_brief", "spawned", "builder_update", "builder_blocked", "reap_notice", "issue_audit":
		return TargetOrchestrator
	default:
		return TargetMain
	}
}

// Event is a serialized message queued for a persistent Rex tab inbox.
// Builders, the orchestrator, and the wake-up loop append Events to a locked
// JSONL file instead of writing directly to a TTY, preventing concurrent collisions.
type Event struct {
	ID                string    `json:"id"`
	Kind              string    `json:"kind"` // new_chat | user_reply | main_brief | orchestrator_report | spawned | builder_update | builder_blocked | reap_notice | issue_audit
	ChatID            string    `json:"chat_id,omitempty"`
	App               string    `json:"app,omitempty"`
	Repo              string    `json:"repo,omitempty"`
	Status            string    `json:"status,omitempty"`
	Summary           string    `json:"summary"`
	PR                string    `json:"pr,omitempty"`
	RunDir            string    `json:"run_dir,omitempty"`
	RexWindow         string    `json:"rex_window,omitempty"`
	RequestedAgent    string    `json:"requested_agent,omitempty"`
	RequestedModel    string    `json:"requested_model,omitempty"`
	OverriddenByAgent bool      `json:"overridden_by_agent,omitempty"`
	OverrideReason    string    `json:"override_reason,omitempty"`
	CreatedAt         time.Time `json:"created_at"`

	// Attachments is what the sender attached, saved on this Mac: each file's path, and how to look at a video.
	Attachments string `json:"attachments,omitempty"`

	// Message is the sender's whole text when Summary only has its start, line breaks kept. A text too long to type
	// into a tab is in MessageFile instead, and MessageChars is its length.
	Message      string `json:"message,omitempty"`
	MessageFile  string `json:"message_file,omitempty"`
	MessageChars int    `json:"message_chars,omitempty"`
}

// cursorFile counts events from the queue's start, across compactions: AckedLines are acked, and the first Compacted
// of them are no longer in the log. A line count from before a compaction still names the same events. FirstKept is
// the ID of the first event the last compaction kept: in a log the compaction did not get to rewrite (a crash between
// the cursor and the log), the events before it count as compacted.
type cursorFile struct {
	AckedLines int       `json:"acked_lines"`
	Compacted  int       `json:"compacted,omitempty"`
	FirstKept  string    `json:"first_kept,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// entry is one event of the log and its line as written.
type entry struct {
	ev  Event
	raw []byte
}

func events(entries []entry) []Event {
	out := make([]Event, len(entries))
	for i, e := range entries {
		out[i] = e.ev
	}
	return out
}

// keepAcked is how many acked events a compaction keeps, for Recent.
const keepAcked = 20

// Queue manages an append-only FIFO JSONL inbox with an atomic ack cursor. Each append is synced to disk and starts
// on a line of its own; once every event is acked, the log keeps only the last keepAcked.
type Queue struct {
	Dir    string
	Prefix string
}

func New(dir string) *Queue {
	return &Queue{Dir: dir}
}

// ForTarget returns the Queue for the given persistent tab target.
// TargetMain uses the legacy inbox.jsonl / inbox.cursor.json / inbox.lock names;
// TargetOrchestrator uses separate orchestrator.inbox.* files so the two layers
// never share locks or cursors.
func ForTarget(dir string, target Target) *Queue {
	if target == TargetOrchestrator {
		return &Queue{Dir: dir, Prefix: "orchestrator."}
	}
	return &Queue{Dir: dir}
}

func (q *Queue) logPath() string    { return filepath.Join(q.Dir, q.Prefix+"inbox.jsonl") }
func (q *Queue) cursorPath() string { return filepath.Join(q.Dir, q.Prefix+"inbox.cursor.json") }
func (q *Queue) lockPath() string   { return filepath.Join(q.Dir, q.Prefix+"inbox.lock") }

func (q *Queue) withLock(fn func() error) error {
	if err := os.MkdirAll(q.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(q.lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("flock inbox: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// Append adds one event atomically to inbox.jsonl.
func (q *Queue) Append(ev Event) (Event, error) {
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("ev-%d", ev.CreatedAt.UnixNano())
	}
	err := q.withLock(func() error {
		raw, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		f, err := os.OpenFile(q.logPath(), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		// A last line cut short (power lost mid-append) is ended first, so only it is skipped, not this event too.
		if info, err := f.Stat(); err != nil {
			return err
		} else if info.Size() > 0 {
			last := make([]byte, 1)
			if _, err := f.ReadAt(last, info.Size()-1); err != nil {
				return err
			}
			if last[0] != '\n' {
				raw = append([]byte{'\n'}, raw...)
			}
		}
		if _, err := f.Write(raw); err != nil {
			return err
		}
		return f.Sync()
	})
	return ev, err
}

// Pending returns all unacknowledged events and the next cursor line count.
func (q *Queue) Pending() ([]Event, int, error) {
	var pending []Event
	var total int
	err := q.withLock(func() error {
		c, all, err := q.readLocked()
		if err != nil {
			return err
		}
		total = c.Compacted + len(all)
		if acked := c.AckedLines - c.Compacted; acked < len(all) {
			pending = events(all[max(acked, 0):])
		}
		return nil
	})
	return pending, total, err
}

// Recent returns up to limit most recent events in inbox.jsonl.
func (q *Queue) Recent(limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 20
	}
	var out []Event
	err := q.withLock(func() error {
		_, all, err := q.readLocked()
		if err != nil {
			return err
		}
		if len(all) > limit {
			all = all[len(all)-limit:]
		}
		out = events(all)
		return nil
	})
	return out, err
}

// Ack advances the cursor to at least nextLine. When that acks every event in the log, the log is compacted to the
// last keepAcked events.
func (q *Queue) Ack(nextLine int) error {
	return q.withLock(func() error {
		c, all, err := q.readLocked()
		if err != nil {
			return err
		}
		if nextLine <= c.AckedLines {
			return nil
		}
		c.AckedLines = nextLine
		c.UpdatedAt = time.Now().UTC()
		drop := len(all) - keepAcked
		if c.AckedLines < c.Compacted+len(all) || drop <= 0 {
			return writeSynced(q.cursorPath(), c)
		}
		// The cursor first, naming the first event kept: a crash before the log is rewritten leaves the old log, read
		// from that event on, so nothing is delivered again or skipped.
		c.Compacted += drop
		c.FirstKept = all[drop].ev.ID
		if err := writeSynced(q.cursorPath(), c); err != nil {
			return err
		}
		var log []byte
		for _, e := range all[drop:] {
			log = append(append(log, e.raw...), '\n')
		}
		return writeFileSynced(q.logPath(), log)
	})
}

// readLocked reads the cursor and the log's events from the cursor's first kept event on.
func (q *Queue) readLocked() (cursorFile, []entry, error) {
	c := q.readCursorLocked()
	all, err := q.readAllLocked()
	if err != nil || c.FirstKept == "" {
		return c, all, err
	}
	for i, e := range all {
		if e.ev.ID == c.FirstKept {
			return c, all[i:], nil
		}
	}
	return c, all, nil
}

func (q *Queue) readCursorLocked() cursorFile {
	raw, err := os.ReadFile(q.cursorPath())
	if err != nil {
		return cursorFile{}
	}
	var c cursorFile
	if err := json.Unmarshal(raw, &c); err != nil || c.AckedLines < 0 || c.Compacted < 0 || c.Compacted > c.AckedLines {
		return cursorFile{}
	}
	return c
}

func writeSynced(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSynced(path, append(raw, '\n'))
}

// writeFileSynced replaces path with data: written and synced to a temporary file, renamed over path, and the
// directory synced, so after a crash path holds either all of the old data or all of the new.
func writeFileSynced(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (q *Queue) readAllLocked() ([]entry, error) {
	f, err := os.Open(q.logPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			// Skip malformed lines rather than deadlocking the inbox.
			continue
		}
		out = append(out, entry{ev: ev, raw: bytes.Clone(line)})
	}
	return out, sc.Err()
}

// writeMessage renders the sender's whole text, or where it is. Each line is marked, so no line of a message reads as
// another event of the batch.
func writeMessage(b *strings.Builder, ev Event) {
	if ev.MessageFile != "" {
		fmt.Fprintf(b, "   the line above is only the start; read the full message (%d characters) before acting: %s\n", ev.MessageChars, ev.MessageFile)
		return
	}
	if ev.Message == "" {
		return
	}
	b.WriteString("   full message:\n")
	for line := range strings.SplitSeq(typeable(ev.Message), "\n") {
		fmt.Fprintf(b, "   | %s\n", line)
	}
}

// typeable is text a batch can type into a terminal: control characters, which the terminal would act on, are dropped.
func typeable(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", "    ").Replace(text)
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}

// FormatBatch renders queued events into a compact prompt block for Tab 1 (main).
func FormatBatch(events []Event) string {
	return FormatBatchFor(TargetMain, events)
}

// FormatBatchFor renders queued events into a compact prompt block labeled for target.
func FormatBatchFor(target Target, events []Event) string {
	var b strings.Builder
	if target == TargetOrchestrator {
		fmt.Fprintf(&b, "[feedbackkit-runner orchestrator inbox: %d event(s)]\n", len(events))
	} else {
		fmt.Fprintf(&b, "[feedbackkit-runner inbox: %d event(s)]\n", len(events))
	}
	for i, ev := range events {
		fmt.Fprintf(&b, "%d. [%s]", i+1, ev.Kind)
		if ev.ChatID != "" {
			fmt.Fprintf(&b, " chat=%s", ev.ChatID)
		}
		if ev.App != "" {
			fmt.Fprintf(&b, " app=%s", ev.App)
		}
		if ev.Repo != "" {
			fmt.Fprintf(&b, " repo=%s", ev.Repo)
		}
		if ev.Status != "" {
			fmt.Fprintf(&b, " status=%s", ev.Status)
		}
		if ev.RexWindow != "" {
			fmt.Fprintf(&b, " tab=%s", ev.RexWindow)
		}
		if ev.PR != "" {
			fmt.Fprintf(&b, " pr=%s", ev.PR)
		}
		if ev.RequestedAgent != "" {
			fmt.Fprintf(&b, " requested_agent=%s", ev.RequestedAgent)
		}
		if ev.RequestedModel != "" {
			fmt.Fprintf(&b, " requested_model=%s", ev.RequestedModel)
		}
		if ev.OverriddenByAgent {
			fmt.Fprintf(&b, " overridden_by_agent=true")
		}
		b.WriteString("\n")
		if ev.OverrideReason != "" {
			fmt.Fprintf(&b, "   override_reason: %s\n", strings.TrimSpace(ev.OverrideReason))
		}
		if ev.Summary != "" {
			fmt.Fprintf(&b, "   %s\n", strings.TrimSpace(ev.Summary))
		}
		writeMessage(&b, ev)
		if ev.Attachments != "" {
			fmt.Fprintf(&b, "   attached: %s\n", strings.TrimSpace(ev.Attachments))
		}
		if ev.RunDir != "" {
			fmt.Fprintf(&b, "   dir: %s\n", ev.RunDir)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
