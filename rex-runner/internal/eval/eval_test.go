package eval

import "testing"

func validEval() BuilderRunEval {
	lead := 420
	return BuilderRunEval{
		ChatID:            "fb_0123456789abcdef",
		RunID:             "fb_0123456789abcdef_run1",
		App:               "notes",
		Repo:              "acme/notes",
		RequestedAgent:    StringPtr("claude"),
		RequestedModel:    StringPtr("claude-sonnet-4-6"),
		ActualAgent:       "claude",
		ActualModel:       "claude-sonnet-4-6",
		OverriddenByAgent: false,
		Outcome:           OutcomeShipped,
		LeadTimeSeconds:   &lead,
		FirstPassCI:       true,
		BounceCount:       0,
		CIFailures:        []CIFailure{},
		ModelFuckups:      []ModelFuckup{},
		CodeQuality:       5,
		SpecFit:           5,
		ProofQuality:      4,
		ShippedRefs:       []string{"acme/notes@1234567"},
		ReviewerNotes:     StringPtr("Solid build."),
	}
}

func TestBuilderRunEvalValidateAcceptsValidRecord(t *testing.T) {
	rec := validEval()
	rec.Normalize()
	if err := rec.Validate(); err != nil {
		t.Fatalf("expected valid record, got error: %v", err)
	}
}

func TestBuilderRunEvalValidateRejectsInvalidEnumsScoresAndOverride(t *testing.T) {
	t.Run("invalid outcome", func(t *testing.T) {
		rec := validEval()
		rec.Outcome = Outcome("merged")
		if err := rec.Validate(); err == nil {
			t.Fatal("expected error for invalid outcome")
		}
	})

	t.Run("rubric out of range", func(t *testing.T) {
		rec := validEval()
		rec.CodeQuality = 6
		if err := rec.Validate(); err == nil {
			t.Fatal("expected error for code_quality=6")
		}
	})

	t.Run("overridden without reason", func(t *testing.T) {
		rec := validEval()
		rec.OverriddenByAgent = true
		rec.OverrideReason = nil
		if err := rec.Validate(); err == nil {
			t.Fatal("expected error when overridden_by_agent=true without override_reason")
		}
	})

	t.Run("reason without override", func(t *testing.T) {
		rec := validEval()
		rec.OverriddenByAgent = false
		rec.OverrideReason = StringPtr("Unexpected reason")
		if err := rec.Validate(); err == nil {
			t.Fatal("expected error when overridden_by_agent=false with override_reason")
		}
	})
}

func TestParseFlagHelpers(t *testing.T) {
	ci, err := ParseCIFailureFlag("test-ui-kit|ios|ui|1|Clipped chip")
	if err != nil {
		t.Fatalf("unexpected ci flag error: %v", err)
	}
	if ci.Workflow != "test-ui-kit" || ci.Job != "ios" || ci.Category != CIFailureUI || ci.RecoveredInBounces != 1 || ci.Note == nil || *ci.Note != "Clipped chip" {
		t.Fatalf("unexpected ci parsed value: %+v", ci)
	}

	ciJSON, err := ParseCIFailureFlag(`{"workflow":"lint-kit","job":"check","category":"lint","recovered_in_bounces":0}`)
	if err != nil {
		t.Fatalf("unexpected ci json error: %v", err)
	}
	if ciJSON.Category != CIFailureLint {
		t.Fatalf("expected lint category, got %+v", ciJSON)
	}

	if _, err := ParseCIFailureFlag("lint-kit|check|bogus|1"); err == nil {
		t.Fatal("expected invalid ci category error")
	}

	fk, err := ParseFuckupFlag("missed_spec|high|Forgot dark mode border")
	if err != nil {
		t.Fatalf("unexpected fuckup flag error: %v", err)
	}
	if fk.Kind != FuckupMissedSpec || fk.Severity != SeverityHigh || fk.Note == nil || *fk.Note != "Forgot dark mode border" {
		t.Fatalf("unexpected fuckup parsed value: %+v", fk)
	}

	if _, err := ParseFuckupFlag("made_up|low"); err == nil {
		t.Fatal("expected invalid fuckup kind error")
	}
}

func TestValidateEffortLevels(t *testing.T) {
	for _, level := range append([]string{""}, Efforts...) {
		e := validEval()
		e.RequestedEffort, e.ActualEffort = StringPtr(level), StringPtr(level)
		e.Normalize()
		if err := e.Validate(); err != nil {
			t.Fatalf("effort %q: %v", level, err)
		}
	}
	for _, bad := range []string{"max", "minimal", "extreme"} {
		e := validEval()
		e.ActualEffort = StringPtr(bad)
		e.Normalize()
		if err := e.Validate(); err == nil {
			t.Fatalf("effort %q should be refused", bad)
		}
	}
}
