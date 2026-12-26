package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/visdomtech/orcacommon/utils"
)

const (
	// DefaultAPIBase is Slack's public Web API root.
	DefaultAPIBase  = "https://slack.com/api"
	maxBotResponse  = 1 << 20 // 1 MiB
	maxErrorSnippet = 512     // 512 B snippet cap on non-2xx error bodies
)

// Config configures a BotClient.
type Config struct {
	APIBase    string       // defaults to DefaultAPIBase when empty
	HTTPClient *http.Client // defaults to a client with a 10s timeout when nil
}

// BotClient calls Slack Web API methods (chat.postMessage) with bot/user tokens.
type BotClient struct {
	apiBase    string
	httpClient *http.Client
}

// NewBotClient constructs a BotClient for cfg. Normalizes trailing slashes on APIBase.
func NewBotClient(cfg Config) *BotClient {
	base := cfg.APIBase
	if base == "" {
		base = DefaultAPIBase
	}
	base = strings.TrimRight(base, "/")
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &BotClient{apiBase: base, httpClient: hc}
}

// APIResponse is Slack's response envelope for chat.postMessage.
type APIResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	TS    string `json:"ts,omitempty"`
}

// PostMessage posts a JSON payload (any struct/map containing channel, text,
// blocks, etc.) to chat.postMessage using accessToken. Returns (*APIResponse, nil)
// on a decoded 2xx Slack response (check resp.OK for Slack-level ok:false);
// non-2xx HTTP responses return an error with a bounded body snippet.
func (c *BotClient) PostMessage(ctx context.Context, accessToken string, payload any) (*APIResponse, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}
	urlStr := c.apiBase + "/chat.postMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("build slack request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("slack API request: %w", err)
	}
	defer utils.DrainAndClose(resp.Body)

	body, err := utils.ReadBounded(resp.Body, maxBotResponse)
	if err != nil {
		return nil, fmt.Errorf("read slack response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := body
		if len(snippet) > maxErrorSnippet {
			snippet = snippet[:maxErrorSnippet]
		}
		return nil, fmt.Errorf("slack API returned %d: %s", resp.StatusCode, string(snippet))
	}

	var out APIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse slack response: %w", err)
	}
	return &out, nil
}

// UserIDFromMeta extracts the nested "user.id" string from stored OAuth2
// credential metadata JSON using stdlib encoding/json.
func UserIDFromMeta(meta json.RawMessage) string {
	if len(meta) == 0 {
		return ""
	}
	var parsed struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(meta, &parsed); err != nil {
		return ""
	}
	return parsed.User.ID
}
