package main

import (
	"context"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/inbox"
	"github.com/jai/feedbackkit/rex-runner/internal/rex"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

const (
	ActivityQueuedForCoordinator  = "Queued for coordinator"
	ActivityCoordinatorReviewing  = "Coordinator reviewing"
	ActivityQueuedForOrchestrator = "Queued for orchestrator"
	ActivityOrchestratorReviewing = "Orchestrator reviewing"
	ActivityOrchestratorVerifying = "Orchestrator verifying"
	ActivityBuilderStarting       = "Builder starting"
	ActivityBuilderWorking        = "Building"
	ActivityBuilderWaiting        = "Builder waiting for input"
	ActivityBuilderWaitingPerm    = "Builder waiting for permission"
	ActivityBuilderWaitingAuth    = "Builder waiting for auth"
	ActivityBuilderStalled        = "Builder stalled"
	ActivityQueuedForVerification = "Queued for verification"
	ActivityCoordinatorVerifying  = "Coordinator verifying"

	maxActivityUTF16Units = 80
	builderUpdateInterval = 15 * time.Second
)

var (
	ansiCSIRegex = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSCRegex = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

// normalizeActivity strips ANSI escape sequences, collapses whitespace, and caps
// the string to the Worker's 80 UTF-16 code unit activity limit.
func normalizeActivity(s string) string {
	s = ansiOSCRegex.ReplaceAllString(s, "")
	s = ansiCSIRegex.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	if len(utf16.Encode([]rune(s))) <= maxActivityUTF16Units {
		return s
	}
	var b strings.Builder
	units := 0
	for _, r := range s {
		rLen := len(utf16.Encode([]rune{r}))
		if units+rLen+1 > maxActivityUTF16Units {
			break
		}
		b.WriteRune(r)
		units += rLen
	}
	return strings.TrimSpace(b.String()) + "…"
}

var genericBuilderLabels = map[string]bool{
	"claude":      true,
	"claude code": true,
	"codex":       true,
	"antigravity": true,
	"agy":         true,
	"shell":       true,
	"zsh":         true,
	"bash":        true,
	"sh":          true,
	"fish":        true,
	"terminal":    true,
	"rex":         true,
	"working":     true,
	"building":    true,
	"idle":        true,
	"done":        true,
}

func isSpinnerOrBullet(r rune) bool {
	if r >= 0x2800 && r <= 0x28FF { // Braille spinner runes
		return true
	}
	switch r {
	case '✳', '●', '⏺', '▸', '›', '·', '-', ':', '*', '•', '✓', '✔', '✗', '✕', '⏳', '⚙':
		return true
	default:
		return false
	}
}

// cleanBuilderLabel sanitizes an OSC 7501 title/msg or terminal title into a concise
// stage label, returning "" for generic program names, prompts, or bare file paths.
func cleanBuilderLabel(raw string) string {
	s := ansiOSCRegex.ReplaceAllString(raw, "")
	s = ansiCSIRegex.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return r == ' ' || isSpinnerOrBullet(r)
	})
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if genericBuilderLabels[strings.ToLower(s)] {
		return ""
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, "./") {
		return ""
	}
	if s == "$" || s == "%" || s == ">" || s == "❯" {
		return ""
	}
	return s
}

// isRunnerManagedActivity reports whether activity is empty or one of the runner's
// own lifecycle strings (as opposed to a custom coordinator --activity message).
func isRunnerManagedActivity(activity string) bool {
	act := strings.TrimSpace(activity)
	switch act {
	case "",
		ActivityQueuedForCoordinator,
		ActivityCoordinatorReviewing,
		ActivityQueuedForOrchestrator,
		ActivityOrchestratorReviewing,
		ActivityOrchestratorVerifying,
		ActivityBuilderStarting,
		ActivityBuilderWorking,
		ActivityBuilderWaiting,
		ActivityBuilderWaitingPerm,
		ActivityBuilderWaitingAuth,
		ActivityBuilderStalled,
		ActivityQueuedForVerification,
		ActivityCoordinatorVerifying:
		return true
	}
	return strings.HasPrefix(act, ActivityBuilderWorking+" · ")
}

// isPassingBuilderActivity reports whether activity only holds until the next builder event, so that event replaces it
// at once.
func isPassingBuilderActivity(activity string) bool {
	switch activity {
	case ActivityBuilderStarting, ActivityBuilderWaiting, ActivityBuilderWaitingPerm, ActivityBuilderWaitingAuth,
		ActivityBuilderStalled:
		return true
	}
	return false
}

type activityOpts struct {
	onlyIfWorking          bool
	preserveCustomActivity bool
	limited                bool
	now                    time.Time
}

type activityOption func(*activityOpts)

func onlyIfWorking() activityOption {
	return func(o *activityOpts) { o.onlyIfWorking = true }
}

func preserveCustomActivity() activityOption {
	return func(o *activityOpts) { o.preserveCustomActivity = true }
}

// builderStageAt marks an update as a builder's stage seen at now. Unless it is urgent, it waits until the chat's
// activity is builderUpdateInterval old. The limit is the chat's, not the builder's: several builders can share a chat,
// and both the event stream and the periodic check report their stages.
func builderStageAt(now time.Time, urgent bool) activityOption {
	return func(o *activityOpts) { o.now, o.limited = now, !urgent }
}

// setChatActivity updates one chat's live working/activity state on disk and on the Worker.
// No-ops without calling the Worker when nothing changed, when Worker credentials are absent,
// or when the chat has no recorded routing metadata yet.
func setChatActivity(ctx context.Context, cfg config.Config, chatID string, working bool, activity string, opts ...activityOption) (bool, error) {
	followup := false
	if base := baseFeedbackChatID(chatID); base != "" {
		followup = base != strings.TrimSpace(chatID)
		chatID = base
	}
	if chatID == "" || cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return false, nil
	}
	o := activityOpts{now: time.Now()}
	for _, opt := range opts {
		opt(&o)
	}
	normAct := ""
	if working {
		normAct = normalizeActivity(activity)
	}
	changed := false
	err := state.WithChatLock(cfg.StateDir, chatID, func() error {
		rec, err := state.LoadChat(cfg.StateDir, chatID)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if rec.App == "" || rec.Login == "" {
			return nil
		}
		if o.onlyIfWorking && !rec.Working {
			return nil
		}
		if o.preserveCustomActivity && rec.Working && !isRunnerManagedActivity(rec.Activity) {
			return nil
		}
		if rec.Working == working && rec.Activity == normAct {
			return nil
		}
		if age := o.now.Sub(rec.ActivityAt); o.limited && age >= 0 && age < builderUpdateInterval &&
			!isPassingBuilderActivity(rec.Activity) {
			return nil
		}

		msgs := make([]worker.AgentMessage, 0, len(rec.Messages))
		for _, m := range rec.Messages {
			msgs = append(msgs, worker.AgentMessage{ID: m.ID, Text: m.Text, At: m.At})
		}
		var actPtr *string
		if normAct != "" {
			s := normAct
			actPtr = &s
		}
		wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
		payload := worker.AgentSidePayload{
			App:              rec.App,
			Login:            rec.Login,
			Chat:             rec.ChatID,
			Messages:         msgs,
			IsWorking:        working,
			Activity:         actPtr,
			Thread:           nil,
			// Older Workers replace the entire snapshot, even for follow-up activity.
			Shipped:          rec.Shipped,
			FollowupActivity: followup,
			Asks:             rec.Asks,
		}
		if err := wc.PostAgent(ctx, payload); err != nil {
			return err
		}
		rec.Working = working
		rec.Activity = normAct
		rec.ActivityAt = o.now.UTC()
		if err := state.SaveChat(cfg.StateDir, rec); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}

// drainActivityForEvent maps one main-inbox event delivered to Tab 1 into the
// live activity string that chat should display once the coordinator has received it.
func drainActivityForEvent(ev inbox.Event) (string, bool) {
	return drainActivityForTargetEvent(inbox.TargetMain, ev)
}

// drainActivityForTargetEvent maps one drained inbox event for a specific layer target
// (main coordinator vs orchestrator) into its live chat activity string.
func drainActivityForTargetEvent(target inbox.Target, ev inbox.Event) (string, bool) {
	if ev.ChatID == "" {
		return "", false
	}
	if target == inbox.TargetOrchestrator {
		switch ev.Kind {
		case "main_brief", "builder_blocked":
			return ActivityOrchestratorReviewing, true
		case "builder_update":
			switch ev.Status {
			case string(state.StatusDone):
				return ActivityOrchestratorVerifying, true
			case string(state.StatusFailed):
				return ActivityOrchestratorReviewing, true
			default:
				return "", false
			}
		default:
			return "", false
		}
	}
	switch ev.Kind {
	case "new_chat", "user_reply", "orchestrator_report", "builder_blocked":
		return ActivityCoordinatorReviewing, true
	case "builder_update":
		switch ev.Status {
		case string(state.StatusDone):
			return ActivityCoordinatorVerifying, true
		case string(state.StatusFailed):
			return ActivityCoordinatorReviewing, true
		default:
			return "", false
		}
	default:
		return "", false
	}
}

// updateDrainedChatActivities flips each chat whose main-inbox event was just delivered
// to Tab 1 to its active coordinator stage.
func updateDrainedChatActivities(ctx context.Context, cfg config.Config, events []inbox.Event) {
	updateDrainedChatActivitiesForTarget(ctx, cfg, inbox.TargetMain, events)
}

// updateDrainedChatActivitiesForTarget flips each chat whose inbox event was just delivered
// to target (main or orchestrator) to its active stage.
func updateDrainedChatActivitiesForTarget(ctx context.Context, cfg config.Config, target inbox.Target, events []inbox.Event) {
	if len(events) == 0 || cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return
	}
	var order []string
	latest := map[string]string{}
	for _, ev := range events {
		act, ok := drainActivityForTargetEvent(target, ev)
		if !ok {
			continue
		}
		if _, seen := latest[ev.ChatID]; !seen {
			order = append(order, ev.ChatID)
		}
		latest[ev.ChatID] = act
	}
	for _, chatID := range order {
		if _, err := setChatActivity(ctx, cfg, chatID, true, latest[chatID]); err != nil {
			log.Printf("update drained activity %s: %v", chatID, err)
		}
	}
}

// updateDelegateActivity sets a delegated chat's live activity to "Queued for orchestrator"
// unless explicitActivity is supplied or the coordinator already set a custom working message.
func updateDelegateActivity(ctx context.Context, cfg config.Config, chatID, explicitActivity string) error {
	if act := normalizeActivity(explicitActivity); act != "" {
		_, err := setChatActivity(ctx, cfg, chatID, true, act)
		return err
	}
	_, err := setChatActivity(ctx, cfg, chatID, true, ActivityQueuedForOrchestrator, preserveCustomActivity())
	return err
}

// updateSpawnActivity sets a newly spawned builder's initial live activity.
// When explicitActivity is empty, it sets "Builder starting" unless the coordinator
// already supplied a custom working activity for the chat.
func updateSpawnActivity(ctx context.Context, cfg config.Config, chatID, explicitActivity string) error {
	if act := normalizeActivity(explicitActivity); act != "" {
		_, err := setChatActivity(ctx, cfg, chatID, true, act)
		return err
	}
	_, err := setChatActivity(ctx, cfg, chatID, true, ActivityBuilderStarting, preserveCustomActivity())
	return err
}

// updateReportActivity updates the chat's live activity when a builder calls `rex-runner report`.
func updateReportActivity(ctx context.Context, cfg config.Config, chatID, status, stage string) error {
	switch state.RunStatus(status) {
	case state.StatusDone:
		_, err := setChatActivity(ctx, cfg, chatID, true, ActivityQueuedForVerification)
		return err
	case state.StatusBlocked, state.StatusFailed:
		_, err := setChatActivity(ctx, cfg, chatID, true, ActivityQueuedForCoordinator)
		return err
	case state.StatusActive:
		if norm := normalizeActivity(stage); norm != "" {
			_, err := setChatActivity(ctx, cfg, chatID, true, norm, onlyIfWorking())
			return err
		}
	}
	return nil
}

func builderBlockedActivity(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "permission":
		return ActivityBuilderWaitingPerm
	case "auth":
		return ActivityBuilderWaitingAuth
	default:
		return ActivityBuilderWaiting
	}
}

// deriveBuilderActivity returns the live activity string for an active builder from its
// run.json stage, OSC 7501 status record, and terminal title. specific is true when the
// activity carries concrete stage detail (or a blocked state) rather than generic "Building".
func deriveBuilderActivity(m state.RunManifest, ps *rex.ProgramStatusRecord, blockTitle string) (string, bool) {
	if ps != nil && ps.State == "blocked" {
		return builderBlockedActivity(ps.Kind), true
	}
	if stage := normalizeActivity(m.Stage); stage != "" && !isRunnerManagedActivity(stage) {
		return stage, true
	}
	if ps != nil && ps.State == "working" {
		if label := cleanBuilderLabel(ps.Title); label != "" {
			return normalizeActivity(ActivityBuilderWorking + " · " + label), true
		}
		if label := cleanBuilderLabel(ps.Msg); label != "" {
			return normalizeActivity(ActivityBuilderWorking + " · " + label), true
		}
		if label := cleanBuilderLabel(blockTitle); label != "" {
			return normalizeActivity(ActivityBuilderWorking + " · " + label), true
		}
		return ActivityBuilderWorking, false
	}
	if ps == nil {
		if label := cleanBuilderLabel(blockTitle); label != "" {
			return normalizeActivity(ActivityBuilderWorking + " · " + label), true
		}
	}
	return "", false
}

// primaryStatusRecord selects the most relevant OSC 7501 record (root record first,
// otherwise the newest record) from a block's program_status list.
func primaryStatusRecord(records []rex.ProgramStatusRecord) *rex.ProgramStatusRecord {
	if len(records) == 0 {
		return nil
	}
	best := &records[0]
	for i := range records {
		if records[i].ID == "" {
			return &records[i]
		}
		if records[i].UpdatedAt.After(best.UpdatedAt) {
			best = &records[i]
		}
	}
	return best
}

// builderTracker turns live OSC 7501 builder events inside `serve` into stage updates. setChatActivity limits how
// often a chat's stage changes.
type builderTracker struct {
	mu         sync.Mutex
	blockToDir map[string]string
	now        func() time.Time
}

func newBuilderTracker() *builderTracker {
	return &builderTracker{
		blockToDir: map[string]string{},
		now:        time.Now,
	}
}

func (t *builderTracker) findRunByBlock(runsDir, blockID string) (state.RunManifest, bool) {
	if blockID == "" || runsDir == "" {
		return state.RunManifest{}, false
	}
	t.mu.Lock()
	dir := t.blockToDir[blockID]
	t.mu.Unlock()
	if dir != "" {
		if m, err := state.Load(dir); err == nil && m.RexBlockID == blockID {
			if m.Status == state.StatusActive {
				return m, true
			}
			t.mu.Lock()
			delete(t.blockToDir, blockID)
			t.mu.Unlock()
			return state.RunManifest{}, false
		}
	}
	runs, err := state.ListAll(runsDir)
	if err != nil {
		return state.RunManifest{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range runs {
		if r.Status == state.StatusActive && r.RexBlockID != "" {
			t.blockToDir[r.RexBlockID] = r.Dir
		}
	}
	if dir = t.blockToDir[blockID]; dir != "" {
		if m, err := state.Load(dir); err == nil && m.Status == state.StatusActive && m.RexBlockID == blockID {
			return m, true
		}
	}
	return state.RunManifest{}, false
}

// HandleStatusEvent processes one live OSC 7501 event from a builder block and pushes
// an updated stage to the Worker when it changes (debounced for rapid working events).
func (t *builderTracker) HandleStatusEvent(ctx context.Context, cfg config.Config, ev rex.ProgramStatusEvent) bool {
	if ev.BlockID == "" || cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return false
	}
	if ev.ID != "" {
		return false // a background task's status is not the builder's stage
	}
	if ev.State != "working" && ev.State != "blocked" {
		return false
	}
	m, ok := t.findRunByBlock(cfg.RunsDir, ev.BlockID)
	if !ok {
		return false
	}
	ps := &rex.ProgramStatusRecord{
		State:     ev.State,
		Kind:      ev.Kind,
		App:       ev.App,
		Title:     ev.Title,
		Msg:       ev.Msg,
		UpdatedAt: ev.UpdatedAt,
	}
	act, specific := deriveBuilderActivity(m, ps, "")
	if act == "" {
		return false
	}

	opts := []activityOption{onlyIfWorking(), builderStageAt(t.now(), ev.State == "blocked")}
	if !specific {
		opts = append(opts, preserveCustomActivity())
	}
	changed, err := setChatActivity(ctx, cfg, m.ChatID, true, act, opts...)
	if err != nil {
		log.Printf("builder live activity %s: %v", m.ChatID, err)
		return false
	}
	return changed
}
