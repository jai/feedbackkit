package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Outcome is the closed terminal disposition of an evaluated builder run.
type Outcome string

const (
	OutcomeShipped   Outcome = "shipped"
	OutcomeBlocked   Outcome = "blocked"
	OutcomeAbandoned Outcome = "abandoned"
)

func (o Outcome) Valid() bool {
	switch o {
	case OutcomeShipped, OutcomeBlocked, OutcomeAbandoned:
		return true
	default:
		return false
	}
}

// CIFailureCategory is the closed taxonomy for CI workflow failures observed during a run.
type CIFailureCategory string

const (
	CIFailureLint        CIFailureCategory = "lint"
	CIFailureUnit        CIFailureCategory = "unit"
	CIFailureIntegration CIFailureCategory = "integration"
	CIFailureUI          CIFailureCategory = "ui"
	CIFailureInfraFlake  CIFailureCategory = "infra_flake"
	CIFailureTimeout     CIFailureCategory = "timeout"
	CIFailureRelease     CIFailureCategory = "release"
	CIFailureDeploy      CIFailureCategory = "deploy"
	CIFailureOther       CIFailureCategory = "other"
)

func (c CIFailureCategory) Valid() bool {
	switch c {
	case CIFailureLint, CIFailureUnit, CIFailureIntegration, CIFailureUI,
		CIFailureInfraFlake, CIFailureTimeout, CIFailureRelease, CIFailureDeploy, CIFailureOther:
		return true
	default:
		return false
	}
}

// FuckupKind is the closed taxonomy for model mistakes observed during a builder run.
type FuckupKind string

const (
	FuckupHallucinatedAPI     FuckupKind = "hallucinated_api"
	FuckupMissedSpec          FuckupKind = "missed_spec"
	FuckupBrokeUnrelatedTest  FuckupKind = "broke_unrelated_test"
	FuckupPublicHygieneLeak   FuckupKind = "public_hygiene_leak"
	FuckupSkippedVerification FuckupKind = "skipped_verification"
	FuckupOverEngineered      FuckupKind = "over_engineered"
	FuckupLoopStall           FuckupKind = "loop_stall"
	FuckupWrongScope          FuckupKind = "wrong_scope"
	FuckupUIRegression        FuckupKind = "ui_regression"
)

func (k FuckupKind) Valid() bool {
	switch k {
	case FuckupHallucinatedAPI, FuckupMissedSpec, FuckupBrokeUnrelatedTest,
		FuckupPublicHygieneLeak, FuckupSkippedVerification, FuckupOverEngineered,
		FuckupLoopStall, FuckupWrongScope, FuckupUIRegression:
		return true
	default:
		return false
	}
}

// FuckupSeverity is the closed impact rating for a model fuckup entry.
type FuckupSeverity string

const (
	SeverityLow      FuckupSeverity = "low"
	SeverityMedium   FuckupSeverity = "medium"
	SeverityHigh     FuckupSeverity = "high"
	SeverityCritical FuckupSeverity = "critical"
)

func (s FuckupSeverity) Valid() bool {
	switch s {
	case SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical:
		return true
	default:
		return false
	}
}

// CIFailure records one workflow failure encountered during a builder run.
type CIFailure struct {
	Workflow           string            `json:"workflow"`
	Job                string            `json:"job"`
	Category           CIFailureCategory `json:"category"`
	RecoveredInBounces int               `json:"recovered_in_bounces"`
	Note               *string           `json:"note,omitempty"`
}

// ModelFuckup records one classified builder mistake and its severity.
type ModelFuckup struct {
	Kind     FuckupKind     `json:"kind"`
	Severity FuckupSeverity `json:"severity"`
	Note     *string        `json:"note,omitempty"`
}

// Efforts are the reasoning efforts an eval records, as the Worker takes them (worker/src/eval-domain.ts).
var Efforts = []string{"low", "medium", "high", "xhigh"}

// BuilderRunEval matches FeedbackKit Worker's `POST /evals` contract.
type BuilderRunEval struct {
	ChatID         string  `json:"chat_id"`
	RunID          string  `json:"run_id"`
	App            string  `json:"app"`
	Repo           string  `json:"repo"`
	RequestedAgent *string `json:"requested_agent"`
	RequestedModel *string `json:"requested_model"`
	ActualAgent    string  `json:"actual_agent"`
	ActualModel    string  `json:"actual_model"`
	// RequestedEffort is the reasoning effort the spawn asked for; ActualEffort the one the builder ran at. Nil: none,
	// the agent's own default.
	RequestedEffort   *string       `json:"requested_effort"`
	ActualEffort      *string       `json:"actual_effort"`
	OverriddenByAgent bool          `json:"overridden_by_agent"`
	OverrideReason    *string       `json:"override_reason"`
	Outcome           Outcome       `json:"outcome"`
	LeadTimeSeconds   *int          `json:"lead_time_seconds"`
	FirstPassCI       bool          `json:"first_pass_ci"`
	BounceCount       int           `json:"bounce_count"`
	CIFailures        []CIFailure   `json:"ci_failures"`
	ModelFuckups      []ModelFuckup `json:"model_fuckups"`
	CodeQuality       int           `json:"code_quality"`
	SpecFit           int           `json:"spec_fit"`
	ProofQuality      int           `json:"proof_quality"`
	ShippedRefs       []string      `json:"shipped_refs"`
	ReviewerNotes     *string       `json:"reviewer_notes"`
}

var (
	idRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,99}$`)
	appRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	repoRe  = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	agentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}$`)
)

// Normalize trims string fields, lowercases agent identifiers, and ensures non-nil slices.
func (e *BuilderRunEval) Normalize() {
	e.ChatID = strings.TrimSpace(e.ChatID)
	e.RunID = strings.TrimSpace(e.RunID)
	e.App = strings.TrimSpace(e.App)
	e.Repo = strings.TrimSpace(e.Repo)
	e.ActualAgent = strings.ToLower(strings.TrimSpace(e.ActualAgent))
	e.ActualModel = strings.TrimSpace(e.ActualModel)
	e.RequestedAgent = normalizeOptionalLower(e.RequestedAgent)
	e.RequestedModel = normalizeOptionalString(e.RequestedModel)
	e.RequestedEffort = normalizeOptionalLower(e.RequestedEffort)
	e.ActualEffort = normalizeOptionalLower(e.ActualEffort)
	e.OverrideReason = normalizeOptionalString(e.OverrideReason)
	e.ReviewerNotes = normalizeOptionalString(e.ReviewerNotes)
	if e.CIFailures == nil {
		e.CIFailures = []CIFailure{}
	}
	for i := range e.CIFailures {
		e.CIFailures[i].Workflow = strings.TrimSpace(e.CIFailures[i].Workflow)
		e.CIFailures[i].Job = strings.TrimSpace(e.CIFailures[i].Job)
		e.CIFailures[i].Note = normalizeOptionalString(e.CIFailures[i].Note)
	}
	if e.ModelFuckups == nil {
		e.ModelFuckups = []ModelFuckup{}
	}
	for i := range e.ModelFuckups {
		e.ModelFuckups[i].Note = normalizeOptionalString(e.ModelFuckups[i].Note)
	}
	if e.ShippedRefs == nil {
		e.ShippedRefs = []string{}
	}
	cleanedRefs := make([]string, 0, len(e.ShippedRefs))
	for _, ref := range e.ShippedRefs {
		if s := strings.TrimSpace(ref); s != "" {
			cleanedRefs = append(cleanedRefs, s)
		}
	}
	e.ShippedRefs = cleanedRefs
}

// Validate checks every closed enum, rubric bound, and override invariant before network submission.
func (e BuilderRunEval) Validate() error {
	var errs []string
	if !idRe.MatchString(e.ChatID) {
		errs = append(errs, fmt.Sprintf("chat_id %q is invalid", e.ChatID))
	}
	if !idRe.MatchString(e.RunID) {
		errs = append(errs, fmt.Sprintf("run_id %q is invalid", e.RunID))
	}
	if !appRe.MatchString(e.App) {
		errs = append(errs, fmt.Sprintf("app %q is invalid", e.App))
	}
	if !repoRe.MatchString(e.Repo) {
		errs = append(errs, fmt.Sprintf("repo %q must be owner/repo", e.Repo))
	}
	if e.RequestedAgent != nil && !agentRe.MatchString(*e.RequestedAgent) {
		errs = append(errs, fmt.Sprintf("requested_agent %q is invalid", *e.RequestedAgent))
	}
	if e.RequestedModel != nil && !modelRe.MatchString(*e.RequestedModel) {
		errs = append(errs, fmt.Sprintf("requested_model %q is invalid", *e.RequestedModel))
	}
	if !agentRe.MatchString(e.ActualAgent) {
		errs = append(errs, fmt.Sprintf("actual_agent %q is invalid", e.ActualAgent))
	}
	if !modelRe.MatchString(e.ActualModel) {
		errs = append(errs, fmt.Sprintf("actual_model %q is invalid", e.ActualModel))
	}
	for field, effort := range map[string]*string{"requested_effort": e.RequestedEffort, "actual_effort": e.ActualEffort} {
		if effort != nil && !slices.Contains(Efforts, *effort) {
			errs = append(errs, fmt.Sprintf("%s %q must be one of %s", field, *effort, strings.Join(Efforts, ", ")))
		}
	}
	if e.OverriddenByAgent && (e.OverrideReason == nil || strings.TrimSpace(*e.OverrideReason) == "") {
		errs = append(errs, "override_reason is required when overridden_by_agent is true")
	}
	if !e.OverriddenByAgent && e.OverrideReason != nil && strings.TrimSpace(*e.OverrideReason) != "" {
		errs = append(errs, "override_reason must be empty when overridden_by_agent is false")
	}
	if !e.Outcome.Valid() {
		errs = append(errs, fmt.Sprintf("outcome %q must be shipped, blocked, or abandoned", e.Outcome))
	}
	if e.LeadTimeSeconds != nil && *e.LeadTimeSeconds < 0 {
		errs = append(errs, "lead_time_seconds must be >= 0")
	}
	if e.BounceCount < 0 || e.BounceCount > 50 {
		errs = append(errs, fmt.Sprintf("bounce_count %d must be between 0 and 50", e.BounceCount))
	}
	if e.CodeQuality < 1 || e.CodeQuality > 5 {
		errs = append(errs, fmt.Sprintf("code_quality %d must be between 1 and 5", e.CodeQuality))
	}
	if e.SpecFit < 1 || e.SpecFit > 5 {
		errs = append(errs, fmt.Sprintf("spec_fit %d must be between 1 and 5", e.SpecFit))
	}
	if e.ProofQuality < 1 || e.ProofQuality > 5 {
		errs = append(errs, fmt.Sprintf("proof_quality %d must be between 1 and 5", e.ProofQuality))
	}
	for i, f := range e.CIFailures {
		if f.Workflow == "" || len(f.Workflow) > 120 {
			errs = append(errs, fmt.Sprintf("ci_failures[%d].workflow must be 1..120 chars", i))
		}
		if f.Job == "" || len(f.Job) > 120 {
			errs = append(errs, fmt.Sprintf("ci_failures[%d].job must be 1..120 chars", i))
		}
		if !f.Category.Valid() {
			errs = append(errs, fmt.Sprintf("ci_failures[%d].category %q is invalid", i, f.Category))
		}
		if f.RecoveredInBounces < 0 || f.RecoveredInBounces > 50 {
			errs = append(errs, fmt.Sprintf("ci_failures[%d].recovered_in_bounces must be 0..50", i))
		}
	}
	for i, f := range e.ModelFuckups {
		if !f.Kind.Valid() {
			errs = append(errs, fmt.Sprintf("model_fuckups[%d].kind %q is invalid", i, f.Kind))
		}
		if !f.Severity.Valid() {
			errs = append(errs, fmt.Sprintf("model_fuckups[%d].severity %q is invalid", i, f.Severity))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// ParseCIFailureFlag parses a `--ci-failure` value as either JSON or `workflow|job|category|recovered_in_bounces[|note]`.
func ParseCIFailureFlag(raw string) (CIFailure, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return CIFailure{}, errors.New("empty ci failure spec")
	}
	if strings.HasPrefix(trimmed, "{") {
		var out CIFailure
		if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
			return CIFailure{}, fmt.Errorf("parse ci failure json: %w", err)
		}
		out.Workflow = strings.TrimSpace(out.Workflow)
		out.Job = strings.TrimSpace(out.Job)
		out.Note = normalizeOptionalString(out.Note)
		if out.Workflow == "" || out.Job == "" || !out.Category.Valid() || out.RecoveredInBounces < 0 {
			return CIFailure{}, fmt.Errorf("invalid ci failure json %q", trimmed)
		}
		return out, nil
	}
	parts := strings.SplitN(trimmed, "|", 5)
	if len(parts) < 4 {
		return CIFailure{}, fmt.Errorf("ci failure %q must be workflow|job|category|recovered_in_bounces[|note] or JSON", raw)
	}
	bounces, err := strconv.Atoi(strings.TrimSpace(parts[3]))
	if err != nil || bounces < 0 {
		return CIFailure{}, fmt.Errorf("ci failure %q has invalid recovered_in_bounces %q", raw, parts[3])
	}
	cat := CIFailureCategory(strings.TrimSpace(parts[2]))
	if !cat.Valid() {
		return CIFailure{}, fmt.Errorf("ci failure %q has invalid category %q", raw, parts[2])
	}
	var note *string
	if len(parts) == 5 {
		if s := strings.TrimSpace(parts[4]); s != "" {
			note = &s
		}
	}
	return CIFailure{
		Workflow:           strings.TrimSpace(parts[0]),
		Job:                strings.TrimSpace(parts[1]),
		Category:           cat,
		RecoveredInBounces: bounces,
		Note:               note,
	}, nil
}

// ParseFuckupFlag parses a `--fuckup` value as either JSON or `kind|severity[|note]`.
func ParseFuckupFlag(raw string) (ModelFuckup, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ModelFuckup{}, errors.New("empty fuckup spec")
	}
	if strings.HasPrefix(trimmed, "{") {
		var out ModelFuckup
		if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
			return ModelFuckup{}, fmt.Errorf("parse fuckup json: %w", err)
		}
		out.Note = normalizeOptionalString(out.Note)
		if !out.Kind.Valid() || !out.Severity.Valid() {
			return ModelFuckup{}, fmt.Errorf("invalid fuckup json %q", trimmed)
		}
		return out, nil
	}
	parts := strings.SplitN(trimmed, "|", 3)
	if len(parts) < 2 {
		return ModelFuckup{}, fmt.Errorf("fuckup %q must be kind|severity[|note] or JSON", raw)
	}
	kind := FuckupKind(strings.TrimSpace(parts[0]))
	sev := FuckupSeverity(strings.TrimSpace(parts[1]))
	if !kind.Valid() {
		return ModelFuckup{}, fmt.Errorf("fuckup %q has invalid kind %q", raw, parts[0])
	}
	if !sev.Valid() {
		return ModelFuckup{}, fmt.Errorf("fuckup %q has invalid severity %q", raw, parts[1])
	}
	var note *string
	if len(parts) == 3 {
		if s := strings.TrimSpace(parts[2]); s != "" {
			note = &s
		}
	}
	return ModelFuckup{Kind: kind, Severity: sev, Note: note}, nil
}

// StringPtr returns nil for blank strings or a pointer to the trimmed value.
func StringPtr(raw string) *string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	return &s
}

func normalizeOptionalString(in *string) *string {
	if in == nil {
		return nil
	}
	return StringPtr(*in)
}

func normalizeOptionalLower(in *string) *string {
	if in == nil {
		return nil
	}
	s := strings.ToLower(strings.TrimSpace(*in))
	if s == "" {
		return nil
	}
	return &s
}
