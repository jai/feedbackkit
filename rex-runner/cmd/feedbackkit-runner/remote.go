package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/reaper"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

const workerSession = "feedback-builders"

type remoteConfig struct {
	WorkspaceHost string   `json:"workspace_host"`
	SSH           string   `json:"ssh"`
	Rex           string   `json:"rex"`
	LoadCommand   []string `json:"load_command"`
	LoadAbove     float64  `json:"load_above"`
}

type workerConfig struct {
	ControllerRunner string   `json:"controller_runner"`
	Controller       string   `json:"controller"`
	Rex              string   `json:"rex"`
	LoadCommand      []string `json:"load_command"`
	// MaxBuilders caps concurrent builders on this worker; 0 means the default of 2.
	MaxBuilders int `json:"max_builders"`
}

type placement struct {
	Remote *remoteConfig `json:"remote_builder"`
	Worker *workerConfig `json:"builder_worker"`
}

func readPlacement(cfg config.Config) (placement, error) {
	var p placement
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, "config.json"))
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(raw, &p)
	return p, err
}

type spawnJob struct {
	DispatchID                                                     string
	ChatID, App, Repo, Branch, Kind, Dir, Prompt, Effort, Activity string
	EffortSet, DryRun, BatchC                                      bool
	Selection                                                      spawnModelSelection
}

var runID = regexp.MustCompile(`^fb_[a-zA-Z0-9_-]+$`)
var sshAlias = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func (j spawnJob) eligible() bool {
	return j.BatchC && runID.MatchString(j.ChatID) && j.Dir == "" &&
		(j.Selection.ActualAgent == "codex" || j.Selection.ActualAgent == "claude")
}

func probe(ctx context.Context, cmd []string) ([]byte, error) {
	if len(cmd) == 0 {
		return nil, errors.New("missing load command")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, cmd[0], cmd[1:]...).Output()
}

func chooseHost(ctx context.Context, cfg config.Config, host string, j spawnJob) (*remoteConfig, error) {
	p, err := readPlacement(cfg)
	if err != nil {
		return nil, err
	}
	r := p.Remote
	cs, err := activeCordons(ctx, cfg, r)
	if err != nil {
		return nil, err
	}
	if host != "auto" {
		key, err := builderHost(cfg, r, host)
		if err != nil {
			return nil, err
		}
		if _, blocked := cs[key]; blocked {
			return nil, fmt.Errorf("builder host %q is cordoned", key)
		}
		if key == "local" {
			return nil, nil
		}
	} else if _, blocked := cs["local"]; blocked {
		if r == nil || r.LoadAbove <= 0 || !j.eligible() {
			return nil, errors.New("local host is cordoned and no remote builder is eligible")
		}
		if _, blocked := cs[r.SSH]; blocked {
			return nil, errors.New("all builder hosts are cordoned")
		}
	} else {
		if !j.eligible() || r == nil || r.LoadAbove <= 0 {
			return nil, nil
		}
		if _, blocked := cs[r.SSH]; blocked {
			return nil, nil
		}
		raw, err := probe(ctx, r.LoadCommand)
		if err != nil {
			return nil, fmt.Errorf("local load: %w", err)
		}
		load, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || math.IsNaN(load) || math.IsInf(load, 0) || load < 0 {
			return nil, errors.New("invalid local load")
		}
		if load <= r.LoadAbove {
			return nil, nil
		}
	}
	if !j.eligible() {
		return nil, errors.New("remote spawn requires --batch-c, Codex or Claude, an fb_ run ID and no --dir")
	}
	if workspaceSettings(cfg.StateDir).Apps[j.App] != "" && !addressHost.MatchString(r.WorkspaceHost) {
		return nil, errors.New("missing remote workspace_host")
	}
	if !sshAlias.MatchString(r.SSH) || r.Rex == "" {
		return nil, errors.New("remote_builder needs ssh and rex")
	}
	return r, nil
}

func builderClient(cfg config.Config, rc *rex.Client, m state.RunManifest) (*rex.Client, error) {
	if m.Host == "" {
		return rc, nil
	}
	p, err := readPlacement(cfg)
	if err != nil {
		return nil, err
	}
	if p.Remote == nil || p.Remote.SSH != m.Host || p.Remote.Rex == "" {
		return nil, fmt.Errorf("missing Rex server for %s", m.Host)
	}
	return rc.OnServer(p.Remote.Rex), nil
}

func cmdCapture(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("capture", flag.ContinueOnError)
	id := fs.String("chat", "", "builder chat ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !filepath.IsLocal(*id) || filepath.Base(*id) != *id {
		return errors.New("--chat is required")
	}
	m, err := state.FindByChat(cfg.RunsDir, *id)
	if err != nil {
		return err
	}
	if m.Status == state.StatusRelinquished {
		return state.ErrRelinquished
	}
	rc, err := builderClient(cfg, rex.NewClient(cfg.RexBinary), m)
	if err != nil {
		return err
	}
	screen, err := rc.Capture(ctx, m.RexSessionID, m.RexBlockID)
	if err == nil {
		fmt.Println(screen)
	}
	return err
}

// Only constant subcommands cross the shell. Briefs and reports are JSON on stdin.
func viaSSH(ctx context.Context, host, runner, command string, payload any) ([]byte, error) {
	if runner == "" {
		runner = "feedbackkit-runner"
	}
	if !sshAlias.MatchString(runner) || !sshAlias.MatchString(host) {
		return nil, errors.New("invalid runner SSH alias")
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", "-o", "ForwardAgent=no", "--", host,
		`$SHELL -lc 'exec `+runner+` `+command+`'`)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("runner on %s: %w (%s)", host, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

type workerRequest struct {
	Transcript *runIdentity
	Lookup     *pendingDispatch
	GateDigest string
	Handoff    *runIdentity
	Spawn      *spawnJob
	Load15     bool
	// A legacy worker would ignore the new flags and stop held processes.
	// Use a distinct operation so it refuses the request instead.
	ReapV3 *reapRequest
	// Older workers would ignore WindowOnly and prune the checkout.
	CloseShipped *reapRequest
}

func gateDigest(cfg config.Config) (string, error) {
	template := config.LoadRuntimeGitTemplateDir(cfg.StateDir)
	path := filepath.Join(template, "hooks", "pre-push")
	hook, err := os.Stat(path)
	if !filepath.IsAbs(template) || err != nil || !hook.Mode().IsRegular() || hook.Mode().Perm()&0111 == 0 {
		return "", errors.New("missing executable push gate")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	policy, err := os.ReadFile(filepath.Join(template, "feedbackkit-public-policy.json"))
	if err != nil {
		return "", err
	}
	if !json.Valid(policy) {
		return "", errors.New("invalid public Git policy")
	}
	h := sha256.New()
	fmt.Fprintf(h, "%x%x", sha256.Sum256(raw), sha256.Sum256(policy))
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

const pendingFile = ".remote-pending"

type pendingDispatch struct{ Host, ChatID, DispatchID string }

func spawnRemote(ctx context.Context, cfg config.Config, r remoteConfig, j spawnJob) error {
	digest, err := gateDigest(cfg)
	if err != nil {
		return err
	}
	if j.DryRun {
		out, err := viaSSH(ctx, r.SSH, "", "_builder", workerRequest{Spawn: &j, GateDigest: digest})
		if err == nil {
			fmt.Printf("host=%s %s\n", r.SSH, out)
		}
		return err
	}
	reconcilePending(ctx, cfg, log.Printf)
	j.DispatchID = newUUIDv4()
	pending := pendingDispatch{r.SSH, j.ChatID, j.DispatchID}
	dir := filepath.Join(cfg.RunsDir, j.ChatID)
	var m state.RunManifest
	err = state.WithChatLock(cfg.StateDir, "dispatch-"+j.ChatID, func() error {
		if err := os.MkdirAll(cfg.RunsDir, 0700); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			return fmt.Errorf("reserve new controller run: %w", err)
		}
		if err := state.WriteAtomic(filepath.Join(dir, pendingFile), pending); err != nil {
			_ = os.Remove(dir)
			return err
		}
		out, err := viaSSH(ctx, r.SSH, "", "_builder", workerRequest{Spawn: &j, GateDigest: digest})
		if err != nil {
			return fmt.Errorf("dispatch pending reconciliation: %w", err)
		}
		if err := json.Unmarshal(out, &m); err != nil {
			return err
		}
		return indexDispatch(dir, pending, &m)
	})
	if err != nil {
		return err
	}
	return recordSpawn(ctx, cfg, rex.NewClient(cfg.RexBinary).OnServer(r.Rex), m, j)
}

func indexDispatch(dir string, pending pendingDispatch, m *state.RunManifest) error {
	if !m.Worker || m.Host != "" || m.ChatID != pending.ChatID || m.DispatchID == "" || m.DispatchID != pending.DispatchID || m.RexBlockID == "" || m.RexSessionID == "" || m.Dir == "" {
		return errors.New("unexpected worker manifest, check remote run before retry")
	}
	m.Worker, m.Host, m.RemoteDir, m.Dir = false, pending.Host, m.Dir, dir
	if err := state.Save(*m); err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, pendingFile))
}

// SSH can lose the response after the worker saved a live builder. Never replay
// the brief. Look up the exact dispatch under the worker's admission lock.
func reconcilePending(ctx context.Context, cfg config.Config, logf func(string, ...any)) {
	dirs, err := os.ReadDir(cfg.RunsDir)
	if err != nil {
		if !os.IsNotExist(err) {
			logf("remote reservations: %v", err)
		}
		return
	}
	for _, entry := range dirs {
		if !entry.IsDir() || !runID.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(cfg.RunsDir, entry.Name(), pendingFile)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		}
		err := state.WithChatLock(cfg.StateDir, "dispatch-"+entry.Name(), func() error {
			data, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			var pending pendingDispatch
			if json.Unmarshal(data, &pending) != nil || pending.ChatID != entry.Name() || pending.DispatchID == "" {
				return errors.New("invalid remote reservation")
			}
			dir := filepath.Dir(path)
			if saved, err := state.Load(dir); err == nil && saved.DispatchID == pending.DispatchID {
				return os.Remove(path)
			} else if !os.IsNotExist(err) {
				return errors.New("controller run conflict")
			}
			p, err := readPlacement(cfg)
			if err != nil || p.Remote == nil || p.Remote.SSH != pending.Host {
				return errors.New("remote placement changed")
			}
			out, err := viaSSH(ctx, pending.Host, "", "_builder", workerRequest{Lookup: &pending})
			if err != nil {
				return err
			}
			var m *state.RunManifest
			if err := json.Unmarshal(out, &m); err != nil {
				return err
			}
			if m == nil { // Confirmed refusal or no matching dispatch.
				if err := os.Remove(path); err != nil {
					return err
				}
				return os.Remove(dir)
			}
			if err := indexDispatch(dir, pending, m); err != nil {
				return err
			}
			if !m.IsTerminal() {
				queueFiling(cfg, *m, p.Remote.WorkspaceHost, m.RemoteDir, logf)
			}
			logf("recovered remote dispatch %s (%s)", m.ChatID, m.RexBlockID)
			return nil
		})
		if err != nil {
			logf("reconcile %s: %v", entry.Name(), err)
		}
	}
}

func lookupDispatch(cfg config.Config, pending pendingDispatch) error {
	if !runID.MatchString(pending.ChatID) || pending.DispatchID == "" {
		return errors.New("invalid dispatch")
	}
	return state.WithChatLock(cfg.StateDir, "remote-admission", func() error {
		m, err := state.Load(filepath.Join(cfg.RunsDir, pending.ChatID))
		if os.IsNotExist(err) || (err == nil && (m.DispatchID != pending.DispatchID || m.Status == state.StatusFailed && m.RexBlockID == "")) {
			return json.NewEncoder(os.Stdout).Encode(nil)
		}
		if err != nil {
			return err
		}
		if resolved, e := filepath.EvalSymlinks(m.Dir); e == nil {
			m.Dir = resolved
		}
		return json.NewEncoder(os.Stdout).Encode(m)
	})
}

func cmdWorker(ctx context.Context, cfg config.Config) error {
	p, err := readPlacement(cfg)
	if err != nil {
		return err
	}
	w := p.Worker
	if w == nil || !sshAlias.MatchString(w.Controller) || w.Rex == "" {
		return errors.New("builder_worker is not configured")
	}
	var req workerRequest
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	if req.Lookup != nil {
		return lookupDispatch(cfg, *req.Lookup)
	}
	if req.Transcript != nil {
		sample, err := remoteTranscript(cfg, *req.Transcript)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(sample)
	}
	if id := req.Handoff; id != nil {
		if !runID.MatchString(id.ChatID) || id.Block == "" {
			return errors.New("invalid worker handoff")
		}
		dir := filepath.Join(cfg.RunsDir, id.ChatID)
		m, err := state.Load(dir)
		if err != nil || !m.Worker || m.Host != "" || m.RexBlockID != id.Block {
			return errors.New("worker handoff mismatch")
		}
		return relinquishHere(m, dir)
	}
	if req.CloseShipped != nil {
		req.CloseShipped.WindowOnly = true
		return reapHere(ctx, cfg, w, *req.CloseShipped)
	}
	if req.ReapV3 != nil {
		return reapHere(ctx, cfg, w, *req.ReapV3)
	}
	if req.Load15 {
		load, err := workerLoad15(ctx, w.LoadCommand, localLoad15)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(load)
	}
	if req.Spawn == nil || !req.Spawn.eligible() {
		return errors.New("only Batch C can run remotely")
	}
	return state.WithChatLock(cfg.StateDir, "remote-admission", func() error {
		digest, err := gateDigest(cfg)
		if err != nil {
			return err
		}
		if req.GateDigest != digest {
			return errors.New("worker and controller push gates differ")
		}
		runs, err := state.ListAll(cfg.RunsDir)
		if err != nil {
			return err
		}
		raw, err := probe(ctx, w.LoadCommand)
		if err != nil {
			return fmt.Errorf("worker load unavailable: %w", err)
		}
		if err := admit(raw, runs, w.MaxBuilders, time.Now(), func(m state.RunManifest) bool {
			return stillRunning(ctx, rex.NewClient(cfg.RexBinary).OnServer(w.Rex), m)
		}); err != nil {
			return err
		}
		if !req.Spawn.DryRun {
			if err := os.MkdirAll(cfg.RunsDir, 0700); err != nil {
				return err
			}
		}
		req.Spawn.Prompt += "\n\nRemote Batch C only. Do not use iOS Simulator, xcodebuild, apple-lint, Docker or Mac UI. Report blocked if required. Use the exact run ID " + req.Spawn.ChatID + " for reports."
		return spawnHere(ctx, cfg, *req.Spawn, w)
	})
}

// Only check process liveness for capacity. Never inspect or close a handed-off pane.
func stillRunning(ctx context.Context, rc *rex.Client, m state.RunManifest) bool {
	proc, err := rc.BlockProcess(ctx, m.RexSessionID, m.RexBlockID)
	if err != nil {
		return !rex.IsBlockNotFound(err)
	}
	if proc.Foreground != nil {
		return !proc.Foreground.IsShell()
	}
	return proc.LastExit == nil
}

type workerSample struct {
	CPU      *float64        `json:"cpu_busy_30m"`
	Swap     *float64        `json:"swap_gb"`
	Pressure *float64        `json:"mem_pressure"`
	Sampled  time.Time       `json:"sampled_at"`
	Stale    bool            `json:"stale"`
	Load15   json.RawMessage `json:"load_15m"`
}

func readWorkerSample(raw []byte, now time.Time) (workerSample, error) {
	var s workerSample
	if err := json.Unmarshal(raw, &s); err != nil || s.Stale || now.Sub(s.Sampled) > 15*time.Minute || s.Sampled.After(now.Add(time.Minute)) ||
		s.CPU == nil || s.Swap == nil || s.Pressure == nil || *s.CPU < 0 || *s.Swap < 0 || *s.Pressure < 0 {
		return workerSample{}, errors.New("missing, invalid or stale worker load")
	}
	return s, nil
}

func decodeLoad15(raw []byte) (float64, error) {
	var load *float64
	if err := json.Unmarshal(raw, &load); err != nil || load == nil || *load < 0 {
		return 0, errors.New("invalid 15-minute worker load")
	}
	return *load, nil
}

func remoteLoad15(ctx context.Context, host string) (float64, error) {
	raw, err := viaSSH(ctx, host, "", "_builder", workerRequest{Load15: true})
	if err != nil {
		return 0, err
	}
	return decodeLoad15(raw)
}

func workerLoad15(ctx context.Context, cmd []string, fallback func(context.Context) (float64, error)) (float64, error) {
	raw, err := probe(ctx, cmd)
	if err != nil {
		return 0, err
	}
	sample, err := readWorkerSample(raw, time.Now())
	if err != nil {
		return 0, err
	}
	if sample.Load15 == nil {
		// Older probes omit the load average. Read it on this worker only.
		return fallback(ctx)
	}
	return decodeLoad15(sample.Load15)
}

func admit(raw []byte, runs []state.RunManifest, maxBuilders int, now time.Time, live func(state.RunManifest) bool) error {
	if maxBuilders <= 0 {
		maxBuilders = 2
	}
	sample, err := readWorkerSample(raw, now)
	if err != nil {
		return err
	}
	if *sample.CPU > 90 || *sample.Swap > 4 || *sample.Pressure > 60 {
		return fmt.Errorf("worker load refused: CPU %.1f%%, swap %.1f GB, pressure %.1f%%", *sample.CPU, *sample.Swap, *sample.Pressure)
	}
	n := 0
	for _, m := range runs {
		if m.Host != "" {
			continue
		}
		if m.Status == state.StatusRelinquished && live(m) || !m.IsTerminal() && m.Status != state.StatusKept {
			n++
		}
	}
	if n >= maxBuilders {
		return fmt.Errorf("worker already has %d builders (max_builders %d)", n, maxBuilders)
	}
	return nil
}

type reportRequest struct {
	Block string
	Args  []string
}

func forwardReport(ctx context.Context, w workerConfig, m state.RunManifest, args []string, status, summary, stage, pr string) error {
	if m.RexBlockID == "" {
		return errors.New("missing report controller")
	}
	out, err := viaSSH(ctx, w.Controller, w.ControllerRunner, "_report", reportRequest{m.RexBlockID, args})
	if err != nil {
		return err
	}
	fmt.Print(string(out))
	m.Status, m.Summary, m.Stage = state.RunStatus(status), summary, stage
	m.ReportedPID = 0
	if pr != "" {
		m.PR = pr
	}
	return state.Save(m)
}

type runIdentity struct{ ChatID, Block string }
type reapRequest struct {
	ControllerUpdated time.Time
	App               string
	Shipped, PurgeAt  int64
	runIdentity
	DryRun        bool
	WindowOnly    bool
	StopHeld      bool
	IncludeActive bool
	TTL           time.Duration
}

func remoteReapRequest(m state.RunManifest, opts reaper.Options) workerRequest {
	r := &reapRequest{
		runIdentity:       runIdentity{m.ChatID, m.RexBlockID},
		App:               m.App,
		ControllerUpdated: m.UpdatedAt,
		Shipped:           opts.Shipped,
		PurgeAt:           opts.PurgeAt,
		TTL:               opts.TTL,
		DryRun:            opts.DryRun,
		WindowOnly:        opts.WindowOnly,
		StopHeld:          opts.StopHeld,
		IncludeActive:     opts.IncludeActive,
	}
	if opts.WindowOnly {
		return workerRequest{CloseShipped: r}
	}
	return workerRequest{ReapV3: r}
}

func (r reapRequest) options(cfg config.Config, w *workerConfig) reaper.Options {
	rc := rex.NewClient(cfg.RexBinary).OnServer(w.Rex)
	return reaper.Options{
		Windows:      windowChecks(cfg, rc, checkLiveProcesses),
		WindowOnly:   r.WindowOnly,
		RunsDir:      cfg.RunsDir,
		WorkerChat:   r.ChatID,
		CheckBuilder: builderGuard(rc),
		Match: func(m state.RunManifest) bool {
			return m.App == r.App && (r.PurgeAt == 0 || (!m.CreatedAt.IsZero() && m.CreatedAt.UnixMilli() <= r.PurgeAt))
		},
		Shipped: r.Shipped,
		PurgeAt: r.PurgeAt,
		Check: func(ctx context.Context, m state.RunManifest) (int64, error) {
			raw, err := viaSSH(ctx, w.Controller, w.ControllerRunner, "_check-reap", r)
			var confirmed bool
			if err != nil || json.Unmarshal(raw, &confirmed) != nil || !confirmed {
				return 0, errors.New("controller refused cleanup")
			}
			return r.Shipped, nil
		},
		WorkerBlock:   r.Block,
		TTL:           r.TTL,
		DryRun:        r.DryRun,
		StopHeld:      r.StopHeld,
		IncludeActive: r.IncludeActive,
		CloseWindow:   rc.CloseWindow,
	}
}

func remoteReaper(cfg config.Config) reaper.RemoteSweep {
	return func(ctx context.Context, m state.RunManifest, opts reaper.Options) (reaper.Decision, error) {
		var d reaper.Decision
		if _, err := builderClient(cfg, rex.NewClient(cfg.RexBinary), m); err != nil {
			return d, err
		}
		raw, err := viaSSH(ctx, m.Host, "", "_builder", remoteReapRequest(m, opts))
		if err != nil {
			return d, err
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return d, err
		}
		if d.ChatID != m.ChatID {
			return d, errors.New("worker returned the wrong run")
		}
		if !opts.DryRun && d.Complete && m.Status != state.StatusReaped {
			before := m
			m.Status = state.StatusReaped
			err = state.SaveIfUnchanged(before, m)
		}
		return d, err
	}
}

func reapHere(ctx context.Context, cfg config.Config, w *workerConfig, r reapRequest) error {
	if !runID.MatchString(r.ChatID) || r.Block == "" {
		return errors.New("invalid remote run")
	}
	decisions, err := reaper.Sweep(ctx, r.options(cfg, w))
	if err != nil {
		return err
	}
	if len(decisions) == 0 && r.WindowOnly {
		return json.NewEncoder(os.Stdout).Encode(reaper.Decision{ChatID: r.ChatID, Action: "skipped", Reason: "window absent"})
	}
	if len(decisions) != 1 {
		return errors.New("no matching remote builder")
	}
	return json.NewEncoder(os.Stdout).Encode(decisions[0])
}
