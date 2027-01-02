package issues_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/issues"
)

// The judge eval runs the real issue judge over testdata/judge-eval/cases.json: reports paraphrased from issues the
// judge got wrong (named in each case's "why"), with synthetic screenshots, and controls that must keep passing. It
// calls a model, so it is off in the unit run. To run it:
//
//	FEEDBACKKIT_JUDGE_EVAL=claude go test ./internal/issues -run TestJudgeEval -v
//
// FEEDBACKKIT_JUDGE_EVAL names the judges (claude, codex; comma-separated), on the models the runner uses by default
// unless FEEDBACKKIT_JUDGE_EVAL_CLAUDE_MODEL or FEEDBACKKIT_JUDGE_EVAL_CODEX_MODEL name others.
// FEEDBACKKIT_JUDGE_EVAL_CLAUDE_CONFIG_DIR picks the Claude account; FEEDBACKKIT_JUDGE_EVAL_CLAUDE_BIN and
// FEEDBACKKIT_JUDGE_EVAL_CODEX_BIN stand in for the CLIs. FEEDBACKKIT_JUDGE_EVAL_RUNS (default 3) is how
// many times each case runs; every run must pass.

type evalCase struct {
	Name    string   `json:"name"`
	Why     string   `json:"why"`
	App     string   `json:"app"`
	About   string   `json:"about"`
	Title   string   `json:"title"`
	Message string   `json:"message"`
	Images  []string `json:"images"`
	Want    struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
		Area  string `json:"area"`
		Never string `json:"never"`
	} `json:"want"`
}

func loadEvalCases(t *testing.T) []evalCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "judge-eval", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []evalCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// TestJudgeEvalCasesAreWellFormed runs in the unit run: every case loads, its patterns compile and its screenshots
// are pictures the judges read.
func TestJudgeEvalCasesAreWellFormed(t *testing.T) {
	for _, c := range loadEvalCases(t) {
		if c.Name == "" || c.Message == "" || (c.Want.Kind != issues.KindBug && c.Want.Kind != issues.KindRequest) {
			t.Errorf("case %+v", c)
		}
		for _, p := range []string{c.Want.Title, c.Want.Area, c.Want.Never} {
			if _, err := regexp.Compile(p); err != nil {
				t.Errorf("%s: %v", c.Name, err)
			}
		}
		paths := evalImages(c)
		if len(issues.JudgeImages(paths)) != len(paths) {
			t.Errorf("%s: a screenshot the judges cannot read: %v", c.Name, paths)
		}
	}
}

func evalImages(c evalCase) []string {
	var paths []string
	for _, name := range c.Images {
		paths = append(paths, filepath.Join("testdata", "judge-eval", name))
	}
	return paths
}

// evalCheck says what is wrong with one answer, or nothing.
func evalCheck(c evalCase, got issues.Classification) []string {
	var bad []string
	if got.Kind != c.Want.Kind {
		bad = append(bad, fmt.Sprintf("kind %s, want %s", got.Kind, c.Want.Kind))
	}
	if c.Want.Kind != issues.KindBug {
		return bad
	}
	if c.Want.Title != "" && !regexp.MustCompile(c.Want.Title).MatchString(got.Fields.Title) {
		bad = append(bad, fmt.Sprintf("title does not match %s", c.Want.Title))
	}
	if c.Want.Area != "" && !regexp.MustCompile(c.Want.Area).MatchString(got.Fields.Area) {
		bad = append(bad, fmt.Sprintf("area does not match %s", c.Want.Area))
	}
	// A field the public-repo gate holds back turns the whole public issue into the minimal one.
	gate, _ := issues.NewGate(nil, nil)
	for name, text := range map[string]string{"title": got.Fields.Title, "symptom": got.Fields.Symptom, "expected": got.Fields.Expected, "area": got.Fields.Area, "platform": got.Fields.Platform} {
		if why := gate.Check(text); len(why) > 0 {
			bad = append(bad, fmt.Sprintf("the gate holds back the %s (%s)", name, strings.Join(why, ", ")))
		}
	}
	if c.Want.Never != "" {
		never := regexp.MustCompile(c.Want.Never)
		for name, text := range map[string]string{"title": got.Fields.Title, "area": got.Fields.Area, "symptom": got.Fields.Symptom, "expected": got.Fields.Expected} {
			if m := never.FindString(text); m != "" {
				bad = append(bad, fmt.Sprintf("%s says %q", name, m))
			}
		}
	}
	return bad
}

func TestJudgeEval(t *testing.T) {
	which := strings.TrimSpace(os.Getenv("FEEDBACKKIT_JUDGE_EVAL"))
	if which == "" {
		t.Skip("calls a model: set FEEDBACKKIT_JUDGE_EVAL=claude (or codex) to run")
	}
	runs := 3
	if n, err := strconv.Atoi(os.Getenv("FEEDBACKKIT_JUDGE_EVAL_RUNS")); err == nil && n > 0 {
		runs = n
	}
	cases := loadEvalCases(t)
	for _, name := range strings.Split(which, ",") {
		name = strings.TrimSpace(name)
		var usage []issues.Usage
		var judge issues.Judge
		model := ""
		switch name {
		case "claude":
			model = envOr("FEEDBACKKIT_JUDGE_EVAL_CLAUDE_MODEL", config.DefaultIssueClaudeModel)
			judge = issues.ClaudeJudge{Bin: os.Getenv("FEEDBACKKIT_JUDGE_EVAL_CLAUDE_BIN"), Model: model, ConfigDir: os.Getenv("FEEDBACKKIT_JUDGE_EVAL_CLAUDE_CONFIG_DIR"),
				OnUsage: func(u issues.Usage) { usage = append(usage, u) }}
		case "codex":
			model = envOr("FEEDBACKKIT_JUDGE_EVAL_CODEX_MODEL", config.DefaultIssueModel)
			judge = issues.CodexJudge{Bin: os.Getenv("FEEDBACKKIT_JUDGE_EVAL_CODEX_BIN"), Model: model}
		default:
			t.Fatalf("unknown judge %q", name)
		}
		passed, total := 0, 0
		for _, c := range cases {
			t.Run(name+"/"+c.Name, func(t *testing.T) {
				for i := 1; i <= runs; i++ {
					total++
					before := len(usage)
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					got, err := issues.Classify(ctx, judge, issues.Report{App: c.App, About: c.About, Title: c.Title, Text: c.Message, Images: evalImages(c)})
					cancel()
					if err != nil {
						t.Errorf("run %d: %v", i, err)
						continue
					}
					tokens := ""
					if len(usage) > before {
						u := usage[len(usage)-1]
						tokens = fmt.Sprintf(" tokens_in=%d tokens_out=%d cost_usd=%.4f", u.AllInput(), u.OutputTokens, u.CostUSD)
					}
					bad := evalCheck(c, got)
					verdict := "PASS"
					if len(bad) > 0 {
						verdict = "FAIL"
						t.Errorf("run %d: %s", i, strings.Join(bad, "; "))
					} else {
						passed++
					}
					t.Logf("EVAL %s judge=%s model=%s case=%s run=%d kind=%s title=%q area=%q%s", verdict, name, model, c.Name, i, got.Kind, got.Fields.Title, got.Fields.Area, tokens)
				}
			})
		}
		t.Logf("EVAL SUMMARY judge=%s model=%s passed=%d/%d%s", name, model, passed, total, meanUsage(usage))
	}
}

func meanUsage(us []issues.Usage) string {
	if len(us) == 0 {
		return ""
	}
	var in, out int
	var cost float64
	for _, u := range us {
		in, out, cost = in+u.AllInput(), out+u.OutputTokens, cost+u.CostUSD
	}
	n := len(us)
	return fmt.Sprintf(" mean_tokens_in=%d mean_tokens_out=%d mean_cost_usd=%.4f", in/n, out/n, cost/float64(n))
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
