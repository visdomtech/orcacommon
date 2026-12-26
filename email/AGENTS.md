# Email Package

Shared Mailgun-backed email sender for transactional email delivery. Uses stdlib `net/http` plus `orcacommon/appconfig` for `MailgunConfigFromReader`.

## Components

### Types (`mailgun.go`)

- **`Sender`** — interface: `Send(ctx, *EmailMessage) (string, error)`. Enables mock injection in tests.
- **`MailgunClient`** — concrete implementation wrapping the Mailgun HTTP API.
- **`EmailMessage`** — `From`, `To`, `CC`, `BCC`, `Subject`, `Text`, `HTML`, `Attachments`.
- **`Attachment`** — `Filename`, `ContentType`, `Data` (raw bytes), `Inline` (inline vs regular attachment). Max 10 MB each.
- **`MailgunConfig`** — `Endpoint`, `User`, `Password`, `From`. Implements `slog.LogValuer` (password redacted).

### Responsibilities

- Provide a `Sender` interface for email sending (enables mock injection in tests)
- Wrap the Mailgun HTTP API with input validation, error handling, and connection pooling
- Support text/HTML bodies, CC/BCC, and file attachments (up to 10 MB each)

## Usage

```go
import "github.com/visdomtech/orcacommon/email"

client := email.NewMailgunClient(email.MailgunConfig{
    Endpoint: endpoint,
    User:     user,
    Password: password,
    From:     "noreply@example.com", // default "from" address; can be overridden per-message
})
client.Send(ctx, &email.EmailMessage{
    To:      []string{"user@example.com"},
    Subject: "Hello",
    HTML:    "<p>Hello!</p>",
    // From is optional here — falls back to MailgunConfig.From when empty
})
```

## Configuration

The consuming service supplies the following configuration values (conventionally from its appconfig tree):
- `MAILGUN_ENDPOINT` — Mailgun API endpoint
- `MAILGUN_USER` — Mailgun authentication username
- `MAILGUN_PASSWORD` — Mailgun API key
- `MAILGUN_FROM` — Default sender email address (falls back to per-message `EmailMessage.From` if unset)

> **Note:** `MailgunConfig` has no config struct tags. `MailgunConfigFromReader(r, prefix)` reads `<prefix>.endpoint`, `.user`, `.password`, `.from` from an `appconfig.Reader` and preserves first-error semantics (callers check `r.Err()`). This library never reads environment variables directly.

### `From` address resolution order

1. `EmailMessage.From` (per-message override)
2. `MailgunConfig.From` (client-level default)
3. Error if both are empty

## HTTP Client

`NewMailgunClient` creates a dedicated `*http.Client` with:
- 30-second request timeout
- Connection pooling (10 max idle connections, 5 per host)
- 10-second dial/TLS handshake timeouts
