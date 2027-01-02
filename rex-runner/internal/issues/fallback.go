package issues

import (
	"context"
	"errors"
	"strings"
	"time"
)

// NamedJudge is one judge in a fallback order.
type NamedJudge struct {
	Name  string
	Judge Judge
}

// FallbackJudge asks each judge in turn until one answers. When all fail, its error names each judge's safe reason,
// for example "codex: usage limit until Dec 20th, 2026 4:09 AM; claude: not signed in".
type FallbackJudge []NamedJudge

// minFallbackTime is the least time a later judge is left when an earlier one may take the rest (a variable for tests).
var minFallbackTime = 30 * time.Second

func (f FallbackJudge) Ask(ctx context.Context, prompt string, images ...string) (string, error) {
	if len(f) == 0 {
		return "", errors.New("no issue judge configured")
	}
	var why []string
	var errs []error
	for i, nj := range f {
		if err := ctx.Err(); err != nil {
			why = append(why, nj.Name+": "+safeSummary(err))
			errs = append(errs, err)
			continue
		}
		attempt, cancel := ctx, context.CancelFunc(func() {})
		// A hung judge must not use up the time the next one needs.
		if dl, ok := ctx.Deadline(); ok && i < len(f)-1 {
			left := time.Until(dl)
			limit := left - minFallbackTime
			if left <= 2*minFallbackTime {
				limit = left / 2 // a short budget is shared
			}
			attempt, cancel = context.WithTimeout(ctx, limit)
		}
		out, err := nj.Judge.Ask(attempt, prompt, images...)
		cancel()
		if err == nil {
			return out, nil
		}
		why = append(why, nj.Name+": "+safeSummary(err))
		errs = append(errs, err)
	}
	return "", &FallbackError{Summary: strings.Join(why, "; "), Errs: errs}
}

// FallbackError is every judge's failure, in order. Its text names each judge's safe reason.
type FallbackError struct {
	Summary string
	Errs    []error
}

func (e *FallbackError) Error() string   { return e.Summary }
func (e *FallbackError) Unwrap() []error { return e.Errs }

// RejectedByJudge says a judge answered the call with a failure of its own (an error result, an empty answer, a
// failed exit): not a usage limit, a missing sign-in or CLI, a timeout or a canceled call. For a fallback, any judge
// that did.
func RejectedByJudge(err error) bool {
	var fe *FallbackError
	if errors.As(err, &fe) {
		for _, e := range fe.Errs {
			if RejectedByJudge(e) {
				return true
			}
		}
		return false
	}
	var je *JudgeError
	return errors.As(err, &je) && je.Reason == FailOther
}

// safeSummary is a judge error's reason. Only a JudgeError is known to be free of run output; any other error is
// named by its kind alone.
func safeSummary(err error) string {
	var je *JudgeError
	switch {
	case errors.As(err, &je):
		return je.Summary()
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "failed"
}
