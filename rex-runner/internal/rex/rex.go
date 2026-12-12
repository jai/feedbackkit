package rex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Session is one entry from `rex ls --json`.
type Session struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// Window is one entry from `rex window ls --json`.
type Window struct {
	WindowID       string `json:"window_id"`
	Label          string `json:"label"`
	FocusedBlockID string `json:"focused_block_id"`
	Layers         []struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	} `json:"layers"`
}

// CreatedWindow holds IDs returned by `rex window new --json` or `rex new --json`.
type CreatedWindow struct {
	SessionID string
	WindowID  string
	BlockID   string
}

// ProgramStatusEvent represents a Rex OSC 7501 `program_status_changed` event.
type ProgramStatusEvent struct {
	BlockID   string
	ID        string // empty: the program's own status; else one background task's
	State     string // idle | working | done | blocked | error | clear
	Kind      string // permission | question | auth
	App       string
	Title     string
	Msg       string
	UpdatedAt time.Time
}

// ProgramStatusRecord is one OSC 7501 record returned by `rex block call program_status`.
type ProgramStatusRecord struct {
	ID           string    `json:"id,omitempty"`
	State        string    `json:"state"`
	Kind         string    `json:"kind,omitempty"`
	App          string    `json:"app,omitempty"`
	EffectiveApp string    `json:"effective_app,omitempty"`
	Title        string    `json:"title,omitempty"`
	Msg          string    `json:"msg,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// BlockExitInfo describes how a terminal block's child process exited.
type BlockExitInfo struct {
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
}

// BlockForeground is the program in the foreground of a terminal block.
type BlockForeground struct {
	PID   int    `json:"pid"`
	Name  string `json:"name"`
	Argv0 string `json:"argv0"`
	Path  string `json:"path"`
}

// BlockProcessInfo is returned by `rex block call process`.
type BlockProcessInfo struct {
	Foreground *BlockForeground `json:"foreground"`
	LastExit   *BlockExitInfo   `json:"last_exit"`
}

// shellNames are the shells a Rex pane falls back to when its agent is gone (after a reboot or an exit).
var shellNames = map[string]bool{
	"zsh": true, "bash": true, "sh": true, "fish": true, "dash": true, "ksh": true, "tcsh": true, "csh": true,
	"nu": true, "login": true,
}

// IsShell reports whether the foreground program is a login or interactive shell.
func (f *BlockForeground) IsShell() bool {
	if f == nil {
		return false
	}
	for _, n := range []string{f.Name, filepath.Base(f.Argv0)} {
		if shellNames[strings.TrimPrefix(n, "-")] {
			return true
		}
	}
	return false
}

// Is reports whether the foreground program is one of names (matched on the process name, argv[0] and path).
func (f *BlockForeground) Is(names ...string) bool {
	if f == nil {
		return false
	}
	for _, n := range names {
		if f.Name == n || filepath.Base(f.Argv0) == n || filepath.Base(f.Path) == n {
			return true
		}
	}
	return false
}

// ExecFunc abstracts command execution for deterministic tests.
type ExecFunc func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)

// Client wraps the local `rex` CLI.
type Client struct {
	Bin  string
	Exec ExecFunc
}

func NewClient(bin string) *Client {
	if bin == "" {
		bin = "rex"
	}
	return &Client{Bin: bin, Exec: defaultExec}
}

func defaultExec(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

func (c *Client) ListSessions(ctx context.Context) ([]Session, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "ls", "--json")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Sessions []Session `json:"sessions"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("parse rex ls: %w", err)
	}
	return resp.Sessions, nil
}

func (c *Client) FindSessionByLabel(ctx context.Context, label string) (*Session, error) {
	sessions, err := c.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range sessions {
		if sessions[i].Label == label {
			return &sessions[i], nil
		}
	}
	return nil, nil
}

// RenameSession sets a session's label.
func (c *Client) RenameSession(ctx context.Context, sessionID, label string) error {
	_, err := c.Exec(ctx, nil, c.Bin, "session", "rename", sessionID, label)
	return err
}

func (c *Client) NewSession(ctx context.Context, label, windowLabel, cwd string, command []string) (CreatedWindow, error) {
	args := []string{"new", label, "--window", windowLabel, "--keep-open", "--json"}
	if cwd != "" {
		args = append(args, "-c", cwd)
	}
	if len(command) > 0 {
		args = append(args, "--")
		args = append(args, command...)
	}
	out, err := c.Exec(ctx, nil, c.Bin, args...)
	if err != nil {
		return CreatedWindow{}, err
	}
	var resp struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			WindowID string   `json:"window_id"`
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return CreatedWindow{}, fmt.Errorf("parse rex new: %w", err)
	}
	res := CreatedWindow{SessionID: resp.SessionID}
	if len(resp.InitialWindows) > 0 {
		res.WindowID = resp.InitialWindows[0].WindowID
		if len(resp.InitialWindows[0].BlockIDs) > 0 {
			res.BlockID = resp.InitialWindows[0].BlockIDs[0]
		}
	}
	return res, nil
}

func (c *Client) ListWindows(ctx context.Context, sessionID string) ([]Window, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "window", "ls", "-s", sessionID, "--json")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Windows []Window `json:"windows"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("parse rex window ls: %w", err)
	}
	return resp.Windows, nil
}

func (c *Client) NewWindow(ctx context.Context, sessionID, label, cwd string, focus bool, command []string) (CreatedWindow, error) {
	args := []string{"window", "new", "-s", sessionID, label, "--keep-open", "--json"}
	if !focus {
		args = append(args, "--focus=false")
	}
	if cwd != "" {
		args = append(args, "-c", cwd)
	}
	if len(command) > 0 {
		args = append(args, "--")
		args = append(args, command...)
	}
	out, err := c.Exec(ctx, nil, c.Bin, args...)
	if err != nil {
		return CreatedWindow{}, err
	}
	var resp struct {
		WindowID string   `json:"window_id"`
		BlockID  string   `json:"block_id"`
		BlockIDs []string `json:"block_ids"`
		Window   *struct {
			WindowID       string `json:"window_id"`
			FocusedBlockID string `json:"focused_block_id"`
		} `json:"window"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return CreatedWindow{}, fmt.Errorf("parse rex window new: %w", err)
	}
	res := CreatedWindow{SessionID: sessionID, WindowID: resp.WindowID, BlockID: resp.BlockID}
	if res.WindowID == "" && resp.Window != nil {
		res.WindowID = resp.Window.WindowID
	}
	if res.BlockID == "" && len(resp.BlockIDs) > 0 {
		res.BlockID = resp.BlockIDs[0]
	}
	if res.BlockID == "" && resp.Window != nil {
		res.BlockID = resp.Window.FocusedBlockID
	}
	return res, nil
}

func (c *Client) CloseWindow(ctx context.Context, sessionID, windowID string) error {
	_, err := c.Exec(ctx, nil, c.Bin, "window", "close", "-s", sessionID, windowID)
	return err
}

// SendPrompt types text into a Rex block and presses Enter to submit it.
func (c *Client) SendPrompt(ctx context.Context, sessionID, blockID, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("empty prompt text")
	}
	if _, err := c.Exec(ctx, []byte(text), c.Bin, "send", "-s", sessionID, "-b", blockID); err != nil {
		return err
	}
	_, err := c.Exec(ctx, nil, c.Bin, "send-key", "-s", sessionID, "-b", blockID, "enter")
	return err
}

// SendText types text into a Rex block without pressing Enter.
func (c *Client) SendText(ctx context.Context, sessionID, blockID, text string) error {
	_, err := c.Exec(ctx, []byte(text), c.Bin, "send", "-s", sessionID, "-b", blockID)
	return err
}

// SendKey sends one named key (e.g. "escape", "enter") to a Rex block.
func (c *Client) SendKey(ctx context.Context, sessionID, blockID, key string) error {
	_, err := c.Exec(ctx, nil, c.Bin, "send-key", "-s", sessionID, "-b", blockID, key)
	return err
}

// Capture returns the trimmed visible screen/scrollback text of one Rex terminal block.
func (c *Client) Capture(ctx context.Context, sessionID, blockID string) (string, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "capture", "-s", sessionID, "-b", blockID, "--trim")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// ProgramStatus queries a terminal block's current OSC 7501 records via `rex block call program_status`.
func (c *Client) ProgramStatus(ctx context.Context, sessionID, blockID string) ([]ProgramStatusRecord, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "block", "call", "-s", sessionID, "-b", blockID, "program_status")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Records []ProgramStatusRecord `json:"records"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("parse rex program_status: %w", err)
	}
	return resp.Records, nil
}

// ProgramResumeRecord is the part of a Rex SessionStart resume record needed to identify the current thread.
type ProgramResumeRecord struct {
	Program string   `json:"program"`
	Command []string `json:"command"`
	Chosen  bool     `json:"chosen"`
	Trusted bool     `json:"trusted"`
}

func (c *Client) ProgramResumeRecords(ctx context.Context, sessionID, blockID string) ([]ProgramResumeRecord, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "block", "call", "-s", sessionID, "-b", blockID, "program_resume_records")
	if err != nil {
		// This CLI method can return secret-bearing resume commands. Never surface raw output.
		return nil, errors.New("could not read Rex program resume records")
	}
	var response struct {
		Records []ProgramResumeRecord `json:"records"`
	}
	if err := json.Unmarshal(out, &response); err != nil {
		return nil, errors.New("could not parse Rex program resume records")
	}
	return response.Records, nil
}

// BlockTitle queries a terminal block's OSC title via `rex block call title`.
func (c *Client) BlockTitle(ctx context.Context, sessionID, blockID string) (string, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "block", "call", "-s", sessionID, "-b", blockID, "title")
	if err != nil {
		return "", err
	}
	var resp struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("parse rex title: %w", err)
	}
	return resp.Title, nil
}

// BlockProcess queries a terminal block's child exit status via `rex block call process`.
func (c *Client) BlockProcess(ctx context.Context, sessionID, blockID string) (*BlockProcessInfo, error) {
	out, err := c.Exec(ctx, nil, c.Bin, "block", "call", "-s", sessionID, "-b", blockID, "process")
	if err != nil {
		return nil, err
	}
	var resp BlockProcessInfo
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("parse rex process: %w", err)
	}
	return &resp, nil
}

// FindBlockRunning returns a block of a Rex session whose live foreground process names token on its command line (a
// session ID), or "" when none does. A block whose program exited is passed over.
func (c *Client) FindBlockRunning(ctx context.Context, sessionID, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	out, err := c.Exec(ctx, nil, c.Bin, "block", "ls", "-s", sessionID, "--json")
	if err != nil {
		return "", err
	}
	var listed struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return "", fmt.Errorf("parse rex block ls: %w", err)
	}
	for _, b := range listed.Blocks {
		proc, err := c.BlockProcess(ctx, sessionID, b.BlockID)
		if err != nil || proc == nil || proc.Foreground == nil || proc.Foreground.PID <= 0 || proc.LastExit != nil {
			continue
		}
		cmd, err := c.Exec(ctx, nil, "/bin/ps", "-o", "command=", "-p", strconv.Itoa(proc.Foreground.PID))
		if err == nil && strings.Contains(string(cmd), token) {
			return b.BlockID, nil
		}
	}
	return "", nil
}

// IsBlockNotFound reports whether a Rex CLI error indicates the target block or window no longer exists.
func IsBlockNotFound(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "not found") || strings.Contains(lower, "no such block")
}

// dialogMarkers are footer hints a terminal program prints while a dialog or menu holds the keyboard. Text typed
// then goes to the dialog, not to the prompt.
var dialogMarkers = []string{"esc not now", "enter to confirm", "esc to cancel", "enter to select"}

// DialogMarker reports the footer hint that shows a dialog or menu is open in a captured screen, or "". Only the
// last few lines count: the same words further up are conversation text.
func DialogMarker(screen string) string {
	var tail []string
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0 && len(tail) < 6; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			tail = append(tail, strings.ToLower(line))
		}
	}
	for _, line := range tail {
		for _, marker := range dialogMarkers {
			if strings.Contains(line, marker) {
				return marker
			}
		}
	}
	return ""
}

// ParseProgramStatusEvent decodes one `rex events --json` line. ok is false for a line that is no program's status.
// Rex wraps a session's events in a `session_event`; a bare event is read too.
func ParseProgramStatusEvent(line []byte) (*ProgramStatusEvent, bool) {
	type blockEvent struct {
		Type    string `json:"type"`
		Payload struct {
			BlockID string `json:"block_id"`
			Name    string `json:"name"`
			Payload struct {
				ID     string              `json:"id"`
				IDs    []string            `json:"ids"` // of the records removed
				Record ProgramStatusRecord `json:"record"`
			} `json:"payload"`
		} `json:"payload"`
	}
	var envelope struct {
		Event   *blockEvent `json:"event"`
		Payload struct {
			Event *blockEvent `json:"event"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		return nil, false
	}
	ev := envelope.Payload.Event
	if ev == nil {
		ev = envelope.Event
	}
	if ev == nil || ev.Type != "block_event" {
		return nil, false
	}
	change := ev.Payload.Payload
	switch ev.Payload.Name {
	case "program_status_changed":
		return &ProgramStatusEvent{
			BlockID:   ev.Payload.BlockID,
			ID:        change.ID,
			State:     change.Record.State,
			Kind:      change.Record.Kind,
			App:       change.Record.App,
			Title:     change.Record.Title,
			Msg:       change.Record.Msg,
			UpdatedAt: change.Record.UpdatedAt,
		}, true
	case "program_status_removed":
		// Only the program's own record (the empty ID) says something of the program; a background task's just ended.
		if slices.Contains(change.IDs, "") {
			return &ProgramStatusEvent{BlockID: ev.Payload.BlockID, State: "clear"}, true
		}
	}
	return nil, false
}

// StreamProgramStatus runs `rex events -s <sessionID> --json` and emits OSC 7501 updates.
func (c *Client) StreamProgramStatus(ctx context.Context, sessionID string, onEvent func(ProgramStatusEvent)) error {
	cmd := exec.CommandContext(ctx, c.Bin, "events", "-s", sessionID, "--json")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		if ev, ok := ParseProgramStatusEvent(sc.Bytes()); ok {
			onEvent(*ev)
		}
	}
	scanErr := sc.Err()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanErr != nil {
		return scanErr
	}
	return waitErr
}

// OnServer scopes Rex calls to another server. Never inspect a remote PID with local ps.
func (c *Client) OnServer(server string) *Client {
	return &Client{Bin: c.Bin, Exec: func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
		if server == "" || name != c.Bin {
			return nil, fmt.Errorf("remote Rex command unavailable")
		}
		return c.Exec(ctx, stdin, name, append([]string{"-S", server}, args...)...)
	}}
}
