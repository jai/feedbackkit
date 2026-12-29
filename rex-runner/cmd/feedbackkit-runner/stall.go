package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const defaultBuilderStallAfter = time.Hour

// Keep watchdog observations separate from run.json. A spinner must not
// change the report timestamp used to authorize cleanup.
type builderProgress struct {
	Screen       [32]byte
	Transcript   transcriptSample
	LastProgress time.Time
	Notified     bool
}

func observeBuilderProgress(ctx context.Context, cfg config.Config, m state.RunManifest, now time.Time, screen string) error {
	if cfg.StateDir == "" || screen == "" {
		return nil
	}
	after := cfg.BuilderStallAfter
	if after <= 0 {
		after = defaultBuilderStallAfter
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", m.Dir, m.Host, m.RexSessionID, m.RexBlockID, m.CreatedAt.UnixNano()))))
	path := filepath.Join(cfg.StateDir, "builder-progress", key+".json")
	sample, err := builderTranscript(ctx, cfg, m)
	if err != nil {
		return err
	}
	fingerprint := sha256.Sum256([]byte(screen))
	return state.WithRunLock(m.Dir, func() error {
		current, err := state.Load(m.Dir)
		if err != nil {
			return err
		}
		if !current.IsWorking() || current.RexBlockID != m.RexBlockID || current.RexSessionID != m.RexSessionID || !current.CreatedAt.Equal(m.CreatedAt) {
			return nil
		}
		var previous builderProgress
		raw, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(raw, &previous); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if previous.LastProgress.IsZero() || now.Before(previous.LastProgress) || previous.Screen != fingerprint || sample.grewSince(previous.Transcript) {
			return state.WriteAtomic(path, builderProgress{Screen: fingerprint, Transcript: sample, LastProgress: now.UTC()})
		}
		if sample != previous.Transcript {
			// Truncation is not progress. Track the new size so the next append counts.
			previous.Transcript = sample
			if err := state.WriteAtomic(path, previous); err != nil {
				return err
			}
		}
		if previous.Notified || now.Sub(previous.LastProgress) < after {
			return nil
		}
		chat := baseFeedbackChatID(m.ChatID)
		if chat == "" {
			chat = m.ChatID
		}
		if rec, err := state.LoadChat(cfg.StateDir, chat); err == nil && !rec.Working {
			return nil
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
		event := inbox.Event{
			ID:   fmt.Sprintf("stall-%s-%d", key, previous.LastProgress.UnixNano()),
			Kind: "builder_blocked", Status: "stalled", ChatID: m.ChatID, App: m.App, Repo: m.Repo,
			RunDir: m.Location(), RexWindow: m.RexWindowLabel,
			Summary:   fmt.Sprintf("No screen change or transcript growth for %s. Screen: %s", now.Sub(previous.LastProgress).Truncate(time.Second), screenTail(screen, 10)),
			CreatedAt: now.UTC(),
		}
		// If the process stopped after appending but before saving the marker,
		// the same observation must not generate a second inbox event.
		target := inbox.Route(cfg.OrchestratorEnabled, event.Kind)
		q := inbox.ForTarget(cfg.StateDir, target)
		recent, err := q.Recent(20)
		if err != nil {
			return err
		}
		for _, prior := range recent {
			if prior.ID == event.ID {
				previous.Notified = true
				return state.WriteAtomic(path, previous)
			}
		}
		if _, err := q.Append(event); err != nil {
			return err
		}
		previous.Notified = true
		return state.WriteAtomic(path, previous)
	})
}
