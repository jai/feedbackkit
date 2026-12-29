package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const defaultBuilderStallAfter = time.Hour
const progressStallReason = "no screen change or transcript growth"
const remoteSampleBackoff = 5 * time.Minute

// Keep watchdog observations separate from run.json. A spinner must not
// change the report timestamp used to authorize cleanup.
type builderProgress struct {
	Screen            [32]byte
	Transcript        transcriptSample
	LastProgress      time.Time
	Notified          bool
	NextSample        time.Time
	SampleUnavailable bool
}

func readBuilderProgress(path string) (builderProgress, error) {
	var previous builderProgress
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return previous, nil
	}
	if err != nil {
		return previous, err
	}
	if err := json.Unmarshal(raw, &previous); err != nil {
		log.Printf("resetting unreadable builder progress record")
		return builderProgress{}, nil
	}
	return previous, nil
}

func observeBuilderProgress(ctx context.Context, cfg config.Config, m state.RunManifest, now time.Time, screen string) (bool, error) {
	if cfg.StateDir == "" || screen == "" {
		return false, nil
	}
	after := cfg.BuilderStallAfter
	if after <= 0 {
		after = defaultBuilderStallAfter
	}
	// A resumed session can move to another block without making progress.
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", m.Dir, m.Host, m.CreatedAt.UnixNano()))))
	path := filepath.Join(cfg.StateDir, "builder-progress", key+".json")
	fingerprint := sha256.Sum256([]byte(screen))
	var sample transcriptSample
	var sampleErr error
	// A changing remote pane already proves progress. Avoid an SSH round trip
	// until the screen settles, then compare the latest transcript size.
	before, err := readBuilderProgress(path)
	if err != nil {
		return false, err
	}
	chat := baseFeedbackChatID(m.ChatID)
	if chat == "" {
		chat = m.ChatID
	}
	rec, err := state.LoadChat(cfg.StateDir, chat)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	paused := err == nil && !rec.Working
	sample = before.Transcript
	nextSample := before.NextSample
	unavailable := before.SampleUnavailable
	changed := before.Screen != fingerprint
	if !paused && (m.Host == "" || (!now.Before(nextSample) && (!changed || before.LastProgress.IsZero()))) {
		sample, sampleErr = builderTranscript(ctx, cfg, m)
		unavailable = sampleErr != nil
		if unavailable {
			sample = before.Transcript
		}
		if m.Host != "" && (unavailable || before.Notified) {
			nextSample = now.Add(remoteSampleBackoff).UTC()
		} else {
			nextSample = time.Time{}
		}
	}
	stalled := false
	err = state.WithRunLock(m.Dir, func() error {
		current, err := state.Load(m.Dir)
		if err != nil {
			return err
		}
		if !current.IsWorking() || current.RexBlockID != m.RexBlockID || current.RexSessionID != m.RexSessionID || !current.CreatedAt.Equal(m.CreatedAt) {
			return nil
		}
		previous, err := readBuilderProgress(path)
		if err != nil || previous != before {
			return err
		}
		if paused {
			if previous.LastProgress.IsZero() {
				return nil
			}
			previous.LastProgress = now.UTC()
			return state.WriteAtomic(path, previous)
		}
		if previous.LastProgress.IsZero() || now.Before(previous.LastProgress) || previous.Screen != fingerprint || sample.grewSince(previous.Transcript) {
			return state.WriteAtomic(path, builderProgress{Screen: fingerprint, Transcript: sample, LastProgress: now.UTC(), NextSample: nextSample, SampleUnavailable: unavailable})
		}
		if sample != previous.Transcript || !nextSample.Equal(previous.NextSample) || unavailable != previous.SampleUnavailable {
			previous.NextSample = nextSample
			previous.SampleUnavailable = unavailable
			// Truncation is not progress. Track the new size so the next append counts.
			previous.Transcript = sample
			if err := state.WriteAtomic(path, previous); err != nil {
				return err
			}
		}
		if previous.Notified {
			stalled = true
			return nil
		}
		if now.Sub(previous.LastProgress) < after {
			return nil
		}
		event := inbox.Event{
			ID:   fmt.Sprintf("stall-%s-%d", key, previous.LastProgress.UnixNano()),
			Kind: "builder_blocked", Status: "stalled", ChatID: m.ChatID, App: m.App, Repo: m.Repo,
			RunDir: m.Location(), RexWindow: m.RexWindowLabel,
			Summary:   fmt.Sprintf("No screen change or transcript growth for %s. Screen: %s", now.Sub(previous.LastProgress).Truncate(time.Second), screenTail(screen, 10)),
			CreatedAt: now.UTC(),
		}
		if unavailable {
			event.Summary = fmt.Sprintf("No screen change for %s. Transcript unavailable. Screen: %s", now.Sub(previous.LastProgress).Truncate(time.Second), screenTail(screen, 10))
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
				stalled = true
				previous.Notified = true
				return state.WriteAtomic(path, previous)
			}
		}
		if _, err := q.Append(event); err != nil {
			return err
		}
		stalled = true
		previous.Notified = true
		if m.Host != "" {
			previous.NextSample = now.Add(remoteSampleBackoff).UTC()
		}
		return state.WriteAtomic(path, previous)
	})
	return stalled, err
}
