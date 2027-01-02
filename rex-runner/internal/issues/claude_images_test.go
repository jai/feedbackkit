package issues

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const (
	jpegHead = "\xff\xd8\xff\xe0\x00\x10JFIF\x00"
	pngHead  = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
)

// jai/prhub#220: the Claude judge sends each screenshot as an image block of its one stream-json message.
func TestPrhub220ClaudeJudgeSendsScreenshotsAsImageBlocks(t *testing.T) {
	dir := t.TempDir()
	shot := filepath.Join(dir, "m_1-1.jpg")
	if err := os.WriteFile(shot, []byte(jpegHead), 0o644); err != nil {
		t.Fatal(err)
	}
	got := filepath.Join(dir, "stdin.json")
	bin := fakeBin(t, "claude", `cat > '`+got+`'
echo '{"type":"system","subtype":"init"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"request\",\"confidence\":0.7,\"fields\":{}}","usage":{"input_tokens":3,"cache_creation_input_tokens":10,"cache_read_input_tokens":20,"output_tokens":5},"total_cost_usd":0.01}'
`)
	var used Usage
	judge := ClaudeJudge{Bin: bin, OnUsage: func(u Usage) { used = u }}
	c, err := Classify(context.Background(), judge, Report{Text: "tapped Approve", App: "reviewer", Images: []string{shot}})
	if err != nil || c.Kind != KindRequest {
		t.Fatal(c, err)
	}
	if used.AllInput() != 33 || used.OutputTokens != 5 || used.CostUSD != 0.01 {
		t.Fatalf("usage %+v", used)
	}
	raw, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("stdin is not one stream-json message: %v\n%s", err, raw)
	}
	content := msg.Message.Content
	if msg.Type != "user" || msg.Message.Role != "user" || len(content) != 2 || content[0].Type != "text" {
		t.Fatalf("%s", raw)
	}
	img := content[1]
	if img.Type != "image" || img.Source.Type != "base64" || img.Source.MediaType != "image/jpeg" || img.Source.Data != base64.StdEncoding.EncodeToString([]byte(jpegHead)) {
		t.Fatalf("image block %+v", img)
	}
}

func TestClaudeJudgeNamesAnErrorResult(t *testing.T) {
	bin := fakeBin(t, "claude", `cat >/dev/null
printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"Claude AI usage limit reached|1767225600"}'
`)
	if _, err := (ClaudeJudge{Bin: bin}).Ask(context.Background(), "x"); err == nil || err.Error()[:20] != "claude: usage limit " {
		t.Fatal(err)
	}
}

// The app's declared type names the saved file; the bytes name the media type the judge is told.
func TestPrhub220ClaudeJudgeNamesAScreenshotsTypeFromItsBytes(t *testing.T) {
	dir := t.TempDir()
	mislabeled := filepath.Join(dir, "m_1-1.jpg")
	if err := os.WriteFile(mislabeled, []byte(pngHead), 0o644); err != nil {
		t.Fatal(err)
	}
	line, err := claudeInput("p", []string{mislabeled, filepath.Join(dir, "gone.png")})
	if err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Message struct {
			Content []struct {
				Source struct {
					MediaType string `json:"media_type"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &msg); err != nil || len(msg.Message.Content) != 2 || msg.Message.Content[1].Source.MediaType != "image/png" {
		t.Fatalf("%v %s", err, line)
	}
}

// Stream endings that carry no answer, and a failed exit after one.
func TestClaudeJudgeStreamEdgeCases(t *testing.T) {
	for name, tc := range map[string]struct{ script, want string }{
		"exit 0, stream cut before its result": {`cat >/dev/null
printf '%s\n' '{"type":"system","subtype":"init"}' '{"type":"assistant","message":{"content":[{"type":"text","text":"{\"kind\":"}]}}' '{"type":"res'
`, "claude: empty answer"},
		"exit 0, plain text from an older CLI": {`cat >/dev/null
printf '%s\n' '{"kind":"request","confidence":0.9,"fields":{}}'
`, "claude: empty answer"},
		"a failed exit after a success result": {`cat >/dev/null
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"kind\":\"request\"}"}'
exit 3
`, "claude: exit status 3"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := (ClaudeJudge{Bin: fakeBin(t, "claude", tc.script)}).Ask(context.Background(), "x")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}
