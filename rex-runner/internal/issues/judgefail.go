package issues

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Why a judge failed. Only these codes and a validated retry time leave a failed run: a CLI's diagnostics can echo
// the prompt, which is private feedback, so raw stderr is never stored, logged or shown.
const (
	FailUsageLimit   = "usage_limit"
	FailAuth         = "auth"
	FailNotInstalled = "not_installed"
	FailTimeout      = "timeout"
	FailOther        = "other"
)

// JudgeError is a judge's failure, reduced to a safe reason.
type JudgeError struct {
	Judge  string // "codex" or "claude"
	Reason string // one of the Fail* codes
	// RetryAt is when a usage limit lifts, as the CLI wrote it, kept only when every word of it reads as a time.
	RetryAt string
	// Detail is a fixed phrase for FailOther, such as "exit status 1"; never text from the run.
	Detail string
}

func (e *JudgeError) Error() string { return e.Judge + ": " + e.Summary() }

// Summary says why, without the judge's name.
func (e *JudgeError) Summary() string {
	switch e.Reason {
	case FailUsageLimit:
		if e.RetryAt != "" {
			return "usage limit until " + e.RetryAt
		}
		return "usage limit"
	case FailAuth:
		return "not signed in"
	case FailNotInstalled:
		return "not installed"
	case FailTimeout:
		return "timed out"
	}
	if e.Detail != "" {
		return e.Detail
	}
	return "failed"
}

// ClassifyFailure turns a failed judge run into a safe reason. runErr is the run's error, ctxErr its context's error
// and diag what the CLI wrote (stderr, plus stdout for a CLI that reports errors there). Every line of diag that is
// part of prompt is dropped first, so an echoed prompt never steers the reason or supplies a retry time.
func ClassifyFailure(judge string, runErr, ctxErr error, diag, prompt string) *JudgeError {
	e := &JudgeError{Judge: judge, Reason: FailOther}
	switch {
	case errors.Is(runErr, exec.ErrNotFound), errors.Is(runErr, fs.ErrNotExist):
		e.Reason = FailNotInstalled
		return e
	case errors.Is(ctxErr, context.DeadlineExceeded):
		e.Reason = FailTimeout
		return e
	}
	text := diagnosticLines(withoutPrompt(diag, prompt))
	switch {
	case usageLimitText.MatchString(text):
		e.Reason, e.RetryAt = FailUsageLimit, retryTime(text)
		return e
	case authText.MatchString(text):
		e.Reason = FailAuth
		return e
	}
	var exit *exec.ExitError
	switch {
	case errors.As(runErr, &exit):
		e.Detail = exitDetail(exit)
	case errors.Is(ctxErr, context.Canceled):
		e.Detail = "canceled"
	}
	return e
}

var (
	usageLimitText = regexp.MustCompile(`(?i)usage limit|hit your (?:\w+ )?limit|rate[ -]limit|quota (?:exceeded|reached)|limit reached|out of credits|too many requests`)
	authText       = regexp.MustCompile(`(?i)not logged in|logged out|log ?in required|please (?:run )?/?log ?in|run \S+ login|invalid (?:api key|x-api-key|bearer)|authenticat|unauthori[sz]ed|\b401\b|token (?:has )?expired|oauth token|credentials? (?:not found|missing|expired)`)
	errorLine      = regexp.MustCompile(`(?i)^\s*(?:error|fatal)\b`)
	retryAt        = regexp.MustCompile(`(?im)(?:try again|retry) (?:at|after|in)\s+([^\n]{1,60}?)(?:\.\s|\.?$)|resets?(?: at)?\s+([^\n]{1,60}?)(?:\.\s|\.?$)`)
	limitEpoch     = regexp.MustCompile(`(?i)limit reached\|(\d{9,11})\b`)
	timeWord       = regexp.MustCompile(`(?i)^(?:\d{1,4}(?:st|nd|rd|th)?|\d{1,2}(?::\d{2}){1,2}(?:\s?[ap]m)?|\d{1,2}[ap]m|[ap]\.?m\.?|utc|gmt|z|[+-]\d{2}:?\d{2}|\d{4}-\d{2}-\d{2}(?:t\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:z|[+-]\d{2}:?\d{2})?)?|jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t|tember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?|mon(?:day)?|tue(?:s|sday)?|wed(?:nesday)?|thu(?:rs|rsday)?|fri(?:day)?|sat(?:urday)?|sun(?:day)?|at|on|in|and|seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|[0-9]+[smhd])$`)
	// zoneWord is an IANA zone in parentheses, such as (Europe/Berlin).
	zoneWord = regexp.MustCompile(`^\([A-Z][A-Za-z]+/[A-Z][A-Za-z_]+\)$`)
	// anchorWord is a word only a time has: a month, a clock time or a date.
	anchorWord = regexp.MustCompile(`(?i)^(?:\d{1,2}(?::\d{2}){1,2}|\d{1,2}[ap]m|\d{4}-\d{2}-\d{2}\S*|jan\w*|feb\w*|mar\w*|apr\w*|may|jun\w*|jul\w*|aug\w*|sep\w*|oct\w*|nov\w*|dec\w*)$`)
	bareNumber = regexp.MustCompile(`^\d+(?:st|nd|rd|th)?$`)
)

// withoutPrompt drops the lines of diag that are part of prompt (an echo, or the cut end of one).
func withoutPrompt(diag, prompt string) string {
	if strings.TrimSpace(prompt) == "" {
		return diag
	}
	var kept []string
	for _, l := range strings.Split(diag, "\n") {
		if t := strings.TrimSpace(l); t != "" && strings.Contains(prompt, t) {
			continue
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, "\n")
}

// diagnosticLines prefers the CLI's error lines, which come after any echoed prompt; with none, it reads everything.
func diagnosticLines(diag string) string {
	var errs []string
	for _, l := range strings.Split(diag, "\n") {
		if errorLine.MatchString(l) {
			errs = append(errs, l)
		}
	}
	if len(errs) > 0 {
		return strings.Join(errs, "\n")
	}
	return diag
}

// retryTime is when the limit lifts, or "" when the text gives none that reads as a time and nothing else.
func retryTime(text string) string {
	if m := limitEpoch.FindStringSubmatch(text); m != nil {
		if sec, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return time.Unix(sec, 0).UTC().Format("Jan 2, 2006 15:04 UTC")
		}
	}
	for _, m := range retryAt.FindAllStringSubmatch(text, -1) {
		cand := strings.TrimSpace(m[1] + m[2])
		if cand != "" && onlyTimeWords(cand) {
			return cand
		}
	}
	return ""
}

func onlyTimeWords(s string) bool {
	words := strings.Fields(strings.NewReplacer(",", " ", "·", " ").Replace(s))
	if len(words) == 0 || len(words) > 8 {
		return false
	}
	anchored, numbers := false, 0
	for _, w := range words {
		switch {
		case zoneWord.MatchString(w):
		case !timeWord.MatchString(w):
			return false
		case bareNumber.MatchString(w):
			numbers++
		}
		anchored = anchored || anchorWord.MatchString(w)
	}
	// "Dec 20th, 2026 4:09 AM" has two bare numbers and an anchor; a run of numbers alone is not a time.
	return anchored && numbers <= 2
}

func exitDetail(e *exec.ExitError) string {
	if code := e.ExitCode(); code >= 0 {
		return fmt.Sprintf("exit status %d", code)
	}
	return "killed by a signal"
}

// tailBuffer keeps the last max bytes written: a CLI's error comes after its banner and any echoed prompt.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.max; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
