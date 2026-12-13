package reaper

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const remoteInventoryName = "cleanup-remote-inventory.json"
const maxRemoteInventoryBytes = 16 << 20

// RemoteInventory records observed placement. It is never a source of
// dispatch or deletion authority, even when exact manifest bytes are present.
type RemoteInventory struct {
	Version      int                    `json:"version"`
	CheckoutHost string                 `json:"checkout_host"`
	SourceRoot   string                 `json:"source_root"`
	Entries      []RemoteInventoryEntry `json:"entries"`
}

type RemoteInventoryEntry struct {
	ObservedAt time.Time      `json:"observed_at"`
	Source     ListedManifest `json:"source"`
	Manifest   []byte         `json:"manifest_base64,omitempty"`
}

func ReadRemoteInventory(root string) (RemoteInventory, error) {
	var inventory RemoteInventory
	path := filepath.Join(root, remoteInventoryName)
	raw, err := readListingFileLimit(path, maxRemoteInventoryBytes)
	if os.IsNotExist(err) {
		return inventory, nil
	}
	if err != nil {
		return inventory, fmt.Errorf("read remote cleanup inventory: %w", err)
	}
	if err := json.Unmarshal(raw, &inventory); err != nil {
		return inventory, fmt.Errorf("decode remote cleanup inventory: %w", err)
	}
	if err := inventory.validate(); err != nil {
		return inventory, err
	}
	return inventory, nil
}

func (r *RemoteInventory) validate() error {
	if r.Version != 1 || strings.TrimSpace(r.CheckoutHost) != r.CheckoutHost || r.CheckoutHost == "" ||
		!filepath.IsAbs(r.SourceRoot) || filepath.Clean(r.SourceRoot) != r.SourceRoot || len(r.Entries) == 0 {
		return errors.New("invalid remote cleanup inventory header")
	}
	seen := make(map[string]bool, len(r.Entries))
	for i := range r.Entries {
		entry := &r.Entries[i]
		s := entry.Source
		dir := filepath.Dir(s.Path)
		hash, err := hex.DecodeString(s.SHA256)
		if entry.ObservedAt.IsZero() || s.Path != state.ManifestPath(dir) || filepath.Dir(dir) != r.SourceRoot ||
			strings.TrimSpace(s.App) == "" || strings.TrimSpace(s.Chat) == "" || seen[s.Path] || err != nil || len(hash) != 32 {
			return fmt.Errorf("invalid remote cleanup inventory entry at index %d", i)
		}
		if entry.Manifest != nil {
			m := decodeListedManifest(s.Path, entry.Manifest)
			if len(entry.Manifest) > maxManifestBytes || m.Error != "" || m.SHA256 != s.SHA256 ||
				m.App != s.App || m.Chat != s.Chat || m.Dir != s.Dir {
				return fmt.Errorf("remote cleanup manifest does not match entry at index %d", i)
			}
			entry.Source = m
		}
		seen[s.Path] = true
	}
	return nil
}

const remoteInventoryHold = "checkout-host cleanup authority unverified"

func (r RemoteInventory) Listing() []ListedRun {
	var runs []ListedRun
	for _, entry := range r.Entries {
		source := entry.Source
		source.ObservedAt = entry.ObservedAt
		source.Role = "remote-reference"
		if entry.Manifest != nil {
			source.Role = "remote-manifest-copy"
		}
		run := ListedRun{
			Dir: filepath.Dir(source.Path), CheckoutHost: r.CheckoutHost, Decision: "protected",
			Reasons: []string{"cleanup paused", remoteInventoryHold}, Sources: []ListedManifest{source},
			GitState: "unknown", ScanErrors: []string{"checkout belongs to recorded remote host"},
		}
		runs = append(runs, run)
	}
	return runs
}

func (r RemoteInventory) Decisions() []Decision {
	var decisions []Decision
	for _, entry := range r.Entries {
		decisions = append(decisions, Decision{
			ChatID: entry.Source.Chat, CheckoutHost: r.CheckoutHost, RunID: filepath.Base(filepath.Dir(entry.Source.Path)),
			Action: "skipped", Reason: remoteInventoryHold,
		})
	}
	return decisions
}
