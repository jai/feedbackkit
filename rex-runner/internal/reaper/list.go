package reaper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

// PausedListing is an observation from a single host. It holds no cleanup
// authorization and is deliberately independent of Sweep.
type PausedListing struct {
	Mode  string       `json:"mode"`
	Roots []ListedRoot `json:"roots"`
	Runs  []ListedRun  `json:"runs"`
}

type ListedRoot struct {
	Path  string `json:"path"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type ListedRun struct {
	CheckoutHost    string             `json:"checkout_host,omitempty"`
	Dir             string             `json:"dir"`
	Decision        string             `json:"decision"`
	Reasons         []string           `json:"reasons"`
	Sources         []ListedManifest   `json:"sources"`
	DifferingFields []string           `json:"differing_fields,omitempty"`
	GitState        string             `json:"git_state"`
	Checkouts       []CheckoutEvidence `json:"checkouts,omitempty"`
	ScanErrors      []string           `json:"scan_errors,omitempty"`
}

type ListedManifest struct {
	ObservedAt time.Time `json:"observed_at,omitzero"`
	Path       string    `json:"path"`
	Role       string    `json:"role"`
	SHA256     string    `json:"sha256,omitempty"`
	Error      string    `json:"error,omitempty"`

	// Keep the decision inputs visible without printing report text or account metadata.
	Chat    string    `json:"chat_id,omitempty"`
	App     string    `json:"app,omitempty"`
	Repo    string    `json:"repo,omitempty"`
	Dir     string    `json:"dir,omitempty"`
	Status  string    `json:"status,omitempty"`
	Stage   string    `json:"stage,omitempty"`
	Updated time.Time `json:"updated_at,omitzero"`
	Created time.Time `json:"created_at,omitzero"`

	Worker        bool   `json:"worker"`
	Host          string `json:"host,omitempty"`
	RemoteDir     string `json:"remote_dir,omitempty"`
	DispatchID    string `json:"dispatch_id,omitempty"`
	BlockID       string `json:"rex_block_id,omitempty"`
	ReportPending bool   `json:"report_pending"`
	KeptReason    string `json:"kept_reason,omitempty"`

	raw map[string]json.RawMessage
}

// ListPaused scans the runner's direct-child manifest layout in every supplied
// root. A read error on one source remains visible and never hides other runs.
func ListPaused(ctx context.Context, roots []string, metadataOnly bool) PausedListing {
	out := PausedListing{Mode: "PAUSED", Runs: []ListedRun{}}
	groups := map[string]*ListedRun{}
	seen := map[string]bool{}
	for _, path := range roots {
		root := ListedRoot{Path: path, State: "listed"}
		entries, err := os.ReadDir(path)
		switch {
		case os.IsNotExist(err):
			root.State = "missing"
		case err != nil:
			root.State, root.Error = "unknown", err.Error()
		}
		out.Roots = append(out.Roots, root)
		for _, entry := range entries {
			dir := filepath.Join(path, entry.Name())
			if seen[dir] {
				continue
			}
			seen[dir] = true
			if entry.Type()&os.ModeSymlink != 0 {
				run := groupListing(groups, dir)
				run.Reasons = append(run.Reasons, "symlink entry refused")
				continue
			}
			if !entry.IsDir() {
				continue
			}
			source := readListedManifest(state.ManifestPath(dir))
			if source.Error == missingManifest {
				continue
			}
			target := dir
			source.Role = "run-folder"
			switch {
			case source.Error != "":
				source.Role = "unverified"
			case source.Host != "":
				source.Role = "remote-index"
			case !listingChild(roots, source.Dir):
				source.Role = "unverified"
			case source.Dir != dir:
				source.Role = "controller-copy"
				target = source.Dir
			}
			run := groupListing(groups, target)
			run.Sources = append(run.Sources, source)
		}
	}
	dirs := make([]string, 0, len(groups))
	for dir := range groups {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		run := groups[dir]
		run.reconcile()
		run.inspect(ctx, metadataOnly)
		for _, source := range run.Sources {
			latest := readListedManifest(source.Path)
			if latest.SHA256 != source.SHA256 || latest.Error != source.Error {
				run.Reasons = append(run.Reasons, "manifest changed during listing: "+source.Path)
			}
		}
		out.Runs = append(out.Runs, *run)
	}
	return out
}

func groupListing(groups map[string]*ListedRun, dir string) *ListedRun {
	if groups[dir] == nil {
		groups[dir] = &ListedRun{Dir: dir, Decision: "protected", Reasons: []string{"cleanup paused"}}
	}
	return groups[dir]
}

func listingChild(roots []string, dir string) bool {
	if dir == "" || filepath.Clean(dir) != dir {
		return false
	}
	for _, root := range roots {
		if filepath.Dir(dir) == root {
			return true
		}
	}
	return false
}

func (r *ListedRun) reconcile() {
	folder := state.ManifestPath(r.Dir)
	hasFolder := false
	for _, source := range r.Sources {
		if source.Path == folder {
			hasFolder = true
			break
		}
	}
	if !hasFolder && len(r.Sources) != 0 {
		source := readListedManifest(folder)
		source.Role = "run-folder"
		r.Sources = append(r.Sources, source)
	}
	sort.Slice(r.Sources, func(i, j int) bool { return r.Sources[i].Path < r.Sources[j].Path })
	reasons := map[string]bool{}
	fields := map[string]bool{}
	var baseline map[string]json.RawMessage
	for _, s := range r.Sources {
		switch {
		case s.Error != "":
			reasons["manifest unavailable: "+s.Path+" ("+s.Error+")"] = true
		case s.Role == "unverified" || (s.Role == "run-folder" && (s.Dir != r.Dir || s.Host != "")):
			reasons["manifest placement unverified: "+s.Path] = true
		case s.Host != "":
			reasons["remote index: checkout-side authority unverified"] = true
		}
		if s.raw == nil {
			continue
		}
		if baseline == nil {
			baseline = s.raw
		} else {
			for field, value := range baseline {
				if !bytes.Equal(value, s.raw[field]) {
					fields[field] = true
				}
			}
			for field := range s.raw {
				if _, ok := baseline[field]; !ok {
					fields[field] = true
				}
			}
		}
		if s.Worker {
			reasons["worker-owned run: no remote cleanup decision in this inventory"] = true
		}
		if s.BlockID != "" {
			reasons["Rex claim recorded: liveness unverified"] = true
		}
		if s.ReportPending {
			reasons["builder report pending"] = true
		}
		if s.KeptReason != "" {
			reasons["manifest retains a prior keep reason"] = true
		}
		reasons["manifest status "+strconv.Quote(s.Status)] = true
	}
	if len(fields) != 0 {
		for field := range fields {
			r.DifferingFields = append(r.DifferingFields, field)
		}
		sort.Strings(r.DifferingFields)
		reasons["manifest copies differ; no copy selected"] = true
	}
	var ordered []string
	for reason := range reasons {
		ordered = append(ordered, reason)
	}
	sort.Strings(ordered)
	r.Reasons = append(r.Reasons, ordered...)
}

func (r *ListedRun) inspect(ctx context.Context, metadataOnly bool) {
	r.GitState = "unknown"
	switch {
	case metadataOnly:
		r.ScanErrors = []string{"git scan deferred by metadata-only mode"}
	case ctx.Err() != nil:
		r.ScanErrors = []string{"git scan deferred: " + ctx.Err().Error()}
	default:
		dirs := []string{r.Dir}
		seen := map[string]bool{r.Dir: true}
		for _, source := range r.Sources {
			dir := filepath.Dir(source.Path)
			if !seen[dir] {
				dirs = append(dirs, dir)
				seen[dir] = true
			}
		}
		for _, dir := range dirs {
			info, err := os.Lstat(dir)
			if err != nil || !info.IsDir() {
				r.ScanErrors = append(r.ScanErrors, "folder inaccessible or not a real directory: "+dir)
				continue
			}
			repos, problems := listCheckouts(ctx, dir)
			r.Checkouts = append(r.Checkouts, repos...)
			r.ScanErrors = append(r.ScanErrors, problems...)
		}
		if len(r.ScanErrors) > 0 {
			return
		}
		protected := false
		for _, c := range r.Checkouts {
			if len(c.Errors) != 0 {
				return
			}
			protected = protected || *c.Dirty || *c.Stashed || *c.AheadOfCachedOrigin
		}
		switch {
		case len(r.Checkouts) == 0:
			r.GitState = "no_checkouts_found"
		case protected:
			r.GitState = "protected"
		default:
			r.GitState = "clean_against_cached_origin"
		}
	}
}

const missingManifest = "manifest missing"
const maxManifestBytes = 1 << 20

func readListedManifest(path string) ListedManifest {
	s := ListedManifest{Path: path}
	raw, err := readListingFile(path)
	if err != nil {
		s.Error = err.Error()
		if os.IsNotExist(err) {
			s.Error = missingManifest
		}
		return s
	}
	return decodeListedManifest(path, raw)
}

func decodeListedManifest(path string, raw []byte) ListedManifest {
	s := ListedManifest{Path: path}
	sum := sha256.Sum256(raw)
	s.SHA256 = hex.EncodeToString(sum[:])
	var m state.RunManifest
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(raw, &s.raw) != nil {
		s.Error = "invalid manifest JSON"
		s.raw = nil
		return s
	}
	s.Chat, s.App, s.Repo, s.Dir = m.ChatID, m.App, m.Repo, m.Dir
	s.Status, s.Stage, s.Updated, s.Created = string(m.Status), m.Stage, m.UpdatedAt, m.CreatedAt
	s.Worker, s.Host, s.RemoteDir = m.Worker, m.Host, m.RemoteDir
	s.DispatchID, s.BlockID, s.ReportPending = m.DispatchID, m.RexBlockID, m.ReportPending
	s.KeptReason = m.KeptReason
	if m.ChatID == "" || m.App == "" || !filepath.IsAbs(m.Dir) {
		s.Error = "incomplete run identity"
	}
	return s
}

func readListingFile(path string) ([]byte, error) {
	return readListingFileLimit(path, maxManifestBytes)
}

func readListingFileLimit(path string, maxBytes int64) ([]byte, error) {
	folder, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !folder.IsDir() {
		return nil, errors.New("manifest parent is not a real run folder")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("manifest is not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("manifest replaced during open")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if int64(len(raw)) > maxBytes {
		return nil, errors.New("manifest exceeds size limit")
	}
	return raw, err
}
