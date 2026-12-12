package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

func cmdRelinquish(args []string) error {
	fs := flag.NewFlagSet("relinquish", flag.ContinueOnError)
	dir := fs.String("run", "", "existing builder run directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || fs.NArg() != 0 {
		return errors.New("--run <directory> is required")
	}
	m, err := state.Load(*dir)
	if err != nil {
		return fmt.Errorf("not a managed run: %w", err)
	}
	if m.Host != "" {
		if !sameDir(m.Dir, *dir) {
			return errors.New("wrong remote index")
		}
		cfg := config.Default()
		p, err := readPlacement(cfg)
		if err != nil || p.Remote == nil || p.Remote.SSH != m.Host {
			return errors.New("remote host unavailable")
		}
		if _, err := viaSSH(context.Background(), m.Host, "", "_builder", workerRequest{Handoff: &runIdentity{m.ChatID, m.RexBlockID}}); err != nil {
			return err
		}
	}
	return relinquishHere(m, *dir)
}
func relinquishHere(m state.RunManifest, dir string) error {
	if !sameDir(m.Dir, dir) || m.ChatID == "" {
		return errors.New("manifest does not identify this run")
	}
	if m.Status == state.StatusReaped {
		return errors.New("run already reaped")
	}
	m.Status = state.StatusRelinquished
	m.StuckReason = ""
	m.Stage = "Handed to owner"
	if err := state.Save(m); err != nil && !errors.Is(err, state.ErrRelinquished) {
		return err
	}
	fmt.Printf("relinquished %s (%s)\n", m.ChatID, m.Dir)
	return nil
}

func sameDir(a, b string) bool {
	first, e1 := os.Stat(a)
	second, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && os.SameFile(first, second)
}

// Several builders can share a chat. Prefer the reporting pane or its enclosing
// run over the chat's original folder, even from a nested or symlinked checkout.
func reportRun(root, chat string) (state.RunManifest, error) {
	block := os.Getenv("REX_BLOCK")
	if block != "" {
		runs, err := state.ListAll(root)
		if err != nil {
			return state.RunManifest{}, err
		}
		for _, m := range runs {
			if m.RexBlockID == block && (m.ChatID == chat || m.Status == state.StatusRelinquished) {
				return m, nil
			}
		}
	}
	cwd, err := os.Getwd()
	for err == nil && cwd != filepath.Dir(cwd) {
		if m, e := state.Load(cwd); e == nil && sameDir(cwd, m.Dir) && (m.ChatID == chat || m.Status == state.StatusRelinquished) {
			return m, nil
		}
		cwd = filepath.Dir(cwd)
	}
	return state.FindByChat(root, chat)
}
