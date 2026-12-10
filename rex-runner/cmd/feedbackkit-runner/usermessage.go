package main

import (
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jai/feedbackkit/rex-runner/internal/media"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

const (
	// excerptBytes is how much of a message an event's summary line shows.
	excerptBytes = 240
	// inlineMessageChars is the longest message an event types into the tab whole; a longer one goes to a file.
	inlineMessageChars = 4000
)

// fullMessage is a message's whole text as an event carries it: Text, or File for a long one. Zero when the summary
// line already has all of it.
type fullMessage struct {
	Text  string
	File  string
	Chars int
}

// messageForEvent answers the start of a message for the event's summary line and, when that is not all of it, the
// whole text. A long text is written to a file in folder, beside the message's attachments; when that fails the event
// carries the text itself, however long.
func messageForEvent(folder, messageID, text string) (excerpt string, full fullMessage) {
	excerpt = truncate(text, excerptBytes)
	if excerpt == strings.TrimSpace(text) {
		return excerpt, fullMessage{}
	}
	chars := utf8.RuneCountInString(text)
	if chars <= inlineMessageChars {
		return excerpt, fullMessage{Text: text, Chars: chars}
	}
	path, err := media.SaveText(folder, messageID, text)
	if err != nil {
		log.Printf("save long message %s: %v", messageID, err)
		return excerpt, fullMessage{Text: text, Chars: chars}
	}
	return excerpt, fullMessage{File: path, Chars: chars}
}

// sentAt is when the sender sent a message; now when the Worker did not say.
func sentAt(item worker.WorkItem) string {
	at := time.Now()
	if item.At > 0 {
		at = time.UnixMilli(item.At)
	}
	return at.UTC().Format(time.RFC3339)
}

// keepAttachments adds where a kept message's attachments were saved to the chat's record.
func keepAttachments(stateDir, chatID string, msg state.UserMessage) error {
	return state.WithChatLock(stateDir, chatID, func() error {
		rec, err := state.LoadChat(stateDir, chatID)
		if err != nil {
			return err
		}
		rec.PutUserMessage(msg)
		return state.SaveChat(stateDir, rec)
	})
}
