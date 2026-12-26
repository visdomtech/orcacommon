package slack

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ErrInvalidWebhookURL is returned when a Slack incoming webhook URL fails validation.
var ErrInvalidWebhookURL = errors.New("Slack webhook URL must be an absolute https Slack incoming webhook URL on hooks.slack.com or hooks.slack-gov.com")

const maxWebhookURLLength = 2048

var allowedWebhookHosts = map[string]struct{}{
	"hooks.slack.com":     {},
	"hooks.slack-gov.com": {},
}

var mrkdwnEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
)

// ValidateWebhookURL validates that raw is an absolute HTTPS Slack incoming
// webhook URL on hooks.slack.com or hooks.slack-gov.com with no userinfo and
// at most 2048 characters.
func ValidateWebhookURL(raw string) error {
	if raw == "" || len(raw) > maxWebhookURLLength {
		return ErrInvalidWebhookURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return ErrInvalidWebhookURL
	}
	if _, ok := allowedWebhookHosts[strings.ToLower(parsed.Hostname())]; !ok {
		return ErrInvalidWebhookURL
	}
	return nil
}

// EscapeMrkdwn escapes &, <, and > to prevent Slack link/mention (<!channel>) injection.
func EscapeMrkdwn(s string) string {
	return mrkdwnEscaper.Replace(s)
}

// TruncateRunes truncates s to at most maxRunes Unicode code points, appending
// "..." when truncation occurs (never splits a multi-byte rune).
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes < 0 {
		maxRunes = 0
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}

// DateToken formats a Slack <!date^...> mrkdwn token with a UTC plain-text fallback.
func DateToken(t time.Time) string {
	return fmt.Sprintf("<!date^%d^{date_short_pretty} at {time}|%s>", t.Unix(), t.UTC().Format("2006-01-02 15:04 UTC"))
}
