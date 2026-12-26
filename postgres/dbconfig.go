package postgres

import (
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/visdomtech/orcacommon/appconfig"
)

// DBConfig holds the database connection parameters.
// The consuming service populates it, typically from its appconfig tree.
type DBConfig struct {
	Host             string
	Port             int
	User             string
	Password         string
	Name             string
	CloudSQLInstance string
	// MigrationSchema sets the PostgreSQL search_path for atlas migrations.
	// Switching from the default "public" to another schema creates a new
	// atlas_schema_revisions table in that schema; existing migration history
	// in "public" is not carried over.
	MigrationSchema     string
	DatabaseURLTemplate string
	// RebaselineLastMigration, when non-empty, enables the rebaseline
	// operation. It specifies the version of the last applied migration that
	// must match the latest revision in the history table and the single
	// migration file in the directory. Once a rebaseline marker or fresh
	// bootstrap is recorded, the setting is inert and normal migrations
	// continue. An empty value (the default) preserves all current migration
	// behavior.
	RebaselineLastMigration string
}

// ResolveURL expands the DatabaseURLTemplate placeholders using the struct's own credential fields.
func (d DBConfig) ResolveURL() string {
	r := strings.NewReplacer(
		"[username]", d.User,
		"[password]", url.QueryEscape(d.Password),
		"[host]", d.Host,
		"[port]", strconv.Itoa(d.Port),
		"[database_name]", d.Name,
		"[query_parameters]", "",
	)
	return r.Replace(d.DatabaseURLTemplate)
}

// DBConfigFromReader populates a DBConfig from keys under prefix (for example
// "db_config.host") using r. It records the first read error on r; callers must
// check r.Err() after all materialization reads finish.
func DBConfigFromReader(r *appconfig.Reader, prefix string) DBConfig {
	return DBConfig{
		Host:                    r.String(prefix + ".host"),
		Port:                    r.Int(prefix + ".port"),
		User:                    r.String(prefix + ".user"),
		Password:                r.String(prefix + ".password"),
		Name:                    r.String(prefix + ".name"),
		CloudSQLInstance:        r.String(prefix + ".cloud_sql_instance"),
		MigrationSchema:         r.String(prefix + ".migration_schema"),
		DatabaseURLTemplate:     r.String(prefix + ".database_url_template"),
		RebaselineLastMigration: r.String(prefix + ".rebaseline_last_migration"),
	}
}

// IsEmbeddedPostgres reports whether dbURL starts with the "postgres:embedded:" prefix.
func IsEmbeddedPostgres(dbURL string) bool {
	return strings.HasPrefix(dbURL, "postgres:embedded:")
}

// IsTestContainer reports whether dbURL starts with the "postgres:tc:" prefix.
func IsTestContainer(dbURL string) bool {
	return strings.HasPrefix(dbURL, "postgres:tc:")
}

// LogValue implements slog.LogValuer, redacting the password.
func (d DBConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("host", d.Host),
		slog.Int("port", d.Port),
		slog.String("user", d.User),
		slog.String("password", "[REDACTED]"),
		slog.String("name", d.Name),
		slog.String("cloud_sql_instance", d.CloudSQLInstance),
		slog.String("migration_schema", d.MigrationSchema),
		slog.String("rebaseline_last_migration", d.RebaselineLastMigration),
		slog.String("url_template", d.DatabaseURLTemplate),
	)
}
