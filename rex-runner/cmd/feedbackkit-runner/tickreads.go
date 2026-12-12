package main

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// tickReads takes one tick's block reads together: one Rex client per Rex server instead of one per block and read.
// A read the batch lacks is made on its own when it is needed, as before.
type tickReads struct {
	byHost map[string]*rex.BlockReads // run host ("" is this Mac) -> its reads
}

// readTickBlocks reads set from the panes of runs (on their hosts) and of local, the blocks on this Mac's server.
func readTickBlocks(ctx context.Context, cfg config.Config, rc *rex.Client, runs []state.RunManifest, local []rex.BlockRef, set rex.ReadSet) tickReads {
	refs := map[string][]rex.BlockRef{"": local}
	clients := map[string]*rex.Client{"": rc}
	for _, m := range runs {
		if m.RexSessionID == "" || m.RexBlockID == "" {
			continue
		}
		if _, ok := clients[m.Host]; !ok {
			client, err := builderClient(cfg, rc, m)
			if err != nil {
				continue // the run's own check logs this
			}
			clients[m.Host] = client
		}
		refs[m.Host] = append(refs[m.Host], rex.BlockRef{SessionID: m.RexSessionID, BlockID: m.RexBlockID})
	}
	out := tickReads{byHost: map[string]*rex.BlockReads{}}
	for host, blocks := range refs {
		if len(blocks) == 0 || !batchReads.due(host) {
			continue
		}
		reads, err := clients[host].ReadBlocks(ctx, blocks, set)
		batchReads.note(host, err)
		out.byHost[host] = reads // what it read, even when part of it failed
	}
	return out
}

// client is c answering from the reads of host first.
func (t tickReads) client(c *rex.Client, host string) *rex.Client {
	return c.WithReads(t.byHost[host])
}

// batchRetry is how long a host whose batched read failed reads each block on its own before it tries again. A Rex
// without `rex do` would otherwise cost one failed client more than before on every tick.
const batchRetry = 5 * time.Minute

// batchReads remembers, per host, a batched read that failed: it is logged once, the host's blocks are read on their
// own until batchRetry has passed, and its recovery is logged once.
var batchReads = newBatchReadState()

type batchReadState struct {
	mu      sync.Mutex
	now     func() time.Time
	retryAt map[string]time.Time // failing hosts
}

func newBatchReadState() *batchReadState {
	return &batchReadState{now: time.Now, retryAt: map[string]time.Time{}}
}

func (s *batchReadState) due(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, failing := s.retryAt[host]
	return !failing || !s.now().Before(at)
}

func (s *batchReadState) note(host string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := host
	if name == "" {
		name = "this Mac"
	}
	_, failing := s.retryAt[host]
	switch {
	case err == nil && failing:
		delete(s.retryAt, host)
		log.Printf("batched Rex read on %s works again", name)
	case err != nil:
		if !failing {
			log.Printf("batched Rex read on %s failed; reading its blocks one by one for %s: %v", name, batchRetry, err)
		}
		s.retryAt[host] = s.now().Add(batchRetry)
	}
}
