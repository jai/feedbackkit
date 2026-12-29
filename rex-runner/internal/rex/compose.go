package rex

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ErrNoInputBox means the screen shows no agent input box, for example because a menu covers it.
var ErrNoInputBox = errors.New("no agent input box on screen")

var (
	htmlTag     = regexp.MustCompile(`<[^>]*>`)
	faintStyle  = regexp.MustCompile(`opacity:\s*0?\.\d`)
	cursorStyle = regexp.MustCompile(`filter:\s*invert\(`)
	// pasteUnsafe are control characters, which could end the paste early or act as keys. A newline is kept.
	pasteUnsafe = regexp.MustCompile(`[\x00-\x09\x0b-\x1f\x7f]`)
)

// promptMarks start the input box line of Claude Code, Codex and Antigravity.
var promptMarks = []string{"❯", "›", ">"}

// Draft returns the unsent text in the agent's input box, without its faint placeholder. It always reads the live
// screen.
func (c *Client) Draft(ctx context.Context, sessionID, blockID string) (string, error) {
	styled, err := c.Exec(ctx, nil, c.Bin, "capture", "-s", sessionID, "-b", blockID, "--trim", "--format", "html")
	if err != nil {
		return "", err
	}
	return draftOn(typedText(string(styled)))
}

// Paste puts text in the agent's input box as one paste and submits nothing.
func (c *Client) Paste(ctx context.Context, sessionID, blockID, text string) error {
	type payload struct {
		Text string `json:"text"`
	}
	type event struct {
		Type    string  `json:"type"`
		Payload payload `json:"payload"`
	}
	raw, err := json.Marshal(struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
		Event     event  `json:"event"`
	}{sessionID, blockID, event{"paste", payload{pasteUnsafe.ReplaceAllString(text, "")}}})
	if err != nil {
		return err
	}
	_, err = c.Exec(ctx, raw, c.Bin, "api", "call", "-s", sessionID, "block.event", "-")
	return err
}

// PressEnter submits what is in the agent's input box.
func (c *Client) PressEnter(ctx context.Context, sessionID, blockID string) error {
	_, err := c.Exec(ctx, nil, c.Bin, "send-key", "-s", sessionID, "-b", blockID, "enter")
	return err
}

// CheckExitDraft checks the parsed composer, excluding slash-menu suggestions.
func (c *Client) CheckExitDraft(ctx context.Context, sessionID, blockID string) error {
	draft, err := c.Draft(ctx, sessionID, blockID)
	if err != nil || draft != "/exit" {
		return errors.New("cannot confirm pasted /exit")
	}
	return nil
}

// UndoExit removes only our own unsubmitted command from the same agent.
func (c *Client) UndoExit(ctx context.Context, sessionID, blockID string, pid int) error {
	proc, err := c.BlockProcess(ctx, sessionID, blockID)
	if err != nil || proc == nil || proc.Foreground == nil || proc.Foreground.PID != pid {
		return errors.New("foreground changed, cannot safely undo /exit")
	}
	draft, err := c.Draft(ctx, sessionID, blockID)
	if err != nil {
		return err
	}
	if draft == "" {
		return nil
	}
	if draft != "/exit" {
		return errors.New("draft changed, cannot safely undo /exit")
	}
	_, err = c.Exec(ctx, nil, c.Bin, "send-key", "-s", sessionID, "-b", blockID,
		"backspace", "backspace", "backspace", "backspace", "backspace")
	if err != nil {
		return err
	}
	draft, err = c.Draft(ctx, sessionID, blockID)
	if err != nil || draft != "" {
		return errors.New("could not confirm empty input after undoing /exit")
	}
	return nil
}

// draftOn finds the lowest input box on a screen and returns its text.
func draftOn(screen string) (string, error) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		for _, mark := range promptMarks {
			first, ok := strings.CutPrefix(lines[i], mark)
			if !ok {
				continue
			}
			// A box with a rule below it can hold more lines.
			box := []string{first}
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(lines[j], "─") {
					box = append(box, lines[i+1:j]...)
					break
				}
			}
			return strings.TrimSpace(strings.Join(box, "\n")), nil
		}
	}
	return "", ErrNoInputBox
}

// typedText is the text of a Rex HTML capture without its faint parts: placeholders and suggestions. A cursor on a
// placeholder's first letter shows that letter in full, so it goes too.
func typedText(styled string) string {
	type run struct {
		text          string
		faint, cursor bool
	}
	var runs []run
	var open []run // the style of each open tag, with its parents' style
	style := run{}
	add := func(s string) {
		if s != "" {
			runs = append(runs, run{html.UnescapeString(s), style.faint, style.cursor})
		}
	}
	at := 0
	for _, tag := range htmlTag.FindAllStringIndex(styled, -1) {
		add(styled[at:tag[0]])
		body := styled[tag[0]:tag[1]]
		at = tag[1]
		if !strings.HasPrefix(body, "</") {
			open = append(open, style)
			style.faint = style.faint || faintStyle.MatchString(body)
			style.cursor = style.cursor || cursorStyle.MatchString(body)
		} else if len(open) > 0 {
			style, open = open[len(open)-1], open[:len(open)-1]
		}
	}
	add(styled[at:])
	var out strings.Builder
	for i, r := range runs {
		onPlaceholder := r.cursor && utf8.RuneCountInString(r.text) == 1 && i+1 < len(runs) && runs[i+1].faint
		if !r.faint && !onPlaceholder {
			out.WriteString(r.text)
		}
	}
	return out.String()
}
