package issues

import (
	"fmt"
	"regexp"
	"strings"
)

// Gate rejects text that must not reach a public issue: emails, phone numbers, @-names, URLs other than GitHub's,
// host and domain names, IP addresses, home-folder paths, owner/repo names, amounts of money, health words, and the
// names and patterns the runner's private config adds (config.json `issues.deny_names`, `issues.deny_patterns`).
type Gate struct {
	rules []rule
}

type rule struct {
	why string
	re  *regexp.Regexp
	// match, when set, decides instead of re.
	match func(string) bool
}

func (r rule) matches(s string) bool {
	if r.match != nil {
		return r.match(s)
	}
	return r.re.MatchString(s)
}

// slashWords are two words joined by a slash, such as "feature/cache-fix" or "acme/web-app".
var slashWords = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9_.-]*[A-Za-z0-9]`)

// wordPairs are the everyday lowercase pairs a title may join with a slash.
var wordPairs = map[string]bool{"and/or": true, "on/off": true, "yes/no": true, "in/out": true, "up/down": true,
	"read/write": true, "open/close": true, "open/closed": true, "light/dark": true, "show/hide": true, "start/stop": true,
	"true/false": true, "input/output": true, "left/right": true, "before/after": true, "tap/click": true,
	"copy/paste": true, "drag/drop": true, "portrait/landscape": true, "iphone/ipad": true, "ios/macos": true, "n/a": true, "i/o": true, "w/o": true}

// repoName says whether s names a repo or branch as owner/repo: two slash-joined words, each with a letter, where a
// side has a digit, a hyphen, an underscore or a dot (as names do), or both are lowercase and not an everyday pair.
// "Approve/Cancel", "iPhone/iPad" and "24/7" pass; "acme/web-app", "feature/login" and "octo/widgets" do not. So
// do lowercase word pairs outside wordPairs, such as "client/server": the judge is told never to join words with a
// slash, and a hit makes the whole public issue the minimal one, which fails closed.
func repoName(s string) bool {
	for _, m := range slashWords.FindAllString(s, -1) {
		owner, name, _ := strings.Cut(m, "/")
		if !strings.ContainsFunc(owner, isLetter) || !strings.ContainsFunc(name, isLetter) {
			continue
		}
		if strings.ContainsAny(m, "0123456789-_.") || (m == strings.ToLower(m) && !wordPairs[m]) {
			return true
		}
	}
	return false
}

func isLetter(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') }

var baseRules = []rule{
	{"an email", regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`), nil},
	{"a phone number", regexp.MustCompile(`\+\d[\d\s().-]{7,}\d|\b\d{3}[\s.-]\d{3}[\s.-]\d{4}\b|\b0\d{8,9}\b`), nil},
	{"an @-name", regexp.MustCompile(`(^|[^\w.])@[A-Za-z0-9][A-Za-z0-9-]{0,38}\b`), nil},
	{"a URL", regexp.MustCompile(`(?i)\b(?:https?|ssh|ftp)://\S+|\bwww\.\S+`), nil},
	{"a host or domain name", regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:com|net|org|io|dev|app|co|ai|me|th|uk|local|internal|lan|home|cloud|xyz|sh|tech|site)\b`), nil},
	{"an IP address", regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`), nil},
	{"a home-folder path", regexp.MustCompile(`(?i)(?:/Users/|/home/|~/|C:\\Users\\)`), nil},
	{"an owner/repo name", nil, repoName},
	{"an amount of money", regexp.MustCompile(`(?i)[$€£¥฿]\s?\d|\b\d[\d,.]*\s?(?:usd|eur|gbp|thb|sgd|baht|dollars?|euros?|pounds?)\b|\b(?:salary|payroll|invoice|bank account|credit card|loan)\b`), nil},
	{"health details", regexp.MustCompile(`(?i)\b(?:medication|medicine|prescription|diagnos\w*|doctor|hospital|clinic|therapy|insulin|glucose|blood pressure|heart rate|hrv|calories|weight loss|symptoms? of|illness|injury|pregnan\w*)\b`), nil},
}

// NewGate builds the gate with the private config's extra regex patterns and names.
func NewGate(patterns, names []string) (Gate, error) {
	g := Gate{rules: append([]rule(nil), baseRules...)}
	for _, p := range patterns {
		if strings.TrimSpace(p) == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + p)
		if err != nil {
			return Gate{}, fmt.Errorf("issues.deny_patterns %q: %w", p, err)
		}
		g.rules = append(g.rules, rule{why: "a private pattern", re: re})
	}
	for _, n := range names {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		g.rules = append(g.rules, rule{why: "a private name", re: regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(n) + `(?:$|[^\p{L}\p{N}_])`)})
	}
	return g, nil
}

// Check returns why s may not go public; none means it may.
func (g Gate) Check(s string) []string {
	var why []string
	for _, r := range g.rules {
		if r.matches(s) {
			why = append(why, r.why)
		}
	}
	return why
}

// Rendered is an issue ready to open.
type Rendered struct {
	Title string
	Body  string
	// Gated says the fields failed the gate and the minimal text stands in for them.
	Gated bool
	// Why lists what the gate found, for the runner's log only: it never names the text.
	Why []string
}

// Render writes the issue from the fixed template. On a public repo, any field that fails the gate makes the whole
// issue the minimal one: its area (when that passes) and the opaque chat ID. On a private repo, the sender's first
// message is added word for word. No repo gets screenshots or the sender's name.
func Render(r Report, f Fields, private bool, related int, g Gate) Rendered {
	seen := fmt.Sprintf("**First seen:** %s, in Feedback chat %s.", r.At.UTC().Format("2006-01-02"), r.Chat)
	return render(f, private, related, g, seen, ChatMarker(r.Chat), r.Text)
}

// ChatMarker is the hidden line that ties an issue to its chat.
func ChatMarker(chat string) string { return fmt.Sprintf("<!-- feedbackkit-chat: %s -->", chat) }

// render is the fixed template. seen and marker are made by the runner, never from the report's words; text, the
// report as sent, goes only into a private repo's issue.
func render(f Fields, private bool, related int, g Gate, seen, marker, text string) Rendered {
	out := Rendered{}
	if !private {
		for _, field := range []string{f.Title, f.Symptom, f.Expected, f.Area, f.Platform, f.Build} {
			out.Why = append(out.Why, g.Check(field)...)
		}
	}
	if len(out.Why) > 0 {
		area := "the app"
		if f.Area != "" && len(g.Check(f.Area)) == 0 {
			area = f.Area
		}
		out.Gated = true
		out.Title = "Bug in " + area
		out.Body = strings.Join([]string{
			"A bug reported from the app. The details are private.",
			seen,
			marker,
		}, "\n\n")
		return out
	}
	var b []string
	b = append(b, "**Symptom:** "+orDash(f.Symptom), "**Expected:** "+orDash(f.Expected))
	var where []string
	for _, w := range []string{f.Area, f.Platform} {
		if w != "" {
			where = append(where, w)
		}
	}
	if f.Build != "" {
		where = append(where, "build "+f.Build)
	}
	if len(where) > 0 {
		b = append(b, "**Where:** "+strings.Join(where, " · "))
	}
	b = append(b, seen)
	if related > 0 {
		b = append(b, fmt.Sprintf("Possibly related: #%d", related))
	}
	if private && strings.TrimSpace(text) != "" {
		b = append(b, "**The report, as sent:**\n\n"+quote(clip(text, 4000)))
	}
	b = append(b, marker)
	out.Title = f.Title
	out.Body = strings.Join(b, "\n\n")
	return out
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func quote(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// References says whether a commit message in commitRepo references issue number of repo: "Refs #N" (or Fixes,
// Closes, Resolves) for the same repo, "Refs owner/repo#N", or the issue's URL.
func References(message, commitRepo, repo string, number int) bool {
	n := fmt.Sprint(number)
	re := regexp.MustCompile(`(?i)\b(?:refs?|references|fix(?:es|ed)?|close[sd]?|resolve[sd]?)\b:?\s+(?:([\w.-]+/[\w.-]+))?#` + n + `\b`)
	for _, m := range re.FindAllStringSubmatch(message, -1) {
		target := m[1]
		if target == "" {
			target = commitRepo
		}
		if strings.EqualFold(target, repo) {
			return true
		}
	}
	url := regexp.MustCompile(`(?i)github\.com/` + regexp.QuoteMeta(repo) + `/issues/` + n + `(?:\D|$)`)
	return url.MatchString(message)
}

var testFile = regexp.MustCompile(`(?i)(^|/)(tests?|__tests__|spec|specs|e2e|uitests?)/|_test\.(go|py)$|(^|/)test_[^/]+\.py$|tests?\.swift$|\.(test|spec)\.[cm]?[jt]sx?$`)

// IsTestFile says whether a file is a test file.
func IsTestFile(name string) bool {
	return testFile.MatchString(name)
}

// TouchesTest says whether any file is a test file.
func TouchesTest(files []File) bool {
	for _, f := range files {
		if testFile.MatchString(f.Name) {
			return true
		}
	}
	return false
}

// NamesIssueInTest says whether a test file's diff names the issue (issue123, Issue_123, issue-123, #123).
func NamesIssueInTest(files []File, number int) bool {
	re := regexp.MustCompile(fmt.Sprintf(`(?i)(?:issue[\s_-]*#?|#)%d(?:\D|$)`, number))
	for _, f := range files {
		if testFile.MatchString(f.Name) && (re.MatchString(f.Patch) || re.MatchString(f.Name)) {
			return true
		}
	}
	return false
}
