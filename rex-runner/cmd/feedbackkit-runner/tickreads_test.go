package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

// tickPane is one Rex pane as the fake Rex serves it, to the per-block CLI reads and to a batched `rex do` read alike.
type tickPane struct {
	screen      string // what `rex capture --trim` prints
	gone        bool   // the block no longer exists
	transient   string // a Rex error that is not about the block, e.g. a timeout
	procFails   bool   // only the process read fails, with a timeout
	process     string // `rex block call process` JSON
	command     string // what ps prints for the foreground process
	status      string // the records array of `rex block call program_status`
	title       string
	skipInBatch bool // the batched read leaves this block out
}

// tickRex is a fake Rex that counts every Rex client the runner starts. With batch false it rejects `rex do` as a Rex
// without Lua scripts would, so the runner reads each block on its own.
type tickRex struct {
	mu    sync.Mutex
	panes map[string]*tickPane
	batch bool
	calls map[string]int
}

func newTickRex(batch bool) *tickRex {
	batchReads = newBatchReadState() // no backoff carried over from another test
	return &tickRex{
		panes: map[string]*tickPane{
			"block:coord": {screen: "⏺ coordinator\n❯ \n"},
			"block:orch":  {screen: "orchestrator\n> \n"},
		},
		batch: batch,
		calls: map[string]int{},
	}
}

func (f *tickRex) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

func (f *tickRex) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[kind]
}

func (f *tickRex) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = map[string]int{}
}

func notFoundErr(cmd, block string) error {
	return fmt.Errorf("rex %s: exit status 1 (Error: block target %q not found)", cmd, block)
}

func (p *tickPane) processJSON() string {
	if p.process != "" {
		return p.process
	}
	return `{"foreground":{"pid":1,"name":"claude","argv0":"claude"},"last_exit":null}`
}

func (p *tickPane) statusJSON() string {
	if p.status != "" {
		return p.status
	}
	return `[]`
}

func (f *tickRex) client() *rex.Client {
	return &rex.Client{Bin: "rex", Exec: f.exec}
}

func (f *tickRex) exec(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "/bin/ps" {
		f.calls["ps"]++
		for _, p := range f.panes {
			if p.command != "" && strings.Contains(p.processJSON(), `"pid":`+args[len(args)-1]+",") {
				return []byte(p.command), nil
			}
		}
		return []byte("claude\n"), nil
	}
	if name != "rex" || len(args) == 0 {
		f.calls["other"]++
		return nil, errors.New("unexpected command")
	}
	block := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-b" {
			block = args[i+1]
		}
	}
	switch {
	case args[0] == "ls":
		f.calls["ls"]++
		return []byte(`{"sessions":[{"session_id":"session:1","label":"feedback-loop"}]}`), nil
	case args[0] == "window" && args[1] == "ls":
		f.calls["window ls"]++
		return []byte(`{"windows":[{"window_id":"window:coord","label":"coordinator","focused_block_id":"block:coord"},` +
			`{"window_id":"window:orch","label":"orchestrator","focused_block_id":"block:orch"}]}`), nil
	case args[0] == "do":
		f.calls["do"]++
		if !f.batch {
			return nil, errors.New(`rex do: exit status 1 (Error: unknown command "do" for "rex")`)
		}
		return f.batchRead(stdin)
	case args[0] == "capture":
		f.calls["capture"]++
		p := f.panes[block]
		switch {
		case p == nil || p.gone:
			return nil, notFoundErr("capture", block)
		case p.transient != "":
			return nil, errors.New("rex capture: " + p.transient)
		}
		return []byte(p.screen), nil
	case args[0] == "block" && args[1] == "ls":
		f.calls["block ls"]++
		var blocks []string
		for id, p := range f.panes {
			if !p.gone {
				blocks = append(blocks, `{"block_id":"`+id+`"}`)
			}
		}
		slices.Sort(blocks)
		return []byte(`{"blocks":[` + strings.Join(blocks, ",") + `]}`), nil
	case args[0] == "block" && args[1] == "call":
		method := args[len(args)-1]
		f.calls[method]++
		p := f.panes[block]
		switch {
		case p == nil || p.gone:
			return nil, notFoundErr("block call", block)
		case p.transient != "":
			return nil, errors.New("rex block call: " + p.transient)
		case p.procFails && method == "process":
			return nil, errors.New("rex block call: timed out")
		}
		switch method {
		case "process":
			return []byte(p.processJSON()), nil
		case "program_status":
			return []byte(`{"records":` + p.statusJSON() + `}`), nil
		case "title":
			raw, _ := json.Marshal(map[string]string{"title": p.title})
			return raw, nil
		}
	}
	f.calls["other"]++
	return nil, fmt.Errorf("unexpected rex %v", args)
}

// batchRead answers `rex do` the way the batch script does on a live Rex: Lua drops null fields and returns an empty
// array as {}, a read of a missing block fails with code=not_found, and the screen arrives without its final newline.
func (f *tickRex) batchRead(stdin []byte) ([]byte, error) {
	var in struct {
		Targets []struct {
			S string `json:"s"`
			B string `json:"b"`
		} `json:"targets"`
		Capture bool `json:"capture"`
		Process bool `json:"process"`
		Status  bool `json:"status"`
		Title   bool `json:"title"`
	}
	if err := json.Unmarshal(stdin, &in); err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for i, t := range in.Targets {
		p := f.panes[t.B]
		if p != nil && p.skipInBatch {
			continue
		}
		r := map[string]any{"i": i + 1}
		read := func(key string, value func() any) {
			switch {
			case p == nil || p.gone:
				r[key+"e"] = fmt.Sprintf(`stream response "control-3" failed: block not found: %s (status=404 code=not_found)`, t.B)
			case p.transient != "":
				r[key+"e"] = `stream response "control-3" failed: timed out (status=504 code=timeout)`
			default:
				r[key] = value()
			}
		}
		if in.Capture {
			read("c", func() any { return map[string]any{"content": strings.TrimRight(p.screen, "\n")} })
		}
		if in.Process && p != nil && p.procFails {
			r["pe"] = `stream response "control-4" failed: timed out (status=504 code=timeout)`
		} else if in.Process {
			read("p", func() any {
				var v map[string]any
				_ = json.Unmarshal([]byte(p.processJSON()), &v)
				for k, x := range v {
					if x == nil {
						delete(v, k)
					}
				}
				return v
			})
		}
		if in.Status {
			read("s", func() any {
				if p.statusJSON() == "[]" {
					return map[string]any{"records": map[string]any{}}
				}
				return map[string]any{"records": json.RawMessage(p.statusJSON())}
			})
		}
		if in.Title {
			read("t", func() any { return map[string]any{"title": p.title} })
		}
		out = append(out, r)
	}
	return json.Marshal(out)
}

// tickWorker is a Worker that records the runner's pushes.
type tickWorker struct {
	mu      sync.Mutex
	agent   []string
	inspect []worker.RexInspectPane
}

func newTickWorker(t *testing.T) (*tickWorker, string) {
	t.Helper()
	w := &tickWorker{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		switch r.URL.Path {
		case "/runner/agent":
			w.agent = append(w.agent, string(raw))
		case "/runner/rex-inspect":
			var p worker.RexInspectPayload
			_ = json.Unmarshal(raw, &p)
			w.inspect = p.Panes
		}
		w.mu.Unlock()
		_, _ = rw.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return w, srv.URL
}

func tickConfig(t *testing.T, workerURL string) config.Config {
	root := t.TempDir()
	return config.Config{
		SessionName: "feedback-loop",
		CoordWindow: "coordinator",
		CoordDir:    filepath.Join(root, "coord"),
		StateDir:    filepath.Join(root, "state"),
		RunsDir:     filepath.Join(root, "runs"),
		WorkerURL:   workerURL,
		RunnerToken: "test-token",
	}
}

// seedTickRuns records active builders and finished runs whose panes are still open, as a busy runner has them.
func seedTickRuns(t *testing.T, cfg config.Config, f *tickRex, active, finished int) {
	t.Helper()
	now := time.Now().UTC()
	for i := range active + finished {
		chat := fmt.Sprintf("fb_tick_%02d", i)
		block := "block:" + chat
		m := state.RunManifest{
			ChatID: chat, App: "demo-app", Repo: "owner/repo", Dir: filepath.Join(cfg.RunsDir, chat),
			Agent: "codex", RexSessionID: "session:1", RexBlockID: block, Status: state.StatusActive,
			CreatedAt: now.Add(-time.Hour),
		}
		if i >= active {
			m.Status = state.StatusDone
		}
		if err := state.Save(m); err != nil {
			t.Fatal(err)
		}
		p := &tickPane{screen: "⏺ working on " + chat + "\n❯ \n"}
		p.status = `[{"state":"working","updated_at":"` + now.Format(time.RFC3339) + `"}]`
		if i%2 == 0 { // half the builders report a label; the rest leave the runner to read the tab title
			p.status = `[{"state":"working","title":"Running tests","updated_at":"` + now.Format(time.RFC3339) + `"}]`
		}
		f.panes[block] = p
	}
}

// One builder tick and one status tick, counted per Rex client, for several builder counts. Without the batched read
// (a Rex without `rex do`, or the runner before it) each builder costs its own capture, process and status clients
// on the builder tick, and each open run pane its own capture on the status tick.
func TestTickRexCallsPerBuilder(t *testing.T) {
	ctx := context.Background()
	for _, n := range []int{1, 5, 13} {
		for _, batch := range []bool{false, true} {
			t.Run(fmt.Sprintf("builders=%d batch=%v", n, batch), func(t *testing.T) {
				_, url := newTickWorker(t)
				cfg := tickConfig(t, url)
				f := newTickRex(batch)
				finished := 4 * n // finished runs whose panes stay open until the reaper
				seedTickRuns(t, cfg, f, n, finished)
				rc := f.client()

				checkBuilders(ctx, cfg, rc)
				builderTick := f.total()
				f.reset()
				if err := pushLiveStatus(ctx, cfg, rc, "idle", "idle", true); err != nil {
					t.Fatal(err)
				}
				statusTick := f.total()
				perMinute := 2*builderTick + 4*statusTick // builder tick every 30 s, status tick every 15 s
				t.Logf("builders=%d open runs=%d batch=%v: builder tick %d, status tick %d, %d Rex clients/min",
					n, n+finished, batch, builderTick, statusTick, perMinute)

				if !batch {
					// The one failed `rex do`, then the per-block reads current main makes. Half the builders also
					// read their title.
					if want := 1 + 3*n + n/2; builderTick != want {
						t.Errorf("per-block builder tick = %d Rex clients, want %d", builderTick, want)
					}
					// The failure holds batching off: the status tick and the next builder tick cost what main does.
					if want := 2 + 2 + n + finished; statusTick != want {
						t.Errorf("per-block status tick = %d Rex clients, want %d", statusTick, want)
					}
					f.reset()
					checkBuilders(ctx, cfg, rc)
					if got, want := f.total(), 3*n+n/2; got != want || f.count("do") != 0 {
						t.Errorf("next builder tick = %d Rex clients (%d batched), want %d and no batch", got, f.count("do"), want)
					}
					return
				}
				if builderTick != 1 {
					t.Errorf("batched builder tick = %d Rex clients, want 1", builderTick)
				}
				// Session list, window list, and one batched capture per 32 panes (open runs and the two tabs).
				if want := 2 + (n+finished+2+31)/32; statusTick != want {
					t.Errorf("batched status tick = %d Rex clients, want %d", statusTick, want)
				}
			})
		}
	}
}

// decisionCase is one builder state the watchdog must judge the same way whichever read path brought it.
type decisionCase struct {
	chat    string
	agent   string
	session string // the agent session ID; another pane that runs it is where the builder moved
	pane    tickPane
	stuck   string // a stuck reason recorded by an earlier tick
	expect  string // part of the stuck reason the watchdog must give; "" when it must give none
}

func decisionCases(now time.Time) []decisionCase {
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	working := func(extra string) string {
		return `[{"state":"working"` + extra + `,"updated_at":"` + at(0) + `"}]`
	}
	return []decisionCase{
		{chat: "fb_healthy_label", pane: tickPane{screen: "⏺ editing\n❯ \n", status: working(`,"title":"Running tests"`)}},
		{chat: "fb_healthy_title", pane: tickPane{screen: "⏺ editing\n❯ \n", status: working(""), title: "Building the app"}},
		{chat: "fb_no_status", pane: tickPane{screen: "⏺ editing\n❯ \n", title: "Reading code"}},
		{chat: "fb_dialog", pane: tickPane{screen: "Do you trust the files in this folder?\n ❯ 1. Yes\n\n Enter to confirm · Esc to cancel\n", status: working("")},
			expect: "waiting at a prompt"},
		{chat: "fb_agy_footer", agent: "agy", pane: tickPane{screen: "Thinking\n auto · running · esc to cancel\n", status: working("")}},
		{chat: "fb_idle_stale", pane: tickPane{screen: "done\n> \n", status: `[{"state":"done","updated_at":"` + at(20*time.Minute) + `"}]`},
			expect: "went done without reporting"},
		{chat: "fb_idle_grace", pane: tickPane{screen: "done\n> \n", status: `[{"state":"idle","updated_at":"` + at(5*time.Minute) + `"}]`}},
		{chat: "fb_exited_proc", pane: tickPane{screen: "bye\n", process: `{"foreground":null,"last_exit":{"exit_code":2,"error":"exit status 2"}}`},
			expect: "exited (code 2)"},
		{chat: "fb_tab_closed", pane: tickPane{gone: true}, expect: "tab closed without reporting"},
		{chat: "fb_blocked", pane: tickPane{screen: "⏺ asking\n", status: `[{"state":"blocked","kind":"permission","updated_at":"` + at(time.Minute) + `"}]`},
			expect: "waiting for permission"},
		{chat: "fb_errored", pane: tickPane{screen: "⏺ oops\n", status: `[{"state":"error","updated_at":"` + at(time.Minute) + `"}]`},
			expect: "reported an error"},
		{chat: "fb_exit_banner", pane: tickPane{screen: "work\n[process exited with code 0]\n", status: working("")},
			expect: "process exited without reporting"},
		{chat: "fb_transient", pane: tickPane{transient: "timed out"}},
		{chat: "fb_not_in_batch", pane: tickPane{skipInBatch: true, screen: "Pick one\n Enter to select · Esc to cancel\n", status: working("")},
			expect: "waiting at a prompt"},
		{chat: "fb_proc_timeout", pane: tickPane{screen: "⏺ editing\n", procFails: true, status: working(`,"title":"Linting"`)}},
		{chat: "fb_proc_timeout_exited", pane: tickPane{screen: "bye\n", procFails: true,
			process: `{"foreground":null,"last_exit":{"exit_code":1,"error":"exit status 1"}}`}},
		{chat: "fb_moved", session: "5b7e3a10-0000-4000-8000-00000000beef", pane: tickPane{gone: true}},
		{chat: "fb_moved_exited", session: "5b7e3a10-0000-4000-8000-00000000cafe",
			pane: tickPane{screen: "bye\n", process: `{"foreground":null,"last_exit":{"exit_code":143}}`}},
		{chat: "fb_recovered", stuck: "the builder went idle without reporting", pane: tickPane{screen: "⏺ back\n", status: working(`,"msg":"Fixing CI"`)}},
		{chat: "fb_task_records", pane: tickPane{screen: "⏺ tasks\n", status: `[{"state":"blocked","kind":"question","updated_at":"` + at(0) +
			`"},{"id":"ci","state":"working","title":"Watch CI","updated_at":"` + at(time.Minute) + `"}]`}, expect: "waiting for question"},
	}
}

// tickDecision is everything a builder tick decided about one builder: its recorded stuck reason and stage, the
// events it sent the coordinator, and the stages it pushed to the Worker.
type tickDecision struct {
	StuckReason string
	Stage       string
	Block       string // the pane the run follows
	Events      []string
	Pushes      []string
}

// runDecisionTick runs two builder ticks over the cases, through the per-block reads (batch false) or the batched
// read (batch true), and returns what they decided for each builder.
func runDecisionTick(t *testing.T, batch bool, now time.Time) (map[string]tickDecision, *tickRex) {
	t.Helper()
	oldTranscript := transcriptExists
	transcriptExists = func(string) bool { return true }
	t.Cleanup(func() { transcriptExists = oldTranscript })

	w, url := newTickWorker(t)
	cfg := tickConfig(t, url)
	f := newTickRex(batch)
	for i, c := range decisionCases(now) {
		agent := c.agent
		if agent == "" {
			agent = "codex"
		}
		block := "block:" + c.chat
		if c.session != "" { // an account switch resumed the session in a new pane
			f.panes[block+"_new"] = &tickPane{
				screen:  "⏺ resumed\n❯ \n",
				process: fmt.Sprintf(`{"foreground":{"pid":%d,"name":"claude","argv0":"claude"},"last_exit":null}`, 4000+i),
				command: "claude --resume " + c.session + "\n",
				status:  `[{"state":"working","title":"Resumed","updated_at":"` + now.Format(time.RFC3339) + `"}]`,
			}
		}
		if err := state.SaveChat(cfg.StateDir, state.ChatRecord{
			ChatID: c.chat, App: "demo-app", Login: "octocat", Working: true, Activity: ActivityBuilderWorking,
		}); err != nil {
			t.Fatal(err)
		}
		if err := state.Save(state.RunManifest{
			ChatID: c.chat, App: "demo-app", Repo: "owner/repo", Dir: filepath.Join(cfg.RunsDir, c.chat), Agent: agent,
			RexSessionID: "session:1", RexBlockID: block, Status: state.StatusActive, CreatedAt: now.Add(-time.Hour),
			StuckReason: c.stuck, SessionID: c.session,
		}); err != nil {
			t.Fatal(err)
		}
		pane := c.pane
		f.panes[block] = &pane
	}
	ctx := context.Background()
	checkBuilders(ctx, cfg, f.client())
	checkBuilders(ctx, cfg, f.client()) // a second tick must not repeat an event

	out := map[string]tickDecision{}
	for _, c := range decisionCases(now) {
		m, err := state.Load(filepath.Join(cfg.RunsDir, c.chat))
		if err != nil {
			t.Fatal(err)
		}
		out[c.chat] = tickDecision{StuckReason: m.StuckReason, Stage: m.Stage, Block: m.RexBlockID}
	}
	for _, target := range []inbox.Target{inbox.TargetMain, inbox.TargetOrchestrator} {
		events, _, err := inbox.ForTarget(cfg.StateDir, target).Pending()
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			d := out[ev.ChatID]
			d.Events = append(d.Events, ev.Kind+"/"+ev.Status+": "+ev.Summary)
			out[ev.ChatID] = d
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, raw := range w.agent {
		var body struct {
			ChatID   string  `json:"chatId"`
			Working  bool    `json:"isWorking"`
			Activity *string `json:"activity"`
		}
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		act := "<none>"
		if body.Activity != nil {
			act = *body.Activity
		}
		d := out[body.ChatID]
		d.Pushes = append(d.Pushes, fmt.Sprintf("working=%v %s", body.Working, act))
		out[body.ChatID] = d
	}
	return out, f
}

// The batched read must not change what the builder watchdog decides. The same builder states go through the per-block
// reads current main makes and through the batched read; for every builder the stuck reason, the stage, the
// builder_blocked event that nudges the coordinator, and the Worker pushes must be equal. Reaping is decided elsewhere
// (internal/reaper), from reads this change does not touch.
func TestBatchedReadKeepsBuilderDecisions(t *testing.T) {
	now := time.Now().UTC()
	perBlock, oldRex := runDecisionTick(t, false, now)
	batched, newRex := runDecisionTick(t, true, now)

	for _, c := range decisionCases(now) {
		old, cur := perBlock[c.chat], batched[c.chat]
		if !reflect.DeepEqual(old, cur) {
			t.Errorf("%s: per-block reads decided %+v, batched read decided %+v", c.chat, old, cur)
		}
		if c.expect == "" && cur.StuckReason != "" {
			t.Errorf("%s: flagged %q, want healthy", c.chat, cur.StuckReason)
		}
		if c.expect != "" && !strings.Contains(cur.StuckReason, c.expect) {
			t.Errorf("%s: stuck reason %q, want %q", c.chat, cur.StuckReason, c.expect)
		}
		if c.expect != "" && len(cur.Events) != 1 {
			t.Errorf("%s: %d coordinator events, want exactly 1: %v", c.chat, len(cur.Events), cur.Events)
		}
		if c.expect == "" && len(cur.Events) != 0 {
			t.Errorf("%s: coordinator events %v, want none", c.chat, cur.Events)
		}
	}
	if got := newRex.count("do"); got != 2 {
		t.Errorf("batched read ran %d times over two ticks, want 2", got)
	}
	for _, chat := range []string{"fb_moved", "fb_moved_exited"} {
		if got := batched[chat].Block; got != "block:"+chat+"_new" {
			t.Errorf("%s: run follows %q, want the pane its session moved to", chat, got)
		}
	}
	// Read on their own: the timed-out builder and the one the batch left out on both ticks, and the two panes builders
	// moved to on the first tick only; the second tick's batch reads them.
	if got := newRex.count("capture"); got != 6 {
		t.Errorf("batched path made %d captures of its own, want 6", got)
	}
	t.Logf("two builder ticks over %d builders: %d Rex clients per-block, %d batched",
		len(decisionCases(now)), oldRex.total(), newRex.total())
}

// The status tick's pane captures for the Worker's inspect view must be the same through either read path.
func TestBatchedReadKeepsInspectPanes(t *testing.T) {
	inspect := func(batch bool) ([]worker.RexInspectPane, *tickRex) {
		w, url := newTickWorker(t)
		cfg := tickConfig(t, url)
		f := newTickRex(batch)
		seedTickRuns(t, cfg, f, 3, 4)
		f.panes["block:fb_tick_01"].gone = true
		f.panes["block:fb_tick_04"].transient = "timed out"
		f.panes["block:fb_tick_05"].skipInBatch = true
		if err := pushLiveStatus(context.Background(), cfg, f.client(), "idle", "idle", true); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.inspect, f
	}
	perBlock, _ := inspect(false)
	batched, f := inspect(true)
	if !reflect.DeepEqual(perBlock, batched) {
		t.Fatalf("inspect panes differ:\nper-block %+v\nbatched   %+v", perBlock, batched)
	}
	if len(batched) != 7 { // coordinator, orchestrator, and the open runs but the gone and the timed-out one
		t.Fatalf("got %d panes, want 7", len(batched))
	}
	if got := f.count("capture"); got != 2 { // the timed-out pane and the one the batch left out
		t.Errorf("batched status tick made %d captures of its own, want 2", got)
	}
}
