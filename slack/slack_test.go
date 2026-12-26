package slack

import (
	"errors"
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
