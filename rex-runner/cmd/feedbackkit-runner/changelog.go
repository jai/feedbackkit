package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
	"github.com/jai/feedbackkit/rex-runner/internal/worker"
)

var (
	feedbackChatIDRe     = regexp.MustCompile(`^fb_[0-9a-f]{16}$`)
	changelogChatIDRe    = regexp.MustCompile(`^fb_[0-9a-f]{16}(?:[_-][\w-]{1,60})?$`)
	baseFeedbackChatIDRe = regexp.MustCompile(`^(fb_[0-9a-f]{16})(?:$|[_-])`)
	commitURLSHARe       = regexp.MustCompile(`/commit/([0-9a-f]{7,40})\b`)
	repoCommitRefRe      = regexp.MustCompile(`^([\w.-]+/[\w.-]+)@([0-9a-fA-F]{7,40})$`)
	bareSHARe            = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// baseFeedbackChatID extracts the parent D1 feedback chat ID (`fb_<16hex>`) from either an exact chat ID
// or a suffixed follow-up builder run ID (e.g. `fb_0123456789abcdef_metrics` -> `fb_0123456789abcdef`).
func baseFeedbackChatID(raw string) string {
	m := baseFeedbackChatIDRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return ""
	}
	return m[1]
}

// changelogEntryURL is the browser link to one chat's changelog entry. It uses the configured public base URL (which
// may require a sign-in the API client cannot do) and falls back to the Worker URL.
func changelogEntryURL(cfg config.Config, chatID string) string {
	return cfg.PublicURL() + "/changelog#" + url.PathEscape(chatID)
}

// findLatestRunForChat looks up the most recently updated builder run manifest matching chatID
// (either an exact match or a suffixed follow-up run like `<chatID>_ship` / `<chatID>_metrics`).
func findLatestRunForChat(runsDir, chatID string) (state.RunManifest, bool) {
	if strings.TrimSpace(runsDir) == "" || strings.TrimSpace(chatID) == "" {
		return state.RunManifest{}, false
	}
	base := baseFeedbackChatID(chatID)
	if base == "" {
		if m, err := state.FindByChat(runsDir, chatID); err == nil {
			return m, true
		}
		return state.RunManifest{}, false
	}
	all, err := state.ListAll(runsDir)
	if err == nil {
		for _, m := range all {
			if m.ChatID == chatID || baseFeedbackChatID(m.ChatID) == base {
				if strings.TrimSpace(m.Agent) != "" {
					return m, true
				}
			}
		}
	}
	if m, err := state.FindByChat(runsDir, chatID); err == nil {
		return m, true
	}
	return state.RunManifest{}, false
}

// mediaFlags collects repeatable `--media <path>[::<caption>]` or `--after <path>[::<caption>]` values.
type mediaFlags []string

func (m *mediaFlags) String() string     { return strings.Join(*m, ",") }
func (m *mediaFlags) Set(v string) error { *m = append(*m, v); return nil }

// parseMediaSpec splits `<path>[::<caption>]` into a clean file path and optional caption.
func parseMediaSpec(raw string) (path string, caption string) {
	p, capStr, found := strings.Cut(strings.TrimSpace(raw), "::")
	if !found {
		return strings.TrimSpace(raw), ""
	}
	return strings.TrimSpace(p), strings.TrimSpace(capStr)
}

// inferMediaTypeAndKind maps a file extension to MIME type and changelog media kind.
func inferMediaTypeAndKind(path, kindOverride string) (contentType string, kind string, err error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		contentType, kind = "image/png", "image"
	case ".jpg", ".jpeg":
		contentType, kind = "image/jpeg", "image"
	case ".webp":
		contentType, kind = "image/webp", "image"
	case ".gif":
		contentType, kind = "image/gif", "image"
	case ".mp4":
		contentType, kind = "video/mp4", "video"
	case ".mov":
		contentType, kind = "video/quicktime", "video"
	default:
		return "", "", fmt.Errorf("unsupported media extension %q (want .png, .jpg, .webp, .gif, .mp4, or .mov)", ext)
	}
	if ov := strings.TrimSpace(strings.ToLower(kindOverride)); ov != "" {
		switch ov {
		case "image", "video", "contact_sheet":
			kind = ov
		default:
			return "", "", fmt.Errorf("unsupported --kind %q (want image, video, or contact_sheet)", kindOverride)
		}
	}
	return contentType, kind, nil
}

// probeMediaDimensions inspects local image or video dimensions/duration via sips or ffprobe when installed.
// A variable so unit tests can stub it without invoking external binaries.
var probeMediaDimensions = func(path, kind string) (width int, height int, durationMs int64) {
	if kind == "video" {
		if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
			out, err := exec.Command(
				ffprobe, "-v", "error",
				"-select_streams", "v:0",
				"-show_entries", "stream=width,height:format=duration",
				"-of", "default=noprint_wrappers=1",
				path,
			).Output()
			if err == nil {
				for _, line := range strings.Split(string(out), "\n") {
					k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
					if !ok {
						continue
					}
					switch k {
					case "width":
						if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
							width = n
						}
					case "height":
						if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
							height = n
						}
					case "duration":
						if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > 0 {
							durationMs = int64(f * 1000)
						}
					}
				}
			}
		}
		return width, height, durationMs
	}
	if sips, err := exec.LookPath("sips"); err == nil {
		out, err := exec.Command(sips, "-g", "pixelWidth", "-g", "pixelHeight", path).Output()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if after, ok := strings.CutPrefix(line, "pixelWidth:"); ok {
					if n, err := strconv.Atoi(strings.TrimSpace(after)); err == nil && n > 0 {
						width = n
					}
				} else if after, ok := strings.CutPrefix(line, "pixelHeight:"); ok {
					if n, err := strconv.Atoi(strings.TrimSpace(after)); err == nil && n > 0 {
						height = n
					}
				}
			}
		}
	}
	return width, height, 0
}

// uploadChangelogMediaSpecs reads each local file, probes dimensions/duration, and uploads raw bytes to
// `PUT /runner/changelog/media`.
func uploadChangelogMediaSpecs(
	ctx context.Context,
	wc *worker.Client,
	chatID, side, kindOverride string,
	specs []string,
) ([]worker.ChangelogMediaResponse, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	uploaded := make([]worker.ChangelogMediaResponse, 0, len(specs))
	for _, spec := range specs {
		path, caption := parseMediaSpec(spec)
		if path == "" {
			return nil, fmt.Errorf("empty media path in %q", spec)
		}
		contentType, kind, err := inferMediaTypeAndKind(path, kindOverride)
		if err != nil {
			return nil, fmt.Errorf("media %q: %w", path, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read media %q: %w", path, err)
		}
		w, h, dur := probeMediaDimensions(path, kind)
		encodedCap := ""
		if caption != "" {
			encodedCap = url.QueryEscape(caption)
		}
		res, err := wc.UploadChangelogMedia(ctx, worker.ChangelogMediaUpload{
			ChatID:      chatID,
			Side:        side,
			Kind:        kind,
			ContentType: contentType,
			Caption:     encodedCap,
			Width:       w,
			Height:      h,
			DurationMs:  dur,
			Body:        data,
		})
		if err != nil {
			return nil, fmt.Errorf("upload %q: %w", path, err)
		}
		uploaded = append(uploaded, res)
	}
	return uploaded, nil
}

// extractCommitSHA accepts owner/repo@sha, a GitHub commit URL or a bare SHA.
func extractCommitSHA(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ""
	}
	if m := repoCommitRefRe.FindStringSubmatch(trimmed); m != nil {
		return strings.ToLower(m[2])
	}
	if m := commitURLSHARe.FindStringSubmatch(trimmed); m != nil {
		return strings.ToLower(m[1])
	}
	if bareSHARe.MatchString(trimmed) {
		return strings.ToLower(trimmed)
	}
	return ""
}
