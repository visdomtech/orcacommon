package configstoreclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/visdomtech/orcacommon/utils"
)

const (
	apiPrefix        = "/configstore/v1"
	tenantPrefix     = apiPrefix + "/tenants/"
	typePrefix       = apiPrefix + "/tenant-types/"
	maxErrorBodySize = 1 << 20
	// maxResponseBodySize bounds 2xx JSON envelopes (matches authclient).
	maxResponseBodySize = 16 << 20
	systemKeyPrefix     = "system."
)

// ErrSystemKey is returned before any request when a key argument uses the
// reserved system. prefix. System keys are accessible only through console
// APIs.
var ErrSystemKey = errors.New(`configstoreclient: keys with the "system." prefix are reserved for console APIs`)

func validateKey(operation, key string) error {
	if strings.HasPrefix(key, systemKeyPrefix) {
		return fmt.Errorf("%w (operation: %s)", ErrSystemKey, operation)
	}
	return nil
}

func validateKeys(operation string, keys ...string) error {
	for _, key := range keys {
		if strings.HasPrefix(key, systemKeyPrefix) {
			return fmt.Errorf("%w (operation: %s, key: %q)", ErrSystemKey, operation, key)
		}
	}
	return nil
}

func validateMapKeys[V any](operation string, values map[string]V) error {
	for key := range values {
		if strings.HasPrefix(key, systemKeyPrefix) {
			return fmt.Errorf("%w (operation: %s, key: %q)", ErrSystemKey, operation, key)
		}
	}
	return nil
}

// Client calls the config store HTTP API. It holds no mutable state after
// construction and is safe for concurrent use by multiple goroutines.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// APIError reports a non-2xx config store response or a response envelope
// whose success field is false. StatusCode is the HTTP status. Message is the
// trimmed server error message when present. A non-2xx response without a
// usable message uses the HTTP status text or the numeric status code. A
// false-success envelope without a usable message uses "config store request
// was not successful".
type APIError struct {
	StatusCode int
	Message    string
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("configstoreclient: HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("configstoreclient: HTTP %d: %s", e.StatusCode, e.Message)
}

// New creates a config store client for baseURL. baseURL must be an absolute
// http or https URL with a host and no user info, query, or fragment
// component. An optional base path is preserved and trailing slashes are
// removed. When httpClient is nil the client uses http.DefaultClient. Callers
// should pass an http.Client with a timeout suited to their workload.
func New(baseURL string, httpClient *http.Client) (*Client, error) {
	normalized, err := utils.ValidateBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("configstoreclient: %w", err)
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{
		baseURL:    normalized,
		httpClient: httpClient,
	}, nil
}

// Request wire types mirror the server request bodies.

type keysRequest struct {
	Keys []string `json:"keys"`
}

type stringSetRequest struct {
	Values     map[string]string `json:"values"`
	TTLSeconds *int64            `json:"ttl_seconds,omitempty"`
}

type keyRequest struct {
	Key string `json:"key"`
}

type expireKeyRequest struct {
	Key        string `json:"key"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

type hashFieldRequest struct {
	Key   string `json:"key"`
	Field string `json:"field"`
}

type hashSetRequest struct {
	Key        string            `json:"key"`
	Fields     map[string]string `json:"fields"`
	TTLSeconds *int64            `json:"ttl_seconds,omitempty"`
}

type hashFieldsRequest struct {
	Key    string   `json:"key"`
	Fields []string `json:"fields"`
}

type patternRequest struct {
	Pattern string `json:"pattern"`
	Limit   int    `json:"limit,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
}

type exportRequest struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// Scalar response wire types mirror the server response data payloads.

type stringValuesResponse struct {
	Values map[string]string `json:"values"`
}

type hashResponse struct {
	Fields map[string]string `json:"fields"`
}

type hashFieldResponse struct {
	Value string `json:"value"`
	Found bool   `json:"found"`
}

type countResponse struct {
	Count int `json:"count"`
}

type createdResponse struct {
	Created int `json:"created"`
}

type removedResponse struct {
	Removed int `json:"removed"`
}

type keyFoundResponse struct {
	Found bool `json:"found"`
}

type keyTypeResponse struct {
	Type string `json:"type"`
}

// envelope is the standard {"success":...,"data":...} response wrapper.
type envelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
}

func tenantPath(tenant TenantRef, suffix string) string {
	return tenantPrefix + url.PathEscape(string(tenant.Type)) + "/" + url.PathEscape(tenant.ID) + suffix
}

func typePath(tenantType TenantType, suffix string) string {
	return typePrefix + url.PathEscape(string(tenantType)) + suffix
}

// post sends one JSON POST request to path and decodes the success envelope's
// data payload into out.
func (c *Client) post(ctx context.Context, operation, path string, request, out any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("configstoreclient: %s: marshal request: %w", operation, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("configstoreclient: %s: build request: %w", operation, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("configstoreclient: %s: request failed: %w", operation, err)
	}
	defer utils.DrainAndClose(resp.Body)

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return decodeAPIError(resp)
	}

	body, err := utils.ReadBounded(resp.Body, maxResponseBodySize)
	if err != nil {
		return fmt.Errorf("configstoreclient: %s: read response: %w", operation, err)
	}
	var response envelope
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&response); err != nil {
		return fmt.Errorf("configstoreclient: %s: decode response: %w", operation, err)
	}
	var trailing json.RawMessage
	switch err := decoder.Decode(&trailing); {
	case errors.Is(err, io.EOF):
	case err != nil:
		return fmt.Errorf("configstoreclient: %s: decode response: %w", operation, err)
	default:
		return fmt.Errorf("configstoreclient: %s: decode response: unexpected trailing JSON value", operation)
	}
	if !response.Success {
		message := strings.TrimSpace(response.Error)
		if message == "" {
			message = "config store request was not successful"
		}
		return &APIError{StatusCode: resp.StatusCode, Message: message}
	}
	if trimmed := bytes.TrimSpace(response.Data); len(trimmed) == 0 || string(trimmed) == "null" {
		return fmt.Errorf("configstoreclient: %s: response is missing data", operation)
	}
	if err := json.Unmarshal(response.Data, out); err != nil {
		return fmt.Errorf("configstoreclient: %s: decode data: %w", operation, err)
	}
	return nil
}

// decodeAPIError builds an APIError from a non-2xx response without exposing
// raw response bodies to callers. Error bodies are read up to 1 MiB.
func decodeAPIError(resp *http.Response) error {
	message := ""
	if body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize)); err == nil {
		var payload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &payload) == nil {
			message = strings.TrimSpace(payload.Error)
		}
	}
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	if message == "" {
		message = fmt.Sprintf("HTTP status %d", resp.StatusCode)
	}
	return &APIError{StatusCode: resp.StatusCode, Message: message}
}
