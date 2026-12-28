package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/eval"
)

// WorkItem matches one pending work item returned by `POST /runner/poll`.
type WorkItem struct {
	Chat           string `json:"chat"`
	Message        string `json:"message"`
	App            string `json:"app"`
	Login          string `json:"login"`
	Repo           string `json:"repo"`
	Role           string `json:"role"`
	Name           string `json:"name,omitempty"`
	Echo           bool   `json:"echo,omitempty"`
	PreferredAgent string `json:"preferred_agent,omitempty"`
	PreferredModel string `json:"preferred_model,omitempty"`
	// First is the chat's first message (a new chat); later ones go to whichever runner started it.
	First bool `json:"first"`
	// At is when the sender sent it, in epoch milliseconds.
	At int64 `json:"at,omitempty"`
}

// ClaimResponse holds the payload returned by `POST /runner/claim`.
type ClaimResponse struct {
	Chat           string `json:"chat"`
	App            string `json:"app"`
	Login          string `json:"login"`
	Repo           string `json:"repo"`
	Role           string `json:"role"`
	Text           string `json:"text"`
	Build          string `json:"build,omitempty"`
	Title          string `json:"title,omitempty"`
	PreferredAgent string `json:"preferred_agent,omitempty"`
	PreferredModel string `json:"preferred_model,omitempty"`
	// Images are the message's screenshots, inline; Videos are only named, and Media fetches each one's bytes
	// (docs/worker.md). Dropped here, a builder was told of neither.
	Images []ClaimImage `json:"images,omitempty"`
	Videos []ClaimVideo `json:"videos,omitempty"`
}

// ClaimImage is one screenshot on a claimed message: its bytes in base64.
type ClaimImage struct {
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// ClaimVideo names one video on a claimed message; Index is what Media asks for.
type ClaimVideo struct {
	Index      int    `json:"index"`
	MediaType  string `json:"media_type"`
	Size       *int64 `json:"size"`
	DurationMs *int64 `json:"duration_ms"`
}

// The Worker's most for one video (MAX_VIDEO_BYTES), and time to fetch it.
const (
	MediaLimitBytes = 50 << 20
	mediaTimeout    = 120 * time.Second
	// A claim carries up to four screenshots inline, each up to 1.5 MB before base64.
	answerLimitBytes = 32 << 20
)

// Client speaks FeedbackKit Worker's `/runner/*` HTTP API.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) postJSON(ctx context.Context, route string, body any, out any) (int, error) {
	return c.postPathJSON(ctx, "/runner/"+route, body, out)
}

func (c *Client) postPathJSON(ctx context.Context, path string, body any, out any) (int, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "feedbackkit-runner")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, answerLimitBytes))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("worker %s status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return resp.StatusCode, nil
}

// PostEval records one strongly-typed BuilderRunEval via `POST /evals`.
func (c *Client) PostEval(ctx context.Context, payload eval.BuilderRunEval) error {
	_, err := c.postPathJSON(ctx, "/evals", payload, nil)
	return err
}

// Wait long-polls `POST /runner/wait` until a new message arrives or timeout expires.
func (c *Client) Wait(ctx context.Context, since *int, hold time.Duration) (int, bool, error) {
	ms := int(hold.Milliseconds())
	if ms > 25_000 {
		ms = 25_000
	}
	payload := map[string]any{"since": since, "ms": ms}
	var resp struct {
		Seq int `json:"seq"`
	}
	code, err := c.postJSON(ctx, "wait", payload, &resp)
	if code == http.StatusNotFound {
		return 0, false, nil
	}
	if err != nil {
		return 0, true, err
	}
	return resp.Seq, true, nil
}

// Poll fetches pending work items from `POST /runner/poll`.
func (c *Client) Poll(ctx context.Context, online bool, detail string) ([]WorkItem, error) {
	var d *string
	if detail != "" {
		d = &detail
	}
	var resp struct {
		Work []WorkItem `json:"work"`
	}
	_, err := c.postJSON(ctx, "poll", map[string]any{"orca": online, "detail": d}, &resp)
	return resp.Work, err
}

// Claim claims one pending message (returns nil, nil if already claimed or gone).
func (c *Client) Claim(ctx context.Context, item WorkItem) (*ClaimResponse, error) {
	var resp ClaimResponse
	code, err := c.postJSON(ctx, "claim", map[string]any{
		"app":     item.App,
		"login":   item.Login,
		"chat":    item.Chat,
		"message": item.Message,
	}, &resp)
	if code == http.StatusNotFound || code == http.StatusConflict {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The claim answers the message (text, title, ...), not whose it is: that comes from the work item.
	resp.Chat, resp.App, resp.Login = item.Chat, item.App, item.Login
	if resp.Repo == "" {
		resp.Repo = item.Repo
	}
	if resp.Role == "" {
		resp.Role = item.Role
	}
	if resp.PreferredAgent == "" {
		resp.PreferredAgent = item.PreferredAgent
	}
	if resp.PreferredModel == "" {
		resp.PreferredModel = item.PreferredModel
	}
	return &resp, nil
}

// Media fetches one attachment of a claimed message by its index (`POST /runner/media`): a video's bytes, which the
// claim leaves out.
func (c *Client) Media(ctx context.Context, item WorkItem, index int) ([]byte, error) {
	raw, err := json.Marshal(map[string]any{
		"app": item.App, "login": item.Login, "chat": item.Chat, "message": item.Message, "index": index,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, mediaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/runner/media", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "feedbackkit-runner")
	// Its own client: the shared one gives a request 60 seconds, and a video may need longer.
	resp, err := (&http.Client{Timeout: mediaTimeout, Transport: c.HTTP.Transport}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MediaLimitBytes+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || len(data) == 0 {
		return nil, fmt.Errorf("worker /runner/media status %d", resp.StatusCode)
	}
	if len(data) > MediaLimitBytes {
		return nil, fmt.Errorf("worker /runner/media answered more than %d bytes", MediaLimitBytes)
	}
	return data, nil
}

// RexRunSummary is the sanitized run payload pushed to the `/about` live dashboard.
type RexRunSummary struct {
	ChatID      string `json:"chat_id"`
	App         string `json:"app"`
	Agent       string `json:"agent"`
	Model       string `json:"model,omitempty"`
	ModelSource string `json:"model_source,omitempty"`
	Status      string `json:"status"`
	UpdatedAtMs int64  `json:"updated_at_ms"`
}

// RexStatusPayload is pushed to `POST /runner/rex-status` for the live `/about` dashboard.
type RexStatusPayload struct {
	SessionName              string          `json:"session_name"`
	SessionActive            bool            `json:"session_active"`
	CoordinatorActive        bool            `json:"coordinator_active"`
	CoordinatorState         string          `json:"coordinator_state"`
	CoordinatorAgent         string          `json:"coordinator_agent,omitempty"`
	CoordinatorModel         string          `json:"coordinator_model,omitempty"`
	CoordinatorModelSource   string          `json:"coordinator_model_source,omitempty"`
	InboxPending             int             `json:"inbox_pending"`
	OrchestratorEnabled      bool            `json:"orchestrator_enabled,omitempty"`
	OrchestratorActive       bool            `json:"orchestrator_active,omitempty"`
	OrchestratorState        string          `json:"orchestrator_state,omitempty"`
	OrchestratorAgent        string          `json:"orchestrator_agent,omitempty"`
	OrchestratorModel        string          `json:"orchestrator_model,omitempty"`
	OrchestratorModelSource  string          `json:"orchestrator_model_source,omitempty"`
	OrchestratorInboxPending int             `json:"orchestrator_inbox_pending,omitempty"`
	DaemonRunning            bool            `json:"daemon_running"`
	ClaimApps                []string        `json:"claim_apps"`
	Runs                     []RexRunSummary `json:"runs"`
}

// PushRexStatus publishes sanitized Rex runner telemetry to `POST /runner/rex-status`.
func (c *Client) PushRexStatus(ctx context.Context, payload RexStatusPayload) error {
	_, err := c.postJSON(ctx, "rex-status", payload, nil)
	return err
}

// RexInspectPane is one live captured Rex pane for authenticated `/about/inspect` drill-down.
type RexInspectPane struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind"` // coordinator | builder
	Status  string `json:"status"`
	Agent   string `json:"agent,omitempty"`
	App     string `json:"app,omitempty"`
	Capture string `json:"capture"`
}

// RexInspectInboxEvent is one recent inbox event shown in `/about/inspect`.
type RexInspectInboxEvent struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	ChatID    string `json:"chat_id,omitempty"`
	App       string `json:"app,omitempty"`
	Status    string `json:"status,omitempty"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"created_at,omitempty"`
}

// RexInspectPayload is pushed to `POST /runner/rex-inspect`.
type RexInspectPayload struct {
	SessionName string                 `json:"session_name"`
	Panes       []RexInspectPane       `json:"panes"`
	RecentInbox []RexInspectInboxEvent `json:"recent_inbox"`
}

// PushRexInspect publishes live Rex pane captures + recent inbox events to `POST /runner/rex-inspect`.
func (c *Client) PushRexInspect(ctx context.Context, payload RexInspectPayload) error {
	_, err := c.postJSON(ctx, "rex-inspect", payload, nil)
	return err
}

// AgentMessage matches one agent-side message expected by `POST /runner/agent`.
type AgentMessage struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	At   string `json:"at"`
}

const AgentMessageLimit = 500

// AgentSidePayload matches FeedbackKit Worker's `POST /runner/agent` contract.
type AgentSidePayload struct {
	App       string         `json:"app"`
	Login     string         `json:"login"`
	Chat      string         `json:"chat"`
	Messages  []AgentMessage `json:"messages"`
	IsWorking bool           `json:"isWorking"`
	Activity  *string        `json:"activity"`
	Thread    any            `json:"thread"`
	// Shipped is the Worker's `shipped` object (worker/src/shipped.ts); omitted until the chat shipped something.
	Shipped json.RawMessage `json:"shipped,omitempty"`
	// FollowupActivity updates the parent chat without re-publishing its shipped commits.
	FollowupActivity bool `json:"followup_activity,omitempty"`
	// Asks says the agent's last word is a question for the sender: the chat's row shows Needs you until they answer.
	Asks bool `json:"asks,omitempty"`
	// Title is an optional concise name for the request (<=140 chars). The Worker keeps a chat's name once it is set:
	// a later Title is ignored unless TitleIntent asks for a rename, and the sender's own rename always wins.
	Title string `json:"title,omitempty"`
	// TitleIntent says what Title is: TitleIntentSet (empty: the same) names an unnamed chat only, TitleIntentRename
	// renames on purpose (never over the sender's own name), TitleIntentRenameByUserRequest renames because the
	// sender asked, and carries their authority.
	TitleIntent string `json:"title_intent,omitempty"`
	// Area is an optional Feature Area tag (<=40 chars, e.g. "Alerts", "Workspaces", "PR Diff").
	Area string `json:"area,omitempty"`
	// BuilderAgent / BuilderModel record which builder agent & model produced the shipped change.
	BuilderAgent string `json:"builder_agent,omitempty"`
	BuilderModel string `json:"builder_model,omitempty"`
	// Ended marks a tidied read-only chat (preserved when syncing releases on ended chats).
	Ended bool `json:"ended,omitempty"`
}

// PostAgent pushes the agent's messages and working status to `POST /runner/agent`.
func (c *Client) PostAgent(ctx context.Context, payload AgentSidePayload) error {
	_, err := c.PostAgentAnswer(ctx, payload)
	return err
}

// The title intents `POST /runner/agent` takes (worker/src/title-owner.ts).
const (
	TitleIntentSet                 = "set"
	TitleIntentRename              = "rename"
	TitleIntentRenameByUserRequest = "rename_by_user_request"
)

// AgentAnswer is what `POST /runner/agent` answers: the chat's name as it stands after the side, and who set it.
// Both are empty from a Worker that does not say, and when the chat is gone.
type AgentAnswer struct {
	Title      string `json:"title"`
	TitleSetBy string `json:"title_set_by"`
	StatusCode int    `json:"-"`
}

// PostAgentAnswer posts the agent side like PostAgent and answers the chat's name as the Worker kept it.
func (c *Client) PostAgentAnswer(ctx context.Context, payload AgentSidePayload) (AgentAnswer, error) {
	if payload.Messages == nil {
		payload.Messages = []AgentMessage{}
	}
	var answer AgentAnswer
	code, err := c.postJSON(ctx, "agent", payload, &answer)
	answer.StatusCode = code
	if code == http.StatusNotFound {
		return answer, nil
	}
	return answer, err
}

type DeliveryResult struct {
	Status string  `json:"status"`
	How    string  `json:"how,omitempty"`
	Detail *string `json:"detail"`
}

// Result reports delivered/failed back to `POST /runner/result`.
func (c *Client) Result(ctx context.Context, item WorkItem, status, detail string) error {
	var d *string
	if detail != "" {
		d = &detail
	}
	return c.PostResult(ctx, item, DeliveryResult{Status: status, Detail: d})
}

func (c *Client) PostResult(ctx context.Context, item WorkItem, result DeliveryResult) error {
	code, err := c.postJSON(ctx, "result", struct {
		App     string `json:"app"`
		Login   string `json:"login"`
		Chat    string `json:"chat"`
		Message string `json:"message"`
		DeliveryResult
	}{App: item.App, Login: item.Login, Chat: item.Chat, Message: item.Message, DeliveryResult: result}, nil)
	if code == http.StatusNotFound || code == http.StatusConflict {
		return nil
	}
	return err
}

// ChangelogMediaUpload describes one raw image or video upload to `PUT /runner/changelog/media`.
type ChangelogMediaUpload struct {
	ChatID      string
	Side        string // before | after
	Kind        string // image | video | contact_sheet
	ContentType string
	Caption     string
	Width       int
	Height      int
	DurationMs  int64
	Body        []byte
}

// ChangelogMediaResponse is returned by `PUT /runner/changelog/media`.
type ChangelogMediaResponse struct {
	OK        bool   `json:"ok"`
	ID        string `json:"id"`
	ChatID    string `json:"chat_id"`
	Side      string `json:"side"`
	Kind      string `json:"kind"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	R2Key     string `json:"r2_key"`
}

// UploadChangelogMedia streams raw image/video bytes to `PUT /runner/changelog/media`.
func (c *Client) UploadChangelogMedia(ctx context.Context, in ChangelogMediaUpload) (ChangelogMediaResponse, error) {
	var out ChangelogMediaResponse
	ctx, cancel := context.WithTimeout(ctx, mediaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL+"/runner/changelog/media", bytes.NewReader(in.Body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", in.ContentType)
	req.Header.Set("User-Agent", "feedbackkit-runner")
	req.Header.Set("X-Chat-Id", in.ChatID)
	if in.Side != "" {
		req.Header.Set("X-Side", in.Side)
	}
	if in.Kind != "" {
		req.Header.Set("X-Kind", in.Kind)
	}
	if strings.TrimSpace(in.Caption) != "" {
		req.Header.Set("X-Caption", in.Caption)
	}
	if in.Width > 0 {
		req.Header.Set("X-Width", fmt.Sprintf("%d", in.Width))
	}
	if in.Height > 0 {
		req.Header.Set("X-Height", fmt.Sprintf("%d", in.Height))
	}
	if in.DurationMs > 0 {
		req.Header.Set("X-Duration-Ms", fmt.Sprintf("%d", in.DurationMs))
	}
	client := &http.Client{Timeout: mediaTimeout, Transport: c.HTTP.Transport}
	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("worker /runner/changelog/media status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return out, fmt.Errorf("decode /runner/changelog/media: %w", err)
	}
	return out, nil
}

// ChangelogEntryPayload is sent to `POST /runner/changelog/entry`.
type ChangelogEntryPayload struct {
	ChatID               string `json:"chat_id"`
	Headline             string `json:"headline,omitempty"`
	Summary              string `json:"summary,omitempty"`
	Category             string `json:"category,omitempty"`
	Area                 string `json:"area,omitempty"`
	ReleaseTag           string `json:"release_tag,omitempty"`
	ReleaseName          string `json:"release_name,omitempty"`
	ReleaseURL           string `json:"release_url,omitempty"`
	ReleasePublishedAt   string `json:"release_published_at,omitempty"`
	Track                string `json:"track,omitempty"`
	VerifiedSHA          string `json:"verified_sha,omitempty"`
	ReleaseForSHA        string `json:"release_for_sha,omitempty"`
	MergedAt             string `json:"merged_at,omitempty"`
	Platform             string `json:"platform,omitempty"`
	Grade                string `json:"grade,omitempty"`
	BuilderAgent         string `json:"builder_agent,omitempty"`
	BuilderModel         string `json:"builder_model,omitempty"`
	SourceRepo           string `json:"source_repo,omitempty"`
	DownstreamRepo       string `json:"downstream_repo,omitempty"`
	DownstreamCommitSHA  string `json:"downstream_commit_sha,omitempty"`
	DownstreamCommitURL  string `json:"downstream_commit_url,omitempty"`
	DownstreamMergedAt   string `json:"downstream_merged_at,omitempty"`
	DownstreamReleaseTag string `json:"downstream_release_tag,omitempty"`
	DownstreamReleaseURL string `json:"downstream_release_url,omitempty"`
	DownstreamReleasedAt string `json:"downstream_released_at,omitempty"`
	Hidden               *bool  `json:"hidden,omitempty"`
}

// UpsertChangelogEntry pushes curated metadata to `POST /runner/changelog/entry`.
func (c *Client) UpsertChangelogEntry(ctx context.Context, payload ChangelogEntryPayload) error {
	_, err := c.postJSON(ctx, "changelog/entry", payload, nil)
	return err
}

// UnreleasedRelease mirrors `ShippedRelease` in `GET /runner/changelog/unreleased`.
type UnreleasedRelease struct {
	Tag         string  `json:"tag"`
	Name        string  `json:"name"`
	URL         string  `json:"url"`
	Prerelease  bool    `json:"prerelease"`
	PublishedAt *string `json:"published_at,omitempty"`
}

// UnreleasedCommit mirrors `ShippedCommit` in `GET /runner/changelog/unreleased`.
type UnreleasedCommit struct {
	SHA     string             `json:"sha"`
	Title   string             `json:"title"`
	At      *string            `json:"at"`
	URL     string             `json:"url"`
	CI      *string            `json:"ci"`
	Release *UnreleasedRelease `json:"release"`
}

// UnreleasedShipped mirrors `Shipped` in `GET /runner/changelog/unreleased`.
type UnreleasedShipped struct {
	Commits []UnreleasedCommit `json:"commits"`
	PRs     []json.RawMessage  `json:"prs"`
}

// UnreleasedAgentSide mirrors the stored `AgentSide` JSON returned by `GET /runner/changelog/unreleased`.
type UnreleasedAgentSide struct {
	Messages  []AgentMessage    `json:"messages"`
	IsWorking bool              `json:"isWorking"`
	Activity  *string           `json:"activity"`
	Thread    any               `json:"thread"`
	Shipped   UnreleasedShipped `json:"shipped"`
	Ended     bool              `json:"ended,omitempty"`
	Asks      bool              `json:"asks,omitempty"`
}

// UnreleasedChat is one shipped chat returned by `GET /runner/changelog/unreleased`.
type UnreleasedChat struct {
	ChatID                  string              `json:"chat_id"`
	App                     string              `json:"app"`
	Login                   string              `json:"login"`
	Repo                    string              `json:"repo"`
	Title                   string              `json:"title"`
	Area                    *string             `json:"area,omitempty"`
	Agent                   UnreleasedAgentSide `json:"agent"`
	Commits                 []UnreleasedCommit  `json:"commits"`
	EntryReleaseTag         *string             `json:"entry_release_tag,omitempty"`
	EntryMergedAt           *int64              `json:"entry_merged_at,omitempty"`
	EntryReleasedAt         *int64              `json:"entry_released_at,omitempty"`
	EntryBuilderAgent       *string             `json:"entry_builder_agent,omitempty"`
	EntryBuilderModel       *string             `json:"entry_builder_model,omitempty"`
	EntrySourceRepo         *string             `json:"entry_source_repo,omitempty"`
	EntryDownstreamRepo     *string             `json:"entry_downstream_repo,omitempty"`
	EntryDownstreamMergedAt *int64              `json:"entry_downstream_merged_at,omitempty"`
	EntryDownstreamRelAt    *int64              `json:"entry_downstream_released_at,omitempty"`
}

// Follow-up releases come from the run's own commit, independent of its parent's agent snapshot.
type UnreleasedFollowup struct {
	ChatID      string `json:"chat_id"`
	Repo        string `json:"repo"`
	VerifiedSHA string `json:"verified_sha"`
}

type UnreleasedChangelog struct {
	Items         []UnreleasedChat     `json:"items"`
	Followups     []UnreleasedFollowup `json:"followups"`
	FollowupAfter string               `json:"followup_after"`
}

// ListUnreleasedChangelog fetches `GET /runner/changelog/unreleased` (or `?backfill=1` when backfill is true).
func (c *Client) ListUnreleasedChangelog(ctx context.Context, backfill bool, after string) (UnreleasedChangelog, error) {
	endpoint := c.BaseURL + "/runner/changelog/unreleased"
	if after != "" {
		endpoint += "?followup_after=" + url.QueryEscape(after)
	} else if backfill {
		endpoint += "?backfill=1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return UnreleasedChangelog{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("User-Agent", "feedbackkit-runner")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return UnreleasedChangelog{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, answerLimitBytes))
	if err != nil {
		return UnreleasedChangelog{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return UnreleasedChangelog{}, fmt.Errorf("worker /runner/changelog/unreleased status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out UnreleasedChangelog
	if err := json.Unmarshal(body, &out); err != nil {
		return UnreleasedChangelog{}, fmt.Errorf("decode /runner/changelog/unreleased: %w", err)
	}
	return out, nil
}

// CleanupRequest identifies a deletion, never a local path.
type CleanupRequest struct {
	App     string `json:"app"`
	Chat    string `json:"chat"`
	Deleted int64  `json:"deleted"`
}

type CleanupState struct {
	State   string `json:"state"`
	Deleted int64  `json:"deleted"`
	Shipped int64  `json:"shipped"`
}

func (c *Client) PendingCleanup(ctx context.Context, after string) ([]CleanupRequest, error) {
	var out struct {
		Requests []CleanupRequest `json:"requests"`
	}
	_, err := c.postJSON(ctx, "cleanup", map[string]any{"pending": true, "after": after}, &out)
	return out.Requests, err
}

func (c *Client) Cleanup(ctx context.Context, app, chat, run string) (CleanupState, error) {
	var out CleanupState
	_, err := c.postJSON(ctx, "cleanup", map[string]string{"app": app, "chat": chat, "run": run}, &out)
	return out, err
}

func (c *Client) AckCleanup(ctx context.Context, req CleanupRequest) error {
	var out CleanupState
	_, err := c.postJSON(ctx, "cleanup", map[string]any{"app": req.App, "chat": req.Chat, "ack": req.Deleted}, &out)
	if err == nil && out.State != "acknowledged" {
		return fmt.Errorf("cleanup acknowledgement missing")
	}
	return err
}
