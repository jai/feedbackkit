package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/eval"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

type stringListFlags []string

func (f *stringListFlags) String() string     { return strings.Join(*f, ",") }
func (f *stringListFlags) Set(v string) error { *f = append(*f, v); return nil }

func cmdEvalRecord(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("eval-record", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, `Record a strongly-typed BuilderRunEval to the FeedbackKit Worker (POST /evals).

Usage:
  feedbackkit-runner eval-record [flags]

Flags:
`)
		fs.PrintDefaults()
	}

	chatID := fs.String("chat", "", "FeedbackKit chat ID (e.g. fb_0123456789abcdef)")
	runID := fs.String("run", "", "builder run ID (defaults to --chat; auto-loads run.json when present)")
	app := fs.String("app", "", "app slug (auto-filled from run.json or chat record)")
	repo := fs.String("repo", "", "target repository owner/repo (auto-filled from run.json or chat record)")
	requestedAgent := fs.String("requested-agent", "", "user-requested agent (auto-filled from run.json or chat record)")
	requestedModel := fs.String("requested-model", "", "user-requested model (auto-filled from run.json or chat record)")
	actualAgent := fs.String("actual-agent", "", "actual builder agent that executed the run (auto-filled from run.json)")
	actualModel := fs.String("actual-model", "", "actual builder model that executed the run (auto-filled from run.json)")
	requestedEffort := fs.String("requested-effort", "", "reasoning effort the spawn asked for (auto-filled from run.json)")
	actualEffort := fs.String("actual-effort", "", "reasoning effort the builder ran at (auto-filled from run.json)")
	overridden := fs.Bool("overridden", false, "true when coordinator/orchestrator overrode the requested agent or model")
	overrideReason := fs.String("override-reason", "", "reason for agent/model override (required when --overridden)")
	outcome := fs.String("outcome", "", "terminal outcome: shipped | blocked | abandoned")
	leadTimeSec := fs.Int("lead-time-seconds", -1, "run lead time in seconds (auto-computed from run.json created_at when omitted)")
	firstPassCI := fs.Bool("first-pass-ci", false, "true when CI passed on the first push without bounces")
	bounceCount := fs.Int("bounces", 0, "number of orchestrator bounces before terminal outcome")
	codeQuality := fs.Int("code-quality", 0, "rubric score 1..5 for code quality")
	specFit := fs.Int("spec-fit", 0, "rubric score 1..5 for spec adherence")
	proofQuality := fs.Int("proof-quality", 0, "rubric score 1..5 for test and visual proof quality")
	notes := fs.String("notes", "", "optional reviewer notes")
	rawJSON := fs.String("json", "", "optional full BuilderRunEval JSON payload (flags override fields)")
	jsonFile := fs.String("json-file", "", "optional path to BuilderRunEval JSON file ('-' reads stdin)")
	dryRun := fs.Bool("dry-run", false, "validate and print JSON payload without posting to Worker")

	var ciFailuresFlag stringListFlags
	fs.Var(&ciFailuresFlag, "ci-failure", "repeatable CI failure: workflow|job|category|recovered_in_bounces[|note] or JSON")
	var fuckupsFlag stringListFlags
	fs.Var(&fuckupsFlag, "fuckup", "repeatable model fuckup: kind|severity[|note] or JSON")
	var shippedRefsFlag stringListFlags
	fs.Var(&shippedRefsFlag, "shipped-ref", "repeatable shipped commit/PR/tag reference")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	record, err := loadEvalRecordBase(*rawJSON, *jsonFile)
	if err != nil {
		return err
	}

	lookupRun := strings.TrimSpace(*runID)
	if lookupRun == "" {
		lookupRun = strings.TrimSpace(*chatID)
	}
	if lookupRun == "" {
		lookupRun = strings.TrimSpace(record.RunID)
	}
	if lookupRun != "" {
		if m, err := state.FindByChat(cfg.RunsDir, lookupRun); err == nil {
			applyManifestDefaults(&record, m)
		}
	}

	applyEvalFlags(&record, setFlags, evalFlagValues{
		chatID: *chatID, runID: *runID, app: *app, repo: *repo,
		requestedAgent: *requestedAgent, requestedModel: *requestedModel,
		actualAgent: *actualAgent, actualModel: *actualModel,
		requestedEffort: *requestedEffort, actualEffort: *actualEffort,
		overridden: *overridden, overrideReason: *overrideReason,
		outcome: *outcome, leadTimeSec: *leadTimeSec,
		firstPassCI: *firstPassCI, bounceCount: *bounceCount,
		codeQuality: *codeQuality, specFit: *specFit, proofQuality: *proofQuality,
		notes: *notes,
	})

	for _, spec := range ciFailuresFlag {
		item, err := eval.ParseCIFailureFlag(spec)
		if err != nil {
			return err
		}
		record.CIFailures = append(record.CIFailures, item)
	}
	for _, spec := range fuckupsFlag {
		item, err := eval.ParseFuckupFlag(spec)
		if err != nil {
			return err
		}
		record.ModelFuckups = append(record.ModelFuckups, item)
	}
	for _, ref := range shippedRefsFlag {
		if trimmed := strings.TrimSpace(ref); trimmed != "" {
			record.ShippedRefs = append(record.ShippedRefs, trimmed)
		}
	}

	if record.RunID == "" && record.ChatID != "" {
		record.RunID = record.ChatID
	}
	if record.ChatID == "" && record.RunID != "" {
		if base := baseFeedbackChatID(record.RunID); base != "" {
			record.ChatID = base
		} else {
			record.ChatID = record.RunID
		}
	}
	if record.App == "" || record.Repo == "" || record.RequestedAgent == nil || record.RequestedModel == nil {
		lookupChat := baseFeedbackChatID(record.ChatID)
		if lookupChat == "" {
			lookupChat = record.ChatID
		}
		if lookupChat != "" {
			if rec, err := state.LoadChat(cfg.StateDir, lookupChat); err == nil {
				if record.App == "" {
					record.App = rec.App
				}
				if record.Repo == "" {
					record.Repo = rec.Repo
				}
				if record.RequestedAgent == nil && rec.PreferredAgent != "" {
					record.RequestedAgent = eval.StringPtr(rec.PreferredAgent)
				}
				if record.RequestedModel == nil && rec.PreferredModel != "" {
					record.RequestedModel = eval.StringPtr(rec.PreferredModel)
				}
			}
		}
	}

	record.Normalize()
	if err := record.Validate(); err != nil {
		return err
	}

	if *dryRun {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(record)
	}
	if cfg.WorkerURL == "" || cfg.RunnerToken == "" {
		return errors.New("FEEDBACKKIT_URL and FEEDBACKKIT_RUNNER_TOKEN are required")
	}
	wc := worker.NewClient(cfg.WorkerURL, cfg.RunnerToken)
	if err := wc.PostEval(ctx, record); err != nil {
		return err
	}
	fmt.Printf("recorded eval run=%s chat=%s model=%s/%s outcome=%s scores=%d/%d/%d\n",
		record.RunID, record.ChatID, record.ActualAgent, record.ActualModel,
		record.Outcome, record.CodeQuality, record.SpecFit, record.ProofQuality)
	return nil
}

type evalFlagValues struct {
	chatID, runID, app, repo       string
	requestedAgent, requestedModel string
	actualAgent, actualModel       string
	requestedEffort, actualEffort  string
	overridden                     bool
	overrideReason                 string
	outcome                        string
	leadTimeSec                    int
	firstPassCI                    bool
	bounceCount                    int
	codeQuality, specFit           int
	proofQuality                   int
	notes                          string
}

func loadEvalRecordBase(rawJSON, jsonFile string) (eval.BuilderRunEval, error) {
	var record eval.BuilderRunEval
	var data []byte
	switch {
	case strings.TrimSpace(jsonFile) != "":
		if jsonFile == "-" {
			var err error
			data, err = io.ReadAll(os.Stdin)
			if err != nil {
				return record, fmt.Errorf("read eval stdin: %w", err)
			}
		} else {
			var err error
			data, err = os.ReadFile(jsonFile)
			if err != nil {
				return record, fmt.Errorf("read eval json file: %w", err)
			}
		}
	case strings.TrimSpace(rawJSON) != "":
		data = []byte(rawJSON)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &record); err != nil {
			return record, fmt.Errorf("parse eval json: %w", err)
		}
	}
	return record, nil
}

func applyManifestDefaults(record *eval.BuilderRunEval, m state.RunManifest) {
	if record.RunID == "" {
		record.RunID = m.ChatID
	}
	if record.ChatID == "" {
		if base := baseFeedbackChatID(m.ChatID); base != "" {
			record.ChatID = base
		} else {
			record.ChatID = m.ChatID
		}
	}
	if record.App == "" {
		record.App = m.App
	}
	if record.Repo == "" {
		record.Repo = m.Repo
	}
	if record.RequestedAgent == nil && m.RequestedAgent != "" {
		record.RequestedAgent = eval.StringPtr(m.RequestedAgent)
	}
	if record.RequestedModel == nil && m.RequestedModel != "" {
		record.RequestedModel = eval.StringPtr(m.RequestedModel)
	}
	if record.ActualAgent == "" {
		record.ActualAgent = m.Agent
	}
	if record.ActualModel == "" {
		record.ActualModel = m.Model
	}
	if record.RequestedEffort == nil && m.RequestedEffort != "" {
		record.RequestedEffort = eval.StringPtr(m.RequestedEffort)
	}
	if record.ActualEffort == nil && m.Effort != "" {
		record.ActualEffort = eval.StringPtr(m.Effort)
	}
	if !record.OverriddenByAgent && m.OverriddenByAgent {
		record.OverriddenByAgent = true
		if record.OverrideReason == nil && m.OverrideReason != "" {
			record.OverrideReason = eval.StringPtr(m.OverrideReason)
		}
	}
	if record.LeadTimeSeconds == nil && !m.CreatedAt.IsZero() {
		secs := int(time.Since(m.CreatedAt).Seconds())
		if secs < 0 {
			secs = 0
		}
		record.LeadTimeSeconds = &secs
	}
	if len(record.ShippedRefs) == 0 && strings.TrimSpace(m.PR) != "" {
		record.ShippedRefs = []string{strings.TrimSpace(m.PR)}
	}
}

func applyEvalFlags(record *eval.BuilderRunEval, set map[string]bool, v evalFlagValues) {
	if set["chat"] {
		record.ChatID = v.chatID
	}
	if set["run"] {
		record.RunID = v.runID
	}
	if set["app"] {
		record.App = v.app
	}
	if set["repo"] {
		record.Repo = v.repo
	}
	if set["requested-agent"] {
		record.RequestedAgent = eval.StringPtr(v.requestedAgent)
	}
	if set["requested-model"] {
		record.RequestedModel = eval.StringPtr(v.requestedModel)
	}
	if set["actual-agent"] {
		record.ActualAgent = v.actualAgent
	}
	if set["actual-model"] {
		record.ActualModel = v.actualModel
	}
	if set["requested-effort"] {
		record.RequestedEffort = eval.StringPtr(v.requestedEffort)
	}
	if set["actual-effort"] {
		record.ActualEffort = eval.StringPtr(v.actualEffort)
	}
	if set["overridden"] {
		record.OverriddenByAgent = v.overridden
	}
	if set["override-reason"] {
		record.OverrideReason = eval.StringPtr(v.overrideReason)
	}
	if set["outcome"] {
		record.Outcome = eval.Outcome(strings.TrimSpace(v.outcome))
	}
	if set["lead-time-seconds"] && v.leadTimeSec >= 0 {
		secs := v.leadTimeSec
		record.LeadTimeSeconds = &secs
	}
	if set["first-pass-ci"] {
		record.FirstPassCI = v.firstPassCI
	}
	if set["bounces"] {
		record.BounceCount = v.bounceCount
	}
	if set["code-quality"] {
		record.CodeQuality = v.codeQuality
	}
	if set["spec-fit"] {
		record.SpecFit = v.specFit
	}
	if set["proof-quality"] {
		record.ProofQuality = v.proofQuality
	}
	if set["notes"] {
		record.ReviewerNotes = eval.StringPtr(v.notes)
	}
}
