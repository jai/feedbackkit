package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/issues"
)

// ChatReply is one agent-side message sent to FeedbackKit Worker (`POST /runner/agent`).
type ChatReply struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	At   string `json:"at"`
}

// UserMessage is one message of the sender's, whole, as the Worker handed it over in its claim.
type UserMessage struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	At   string `json:"at"`
	// Attachments says where the message's screenshots and videos were saved.
	Attachments string `json:"attachments,omitempty"`
}

// ChatRecord persists sender routing metadata and both sides of the conversation for one FeedbackKit chat
// so `rex-runner reply` can post incremental replies back to the user's phone/app.
type ChatRecord struct {
	ChatID         string `json:"chat_id"`
	App            string `json:"app"`
	Login          string `json:"login"`
	Repo           string `json:"repo,omitempty"`
	Role           string `json:"role,omitempty"`
	Title          string `json:"title,omitempty"`
	Area           string `json:"area,omitempty"`
	PreferredAgent string `json:"preferred_agent,omitempty"`
	PreferredModel string `json:"preferred_model,omitempty"`
	// Messages is the agent's side only: every post sends all of it to the Worker as the agent's words.
	Messages []ChatReply `json:"messages"`
	// UserMessages is the sender's side, oldest first. It is never posted.
	UserMessages []UserMessage `json:"user_messages,omitempty"`
	// Queued is the IDs of the sender's messages already put in an inbox, the latest maxQueued. The Worker offers a
	// claimed message again when no result came within its lease; one listed here is not queued twice.
	Queued []string `json:"queued,omitempty"`
	// Shipped is the last `shipped` object sent for this chat; every reply resends it, as the Worker replaces the side.
	Shipped json.RawMessage `json:"shipped,omitempty"`
	// Asks is whether the last reply asked the sender a question (`reply --ask`); each reply sets it anew, and a message
	// of the sender's clears it.
	Asks bool `json:"asks,omitempty"`
	// Working and Activity track the last live status pushed to the Worker so poll loops skip no-op updates.
	Working  bool   `json:"working,omitempty"`
	Activity string `json:"activity,omitempty"`
	// ActivityAt is when a live status update last changed Activity; it limits how often builders change it.
	ActivityAt time.Time `json:"activity_at,omitzero"`
	// Triage is the issue tracking decision for the chat (internal/issues). Absent: the chat came before issue
	// tracking was on, and no gate holds it.
	Triage    *issues.Triage `json:"triage,omitempty"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// PutUserMessage keeps one message of the sender's. A message already kept (the same ID) is replaced in place.
func (r *ChatRecord) PutUserMessage(msg UserMessage) {
	for i := range r.UserMessages {
		if msg.ID != "" && r.UserMessages[i].ID == msg.ID {
			r.UserMessages[i] = msg
			return
		}
	}
	r.UserMessages = append(r.UserMessages, msg)
}

// maxQueued is how many queued message IDs a chat keeps: the Worker offers a message again for only 15 minutes.
const maxQueued = 50

// IsQueued says whether the sender's message with this ID was put in an inbox already.
func (r *ChatRecord) IsQueued(id string) bool {
	return id != "" && slices.Contains(r.Queued, id)
}

// MarkQueued notes that the sender's message with this ID is in an inbox.
func (r *ChatRecord) MarkQueued(id string) {
	if id == "" || r.IsQueued(id) {
		return
	}
	r.Queued = append(r.Queued, id)
	if len(r.Queued) > maxQueued {
		r.Queued = r.Queued[len(r.Queued)-maxQueued:]
	}
}

func chatPath(stateDir, chatID string) string {
	return filepath.Join(stateDir, "chats", chatID+".json")
}

func chatLockPath(stateDir, chatID string) string {
	return filepath.Join(stateDir, "chats", chatID+".lock")
}

// WithChatLock acquires an exclusive advisory lock for one chat across concurrent
// goroutines and CLI processes. Not re-entrant.
func WithChatLock(stateDir, chatID string, fn func() error) error {
	lockPath := chatLockPath(stateDir, chatID)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("flock chat %s: %w", chatID, err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// LoadChat reads `<stateDir>/chats/<chatID>.json`.
func LoadChat(stateDir, chatID string) (ChatRecord, error) {
	var rec ChatRecord
	raw, err := os.ReadFile(chatPath(stateDir, chatID))
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, fmt.Errorf("parse chat record %s: %w", chatID, err)
	}
	return rec, nil
}

// SaveChat atomically writes `<stateDir>/chats/<chatID>.json`.
func SaveChat(stateDir string, rec ChatRecord) error {
	rec.UpdatedAt = time.Now().UTC()
	if rec.Messages == nil {
		rec.Messages = []ChatReply{}
	}
	return WriteAtomic(chatPath(stateDir, rec.ChatID), rec)
}

// ListChats reads every chat record in `<stateDir>/chats`. A record that does not parse is skipped.
func ListChats(stateDir string) ([]ChatRecord, error) {
	paths, err := filepath.Glob(filepath.Join(stateDir, "chats", "*.json"))
	if err != nil {
		return nil, err
	}
	out := make([]ChatRecord, 0, len(paths))
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var rec ChatRecord
		if json.Unmarshal(raw, &rec) == nil && rec.ChatID != "" {
			out = append(out, rec)
		}
	}
	return out, nil
}
