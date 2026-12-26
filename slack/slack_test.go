package slack

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateWebhookURL(t *testing.T) {
	valid := []string{
		"https://hooks.slack.com/services/T123/B456/secret",
		"https://hooks.slack-gov.com/services/T123/B456/secret",
	}
	for _, u := range valid {
		if err := ValidateWebhookURL(u); err != nil {
			t.Errorf("expected valid %q: %v", u, err)
		}
	}
	invalid := []string{
		"",
		"http://hooks.slack.com/services/T/B/s",
		"https://evil.example.com/hooks.slack.com",
		"https://user:pw@hooks.slack.com/services/T/B/s",
		"https://hooks.slack.com.evil.com/services/x",
	}
	for _, u := range invalid {
		if err := ValidateWebhookURL(u); !errors.Is(err, ErrInvalidWebhookURL) {
			t.Errorf("expected ErrInvalidWebhookURL for %q, got %v", u, err)
		}
	}
}

func TestFormatting(t *testing.T) {
	if got := EscapeMrkdwn("<!channel> & <b>"); got != "&lt;!channel&gt; &amp; &lt;b&gt;" {
		t.Fatalf("EscapeMrkdwn = %q", got)
	}
	s := strings.Repeat("界", 10)
	got := TruncateRunes(s, 3)
	if got != "界界界..." {
		t.Fatalf("TruncateRunes = %q", got)
	}
	ts := DateToken(time.Unix(0, 0))
	if !strings.Contains(ts, "<!date^0^") || !strings.Contains(ts, "1970-01-01 00:00 UTC") {
		t.Fatalf("DateToken = %q", ts)
	}
}

func TestUserIDFromMeta(t *testing.T) {
	if got := UserIDFromMeta([]byte(`{"user":{"id":"U12345"}}`)); got != "U12345" {
		t.Fatalf("UserIDFromMeta = %q", got)
	}
	if got := UserIDFromMeta([]byte(`{"user":"not-an-object"}`)); got != "" {
		t.Fatalf("expected empty on type mismatch, got %q", got)
	}
	if got := UserIDFromMeta(nil); got != "" {
		t.Fatalf("expected empty on nil meta, got %q", got)
	}
}

func TestPostMessageHTTPStatusError(t *testing.T) {
	srv502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream unavailable"))
	}))
	defer srv502.Close()

	// Non-JSON non-2xx: Response is nil, error string unchanged.
	c1 := NewBotClient(Config{APIBase: srv502.URL, HTTPClient: srv502.Client()})
	_, err := c1.PostMessage(context.Background(), "tok", map[string]string{"text": "hi"})
	var httpErr *HTTPStatusError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected *HTTPStatusError, got %v", err)
	}
	if httpErr.StatusCode != http.StatusBadGateway || httpErr.Response != nil {
		t.Fatalf("unexpected error fields: %+v", httpErr)
	}
	if want := "slack API returned 502: upstream unavailable"; httpErr.Error() != want {
		t.Fatalf("Error() = %q, want %q", httpErr.Error(), want)
	}

	// JSON non-2xx: decoded Slack envelope is preserved in Response.
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error":"rate_limited"}`))
	}))
	defer srv429.Close()

	c2 := NewBotClient(Config{APIBase: srv429.URL, HTTPClient: srv429.Client()})
	_, err = c2.PostMessage(context.Background(), "tok", map[string]string{"text": "hi"})
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected *HTTPStatusError, got %v", err)
	}
	if httpErr.Response == nil || httpErr.Response.OK || httpErr.Response.Error != "rate_limited" {
		t.Fatalf("expected decoded rate_limited envelope, got %+v", httpErr.Response)
	}
	if want := fmt.Sprintf("slack API returned %d:", http.StatusTooManyRequests); !strings.HasPrefix(httpErr.Error(), want) {
		t.Fatalf("Error() = %q, want prefix %q", httpErr.Error(), want)
	}
}
