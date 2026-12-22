package rex

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestDraftReadsOnlyWhatAPersonTyped(t *testing.T) {
	const rule = `<div style="display: inline;color: rgb(136, 136, 136);">&#9472;&#9472;&#9472;</div>`
	const history = "&#10095; an earlier message\n  its answer\n"
	for name, tc := range map[string]struct {
		html, want string
		err        error
	}{
		"empty Claude box":          {"<div>" + history + rule + "\n&#10095;&#160;\n" + rule + "\n  bypass permissions on</div>", "", nil},
		"draft":                     {"<div>" + rule + "\n&#10095; hold on\n" + rule + "</div>", "hold on", nil},
		"draft below an empty line": {"<div>" + rule + "\n&#10095;&#160;\n  second line\n" + rule + "</div>", "second line", nil},
		"faint placeholder":         {`&#10095; <div style="opacity: 0.5;">Try "fix it"</div>` + "\n" + rule, "", nil},
		"cursor on a placeholder":   {`&#10095; <div style="filter: invert(100%);">T</div><div style="opacity: 0.5;">ry it</div>` + "\n" + rule, "", nil},
		"cursor after one letter":   {`&#10095; y<div style="filter: invert(100%);"> </div>` + "\n" + rule, "y", nil},
		"text after a faint part":   {`&#10095; <div style="opacity: 0.5;">hint</div>typed` + "\n" + rule, "typed", nil},
		"empty Codex box":           {`&#8250; <div style="opacity: 0.5;">Ask Codex anything</div>`, "", nil},
		"empty Antigravity box":     {rule + "\n&gt; \n" + rule, "", nil},
		"no box":                    {"Loading\n", "", ErrNoInputBox},
	} {
		c := &Client{Bin: "rex", Exec: func(context.Context, []byte, string, ...string) ([]byte, error) { return []byte(tc.html), nil }}
		if got, err := c.Draft(context.Background(), "s", "b"); got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: %q, %v; want %q, %v", name, got, err, tc.want, tc.err)
		}
	}
}

func TestPasteCannotPressKeys(t *testing.T) {
	var sent struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
		Event     struct {
			Type    string `json:"type"`
			Payload struct {
				Text string `json:"text"`
			} `json:"payload"`
		} `json:"event"`
	}
	c := &Client{Bin: "rex", Exec: func(_ context.Context, in []byte, _ string, _ ...string) ([]byte, error) {
		return nil, json.Unmarshal(in, &sent)
	}}
	if err := c.Paste(context.Background(), "s", "b", "one\ntwo\r\x1b[201~\x03 <ok>"); err != nil {
		t.Fatal(err)
	}
	if sent.SessionID != "s" || sent.BlockID != "b" || sent.Event.Type != "paste" || sent.Event.Payload.Text != "one\ntwo[201~ <ok>" {
		t.Fatalf("unexpected paste: %+v", sent)
	}
}
