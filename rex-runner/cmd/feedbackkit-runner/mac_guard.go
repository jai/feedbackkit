package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/lanes"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const defaultMacPoolRepos = "jai/agentchatkit,jai/durable-networking,jai/feedbackkit,jai/prhub"

func parseMacPool(size int, members string) (lanes.MacPool, error) {
	if size < 2 {
		return lanes.MacPool{}, fmt.Errorf("--mac-pool-size must be at least 2")
	}
	repos, err := macGuardRepos(members)
	if err != nil || len(repos) == 0 {
		return lanes.MacPool{}, fmt.Errorf("--mac-pool-repos must list owner/repo entries")
	}
	return lanes.MacPool{Fallback: size, Repos: repos}, nil
}

// Each repository gets its own installation credentials. Reuse its client
// within a single check, even when several runs share the same workflow.
type poolAPI struct {
	ctx                    context.Context
	clients                map[string]lanes.API
	lists                  *guardLists
	gets, unchanged, posts int
}

func poolRepo(path string) string {
	parts := strings.SplitN(path, "/", 4)
	return strings.ToLower(parts[1] + "/" + parts[2])
}

func (p *poolAPI) client(path string) lanes.API {
	repo := poolRepo(path)
	if p.clients[repo] == nil {
		p.clients[repo] = newLanesAPI(p.ctx, repo)
	}
	return p.clients[repo]
}

func (p *poolAPI) Get(path, accept string) ([]byte, error) {
	return p.get(path, accept, strings.Contains(path, "/actions/runs?status="))
}

// Only the budget snapshot revalidates jobs. Cancellation uses Get.
func (p *poolAPI) GetJobList(path, accept string) ([]byte, error) {
	return p.get(path, accept, true)
}

func (p *poolAPI) get(path, accept string, conditional bool) ([]byte, error) {
	p.gets++
	client := p.client(path)
	if p.lists != nil && conditional {
		if app, ok := client.(interface{ appToken() string }); ok && app.appToken() != "" {
			body, unchanged, err := p.lists.get(p.ctx, path, app.appToken())
			if unchanged {
				p.unchanged++
			}
			return body, err
		}
	}
	return client.Get(path, accept)
}

func (p *poolAPI) Post(path string, body []byte) ([]byte, error) {
	p.posts++
	return p.client(path).Post(path, body)
}

var guardRepo = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

func macGuardRepos(flag string) ([]string, error) {
	if flag == "" {
		return nil, nil
	}
	var repos []string
	seen := make(map[string]bool)
	for _, item := range strings.Split(flag, ",") {
		repo := strings.ToLower(strings.TrimSpace(item))
		if !guardRepo.MatchString(repo) || strings.HasSuffix(repo, "/.") || strings.HasSuffix(repo, "/..") {
			return nil, fmt.Errorf("invalid --mac-guard-repos entry %q, expected owner/repo", item)
		}
		if !seen[repo] {
			repos = append(repos, repo)
			seen[repo] = true
		}
	}
	return repos, nil
}

type guardList struct {
	etag string
	body []byte
	pass int
}

// guardBusy serializes every poll, including updates to these entries.
type guardLists struct {
	pass                int
	client              http.Client
	firstUsed, lastUsed string
	rotations           int
	credentials         map[string][sha256.Size]byte
	base                string
	entries             map[string]guardList
}

func newGuardLists(base string) *guardLists {
	return &guardLists{base: base, entries: make(map[string]guardList), credentials: make(map[string][sha256.Size]byte)}
}

func (lists *guardLists) get(ctx context.Context, path, token string) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, lists.base+path, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", "feedbackkit-runner")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	// Count token rotations without retaining or logging credentials.
	repo := poolRepo(path)
	identity := sha256.Sum256([]byte(token))
	if previous, ok := lists.credentials[repo]; ok && previous != identity {
		lists.rotations++
	}
	lists.credentials[repo] = identity
	cached := lists.entries[path]
	if cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}
	resp, err := lists.client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if used := resp.Header.Get("X-RateLimit-Used"); used != "" {
		if lists.firstUsed == "" {
			lists.firstUsed = used
		}
		lists.lastUsed = used
	}
	if resp.StatusCode != http.StatusOK {
		defer io.Copy(io.Discard, resp.Body)
	}
	if resp.StatusCode == http.StatusNotModified && cached.etag != "" {
		cached.pass = lists.pass
		lists.entries[path] = cached
		return cached.body, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			lanesTokens.Delete(repo)
		}
		return nil, false, guardListError(path, token, resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, false, err
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		lists.entries[path] = guardList{etag: etag, body: body, pass: lists.pass}
	} else {
		delete(lists.entries, path)
	}
	return body, false, nil
}

type guardRateLimit struct {
	err   error
	until time.Time
}

func (e *guardRateLimit) Error() string {
	return fmt.Sprintf("%v; polling paused until %s", e.err, e.until.UTC().Format(time.RFC3339))
}

func guardListError(path, token string, resp *http.Response) error {
	var detail struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&detail)
	message := strings.TrimSpace(strings.ReplaceAll(detail.Message, token, "[redacted]"))
	if len(message) > 240 {
		message = message[:240]
	}
	err := fmt.Errorf("GET %s: HTTP %d %s", path, resp.StatusCode, message)
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return err
	}
	now := time.Now()
	until := guardRetryTime(now, resp, message)
	if until.After(now) {
		return &guardRateLimit{err: err, until: until}
	}
	return err
}

// A reset header accompanies ordinary responses too. Only an exhausted
// primary quota makes the reset authoritative.
func guardRetryTime(now time.Time, resp *http.Response, message string) time.Time {
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return time.Unix(reset, 0)
		}
	}
	if retry := resp.Header.Get("Retry-After"); retry != "" {
		if seconds, err := strconv.ParseInt(retry, 10, 32); err == nil && seconds >= 0 {
			return now.Add(time.Duration(seconds) * time.Second)
		}
		if date, err := http.ParseTime(retry); err == nil {
			return date
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests || strings.Contains(strings.ToLower(message), "secondary rate limit") {
		return now.Add(time.Minute)
	}
	return time.Time{}
}

type guardSchedule struct {
	idleDelay time.Duration
	skip      int
	dispatch  time.Time
	retryAt   time.Time
	lists     *guardLists
}

func (s *guardSchedule) next(active bool) time.Duration {
	if active {
		s.idleDelay = 0
		return time.Minute
	}
	switch s.idleDelay {
	case 0:
		s.idleDelay = time.Minute
	default:
		s.idleDelay = 2 * time.Minute
	}
	return s.idleDelay
}

func (s *guardSchedule) due() bool {
	if time.Now().Before(s.retryAt) {
		return false
	}
	if path, err := macDispatchLock(); err == nil {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(s.dispatch) {
			s.dispatch = info.ModTime()
			s.skip = 0
			s.idleDelay = 0
		}
	}
	if s.skip > 0 {
		s.skip--
		return false
	}
	return true
}

func (s *guardSchedule) run(ctx context.Context, cfg config.Config, rc *rex.Client, repos []string, pool lanes.MacPool) {
	runs, err := state.ListAll(cfg.RunsDir)
	if err != nil {
		s.skip = 0
		s.idleDelay = 0
		log.Printf("Mac guard: read builders: %v", err)
		return
	}
	if s.due() {
		s.poll(ctx, cfg, runs, repos, pool)
	}
	for _, m := range runs {
		if err := drainMacNotices(ctx, cfg, rc, m); err != nil {
			log.Printf("Mac guard: builder %s: %v", m.ChatID, err)
		}
	}
}

func (s *guardSchedule) poll(ctx context.Context, cfg config.Config, runs []state.RunManifest, repos []string, pool lanes.MacPool) {
	if s.lists == nil {
		s.lists = newGuardLists("https://api.github.com/")
	}
	s.lists.firstUsed, s.lists.lastUsed, s.lists.rotations = "", "", 0
	s.lists.pass++
	for path, entry := range s.lists.entries {
		if entry.pass < s.lists.pass-1 {
			delete(s.lists.entries, path)
		}
	}
	checkCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	api := &poolAPI{ctx: checkCtx, clients: make(map[string]lanes.API), lists: s.lists}
	active, err := lanes.PollMac(api, repos, pool, func(c lanes.Cancellation) {
		log.Printf("Mac guard: %s requested cancellation of run %d on %q: %s", c.Repo, c.ID, c.Branch, c.Reason)
		if err := queueMacNotice(cfg, runs, c.Repo, c); err != nil {
			log.Printf("Mac guard: notice for %s run %d: %v", c.Repo, c.ID, err)
		}
	})
	if err != nil {
		log.Printf("Mac guard: %v", err)
	}
	delay := s.next(active || err != nil)
	s.skip = int(delay/time.Minute) - 1
	var limit *guardRateLimit
	if errors.As(err, &limit) {
		s.retryAt = limit.until
		delay = time.Until(limit.until).Round(time.Second)
	}
	log.Printf("Mac guard: active=%t error=%t GETs=%d unchanged=%d POSTs=%d next=%s rate_used_first=%s rate_used_last=%s token_rotations=%d", active, err != nil, api.gets, api.unchanged, api.posts, delay, s.lists.firstUsed, s.lists.lastUsed, s.lists.rotations)
}

func macNoticeQueue(m state.RunManifest) *inbox.Queue {
	q := inbox.New(m.Dir)
	q.Prefix = "mac-"
	return q
}

func queueMacNotice(cfg config.Config, runs []state.RunManifest, repo string, c lanes.Cancellation) error {
	ev := inbox.Event{Kind: "mac_ci_cancel", Repo: repo, Summary: fmt.Sprintf("Requested cancellation of queued Mac run %d on %q. %s.", c.ID, c.Branch, c.Reason)}
	var owner *state.RunManifest
	for _, m := range runs {
		if !m.IsWorking() || !strings.EqualFold(m.Repo, repo) || m.Branch == "" || m.RexSessionID == "" || m.RexBlockID == "" {
			continue
		}
		// Validation branches often add a head suffix to ci/<builder branch>.
		ci := "ci/" + strings.TrimPrefix(m.Branch, "ci/")
		if c.Branch != m.Branch && c.Branch != ci && !strings.HasPrefix(c.Branch, ci+"-") {
			continue
		}
		if owner != nil {
			owner = nil
			break
		}
		owner = &m
	}
	if owner != nil {
		ev.ChatID = owner.ChatID
		if _, err := macNoticeQueue(*owner).Append(ev); err == nil {
			return nil
		} else {
			log.Printf("Mac guard: queue for %s: %v", owner.ChatID, err)
		}
	}
	// A direct gh dispatch may have no matching active builder.
	ev.Kind = "builder_update"
	_, _, err := appendRoutedEvent(cfg, ev)
	return err
}

// Use the same draft, foreground process, busy and delivery receipt checks
// as coordinator inboxes. A busy builder keeps its notice for the next tick.
func drainMacNotices(ctx context.Context, cfg config.Config, rc *rex.Client, m state.RunManifest) error {
	q := macNoticeQueue(m)
	if _, err := os.Stat(filepath.Join(q.Dir, q.Prefix+"inbox.jsonl")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	unlock, ok, err := lockDelivery(q)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	events, next, err := q.Pending()
	if err != nil || len(events) == 0 {
		return err
	}
	fresh, err := state.Load(m.Dir)
	if err != nil {
		return err
	}
	if !fresh.IsWorking() || fresh.ChatID != m.ChatID || fresh.RexSessionID == "" || fresh.RexBlockID == "" {
		for _, ev := range events {
			ev.Kind = "builder_update"
			if _, _, err := appendRoutedEvent(cfg, ev); err != nil {
				return err
			}
		}
		return q.Ack(next)
	}
	client, err := builderClient(cfg, rc, fresh)
	if err != nil {
		return err
	}
	tab := rex.CreatedWindow{SessionID: fresh.RexSessionID, WindowID: fresh.RexWindowID, BlockID: fresh.RexBlockID}
	screen, err := client.Capture(ctx, tab.SessionID, tab.BlockID)
	if err != nil || rex.DialogMarker(screen) != "" {
		return err
	}
	spec := persistentTabSpec{Role: "builder " + m.ChatID, Agent: m.Agent}
	_, err = deliverBatch(ctx, client, spec, tab, q, events, next, "")
	return err
}
