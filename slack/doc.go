// Package slack provides Slack bot-token message posting (chat.postMessage),
// incoming-webhook delivery with single transport retry and secret-URL-safe
// errors, webhook URL validation, and mrkdwn formatting helpers. Non-2xx bot
// responses return *HTTPStatusError, which carries the decoded APIResponse when
// the body is valid Slack JSON. It uses only stdlib encoding/json plus
// orcacommon/utils (no tidwall/gjson dependency).
package slack
