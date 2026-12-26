package litespaserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// settingVersionKey is the key under which the live frontend version is stored
// in the "litespa_settings" table.
const settingVersionKey = "frontend.version"

// dao reads and writes the frontend version row in the "litespa_settings"
// key-value table. The table must exist before the dao is used; consumers
// should create it via their own migration. Required schema:
//
//	-- litespa_settings: stores frontend version state for litespaserver.
//	-- The litespaserver module in orcacommon reads/writes the served version
//	-- under this table name.
//	CREATE TABLE "litespa_settings" (
//	  "id"         TEXT PRIMARY KEY,
//	  "value"      TEXT NOT NULL,
//	  "updated_on" TIMESTAMPTZ NOT NULL DEFAULT now()
//	);
type dao struct {
	pool *pgxpool.Pool
	key  string // resolved version key (settingVersionKey or settingVersionKey + "." + frontendName)
}

// validFrontendName restricts FrontendName to safe key-segment characters.
// Dots are allowed (for hierarchical names like "app.dashboard") but
// leading/trailing dots and consecutive dots are rejected to prevent
// ambiguous keys.
var validFrontendName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// versionKey returns the litespa_settings row key for the frontend version.
// When frontendName is empty (or whitespace-only), it returns the default key.
// Otherwise it appends the trimmed name as a dot-separated suffix.
// Panics if frontendName contains invalid characters or produces ambiguous keys.
func versionKey(frontendName string) string {
	return scopedSettingKey(settingVersionKey, frontendName)
}

// scopedSettingKey namespaces a litespa_settings row key by frontendName using
// the same validation rules as versionKey.
func scopedSettingKey(baseKey, frontendName string) string {
	frontendName = strings.TrimSpace(frontendName)
	if frontendName == "" {
		return baseKey
	}
	if !validFrontendName.MatchString(frontendName) || strings.Contains(frontendName, "..") || strings.HasPrefix(frontendName, ".") || strings.HasSuffix(frontendName, ".") {
		panic(fmt.Sprintf("litespaserver: FrontendName %q is invalid (allowed: [a-zA-Z0-9_.-], no leading/trailing/consecutive dots)", frontendName))
	}
	return baseKey + "." + frontendName
}

// getVersion returns the stored frontend version. It returns ("", nil) when no
// row exists yet.
func (d *dao) getVersion(ctx context.Context) (string, error) {
	var version string
	err := d.pool.QueryRow(ctx,
		`SELECT value FROM litespa_settings WHERE id = $1`,
		d.key,
	).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("getVersion(%q): %w", d.key, err)
	}
	return version, nil
}

// setVersion upserts the frontend version, refreshing updated_on on conflict.
func (d *dao) setVersion(ctx context.Context, version string) error {
	_, err := d.pool.Exec(ctx,
		`INSERT INTO litespa_settings(id, value, updated_on)
		 VALUES ($1, $2, CURRENT_TIMESTAMP)
		 ON CONFLICT (id)
		 DO UPDATE SET value = $2, updated_on = CURRENT_TIMESTAMP`,
		d.key, version,
	)
	if err != nil {
		return fmt.Errorf("setVersion(%q): %w", d.key, err)
	}
	return nil
}
