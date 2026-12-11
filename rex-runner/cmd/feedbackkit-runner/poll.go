package main

import (
	"context"
	"log"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

func handlePolledWork(ctx context.Context, cfg config.Config, wc *worker.Client, activeApps map[string]bool, work []worker.WorkItem, drainMain func()) {
	for _, item := range work {
		if !activeApps[item.App] {
			continue
		}
		if !item.Echo && !item.First {
			if _, err := state.LoadChat(cfg.StateDir, item.Chat); err != nil {
				continue
			}
		}
		claimed, err := wc.Claim(ctx, item)
		if err != nil || claimed == nil {
			continue
		}
		if item.Echo {
			if err := deliverEcho(ctx, cfg.StateDir, wc, item, claimed.Text); err != nil {
				log.Printf("deliver echo %s/%s: %v", item.Chat, item.Message, err)
			} else {
				log.Printf("handled echo claim %s/%s", item.Chat, item.Message)
			}
			continue
		}
		if err := handleClaimedWork(ctx, cfg, wc, item, claimed); err != nil {
			log.Printf("handle claimed %s: %v", claimed.Chat, err)
			continue
		}
		drainMain()
	}
}
