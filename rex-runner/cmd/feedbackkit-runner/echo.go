package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func deliverEcho(ctx context.Context, stateDir string, wc *worker.Client, item worker.WorkItem, text string) error {
	echoDir := filepath.Join(stateDir, "echo")
	return state.WithChatLock(echoDir, item.Chat, func() error {
		record, err := state.LoadChat(echoDir, item.Chat)
		if errors.Is(err, os.ErrNotExist) {
			record = state.ChatRecord{ChatID: item.Chat}
		} else if err != nil {
			return failEcho(ctx, wc, item, "Could not read echo history.", err)
		}

		replyID := "echo-" + item.Message
		if !slices.ContainsFunc(record.Messages, func(reply state.ChatReply) bool { return reply.ID == replyID }) {
			record.Messages = append(record.Messages, state.ChatReply{
				ID: replyID, Text: "echo: " + text, At: sentAt(item),
			})
			if len(record.Messages) > worker.AgentMessageLimit {
				record.Messages = record.Messages[len(record.Messages)-worker.AgentMessageLimit:]
			}
			if err := state.SaveChat(echoDir, record); err != nil {
				return fmt.Errorf("save echo reply: %w", err)
			}
		}

		messages := make([]worker.AgentMessage, 0, len(record.Messages))
		for _, reply := range record.Messages {
			messages = append(messages, worker.AgentMessage(reply))
		}
		answer, err := wc.PostAgentAnswer(ctx, worker.AgentSidePayload{
			App: item.App, Login: item.Login, Chat: item.Chat, Messages: messages,
		})
		if answer.StatusCode == http.StatusBadRequest {
			return failEcho(ctx, wc, item, "The Worker rejected the echo reply.", err)
		}
		if err != nil {
			return fmt.Errorf("post echo reply: %w", err)
		}
		if answer.StatusCode == http.StatusNotFound {
			return failEcho(ctx, wc, item, "The chat is gone.", nil)
		}
		if err := wc.PostResult(ctx, item, worker.DeliveryResult{Status: "delivered", How: "echo"}); err != nil {
			return fmt.Errorf("post echo result: %w", err)
		}
		return nil
	})
}

func failEcho(ctx context.Context, wc *worker.Client, item worker.WorkItem, detail string, cause error) error {
	result := worker.DeliveryResult{Status: "failed", How: "echo", Detail: &detail}
	return errors.Join(cause, wc.PostResult(ctx, item, result))
}
