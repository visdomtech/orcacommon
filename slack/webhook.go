package slack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/visdomtech/orcacommon/utils"
)

const (
	defaultWebhookTimeout = 5 * time.Second
	defaultRetryDelay     = 500 * time.Millisecond
)

// TransportError is a Slack webhook failure that happened before Slack
// returned an HTTP response (DNS lookup, connect, TLS, or client timeout).
type TransportError struct{ Err error }

func (e *TransportError) Error() string {
	if e.Err == nil {
		return "Slack webhook request failed"
	}
	return fmt.Sprintf("Slack webhook request failed: %v", e.Err)
}

func (e *TransportError) Unwrap() error { return e.Err }

// PostWebhook POSTs a JSON payload to a Slack incoming webhook URL, retrying
// once on pre-response transport failures. Returns retried=true if a second
// attempt was started. Error messages never contain the webhook URL or its
// secret path.
func PostWebhook(ctx context.Context, client *http.Client, webhookURL string, body []byte) (retried bool, err error) {
	timeout := defaultWebhookTimeout
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	if client.Timeout > 0 {
		timeout = client.Timeout
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < timeout+defaultRetryDelay {
				break
			}
			timer := time.NewTimer(defaultRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return retried, lastErr
			case <-timer.C:
			}
			retried = true
		}
		lastErr = postWebhookOnce(ctx, client, webhookURL, body)
		if lastErr == nil {
			return retried, nil
		}
		var transportErr *TransportError
		if !errors.As(lastErr, &transportErr) || ctx.Err() != nil {
			break
		}
	}
	return retried, lastErr
}

func postWebhookOnce(ctx context.Context, client *http.Client, webhookURL string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("build Slack webhook request")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return &TransportError{Err: unwrapURLError(err)}
	}
	defer utils.DrainAndClose(resp.Body)

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("Slack webhook returned status %d", resp.StatusCode)
	}
	return nil
}

// unwrapURLError strips net/http's *url.Error wrapper which embeds the full
// request URL (and therefore the secret webhook path).
func unwrapURLError(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}
