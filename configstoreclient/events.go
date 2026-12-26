package configstoreclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// maxSSELineBytes bounds one SSE line. It leaves headroom above the server's
// 1 MiB HTTP request limit for JSON escaping and RESP-originated hash events.
const maxSSELineBytes = 4 << 20

// maxSSEEventBytes bounds cumulative data-line bytes buffered for one SSE
// event before its terminating blank line.
const maxSSEEventBytes = 16 << 20

// SubscribeEvents opens an SSE stream of committed mutation events for tenant.
// The keys slice filters events by exact key on the server. A nil or empty
// slice receives every event for the tenant. SubscribeEvents blocks and calls
// fn for each matching event until ctx is canceled, fn returns an error, or
// the stream fails. The parser selects events named "config" and ignores other
// event names.
//
// The stream is ephemeral. Callers must resync current values after a
// disconnect before they resubscribe. The client-level http.Client.Timeout
// does not apply to this long-lived request; use ctx for the stream lifetime.
func (c *Client) SubscribeEvents(ctx context.Context, tenant TenantRef, keys []string, fn func(Event) error) error {
	if fn == nil {
		return errors.New("configstoreclient: SubscribeEvents: event handler is required")
	}
	if err := validateKeys("SubscribeEvents", keys...); err != nil {
		return err
	}

	path := tenantPath(tenant, "/events")
	if len(keys) > 0 {
		query := url.Values{}
		for _, key := range keys {
			query.Add("key", key)
		}
		path += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("configstoreclient: SubscribeEvents: build request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")

	streamClient := *c.httpClient
	streamClient.Timeout = 0
	resp, err := streamClient.Do(req)
	if err != nil {
		return fmt.Errorf("configstoreclient: SubscribeEvents: request failed: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return decodeAPIError(resp)
	}
	contentType := resp.Header.Get("Content-Type")
	mediaType, _, parseErr := mime.ParseMediaType(contentType)
	if parseErr != nil || !strings.EqualFold(mediaType, "text/event-stream") {
		return fmt.Errorf("configstoreclient: SubscribeEvents: unexpected content type %q", contentType)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), maxSSELineBytes)
	var eventName string
	var data []string
	dataBytes := 0
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if eventName == "config" && len(data) > 0 {
				payload := strings.Join(data, "\n")
				var event Event
				if err := json.Unmarshal([]byte(payload), &event); err != nil {
					return fmt.Errorf("configstoreclient: SubscribeEvents: decode event: %w", err)
				}
				if err := fn(event); err != nil {
					return fmt.Errorf("configstoreclient: SubscribeEvents: event handler: %w", err)
				}
			}
			eventName = ""
			data = data[:0]
			dataBytes = 0
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if found {
			value = strings.TrimPrefix(value, " ")
		}
		switch field {
		case "event":
			eventName = value
		case "data":
			dataBytes += len(value) + 1
			if dataBytes > maxSSEEventBytes {
				return fmt.Errorf("configstoreclient: SubscribeEvents: event data exceeds %d bytes", maxSSEEventBytes)
			}
			data = append(data, value)
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("configstoreclient: SubscribeEvents: read stream: %w", err)
	}
	return fmt.Errorf("configstoreclient: SubscribeEvents: stream closed: %w", io.EOF)
}
