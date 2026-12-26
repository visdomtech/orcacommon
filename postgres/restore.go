package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
)

// RestoreOptions configures a local-dev pg_restore run.
type RestoreOptions struct {
	DumpFile string
	PoolKey  string
	// RecreateDatabase terminates backend sessions and drops/creates the target
	// database before restoring so locale settings match the running host.
	RecreateDatabase bool
}

const restoreMaintenanceTimeout = 30 * time.Second

// RestoreDump restores a pg_dump custom-format archive into an embedded
// PostgreSQL database using the pool registered under opts.PoolKey.
// Credentials are passed via PGPASSWORD (never on the command line), the pool
// is reset and pinged after database recreation, and on failure the keyed pool
// (and its embedded Postgres instance) is closed via ClosePoolWithKey.
//
// Callers must run RestoreDump during single-process startup BEFORE serving
// traffic or starting other pool users, and must not assume the keyed pool stays
// open on failure: on any restore error (including non-wait exit/signal errors)
// the deferred ClosePoolWithKey closes that pool and stops its embedded Postgres
// instance. Exit code 1 from pg_restore is treated as warnings only.
func RestoreDump(ctx context.Context, dbcfg DBConfig, opts RestoreOptions) (retErr error) {
	if opts.DumpFile == "" {
		return errors.New("restore dump file path is required")
	}
	databaseURL := dbcfg.ResolveURL()
	if !IsEmbeddedPostgres(databaseURL) {
		return errors.New("database is not embedded postgres, skipping restore")
	}
	info, err := os.Stat(opts.DumpFile)
	if err != nil {
		return fmt.Errorf("restore dump file: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("restore dump file %q is a directory, expected a dump file", opts.DumpFile)
	}
	if _, err := exec.LookPath("pg_restore"); err != nil {
		return fmt.Errorf("pg_restore not found in PATH — install PostgreSQL client tools: %w", err)
	}
	if opts.RecreateDatabase {
		if _, err := exec.LookPath("psql"); err != nil {
			return fmt.Errorf("psql not found in PATH — install PostgreSQL client tools: %w", err)
		}
	}
	key := opts.PoolKey
	if key == "" {
		key = "__shared__"
	}

	pool, err := OpenPoolWithKey(ctx, dbcfg, nil, key)
	if err != nil {
		return fmt.Errorf("open pool for restore: %w", err)
	}
	defer func() {
		if retErr == nil {
			return
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), restoreMaintenanceTimeout)
		defer cancel()
		if closeErr := ClosePoolWithKey(closeCtx, key); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close restore pool: %w", closeErr))
		}
	}()

	var port, dbName, dbUser string
	if err := pool.QueryRow(ctx, "SHOW port").Scan(&port); err != nil {
		return fmt.Errorf("read embedded postgres port: %w", err)
	}
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		return fmt.Errorf("read current database name: %w", err)
	}
	if err := pool.QueryRow(ctx, "SELECT current_user").Scan(&dbUser); err != nil {
		return fmt.Errorf("read current user: %w", err)
	}

	// Resolve the embedded Postgres password from URL params, DBConfig, or default.
	embedded := parseEmbeddedOptions(databaseURL)
	password := embedded.dbPassword
	if password == "" {
		password = dbcfg.Password
	}
	if password == "" {
		password = "test"
	}

	slog.Info("restoring database from dump",
		"file", opts.DumpFile,
		"size_bytes", info.Size(),
		"port", port,
		"database", dbName,
	)

	if opts.RecreateDatabase {
		if err := recreateDatabase(ctx, port, dbUser, dbName, password); err != nil {
			return fmt.Errorf("drop/recreate database: %w", err)
		}
	}

	restoreStart := time.Now()
	args := []string{
		"--clean",
		"--if-exists",
		"--no-owner",
		"--no-privileges",
		"-h", "127.0.0.1",
		"-p", port,
		"-U", dbUser,
		"-d", dbName,
		opts.DumpFile,
	}
	cmd := exec.CommandContext(ctx, "pg_restore", args...)
	cmd.Env = envWithPGPassword(password)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		// pg_restore exit code 1 indicates warnings (e.g. "relation does not
		// exist" with --if-exists); any other exit code (including -1 when
		// terminated by a signal) indicates real failures.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			slog.Warn("pg_restore completed with warnings (continuing)",
				"err", err, "elapsed", time.Since(restoreStart))
		} else {
			return fmt.Errorf("pg_restore failed: %w", err)
		}
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled during restore: %w", err)
	}

	// Recreate dropped pooled connections so subsequent migration runs do not
	// reuse connections bound to the old database OID.
	if opts.RecreateDatabase {
		pool.Reset()
		if err := pool.Ping(ctx); err != nil {
			return fmt.Errorf("ping restored database pool: %w", err)
		}
	}

	slog.Info("database restore completed",
		"file", opts.DumpFile,
		"elapsed", time.Since(restoreStart),
	)
	return nil
}

// recreateDatabase connects to the "postgres" maintenance database via psql
// and drops/recreates the target database. SQL is piped via stdin so psql
// variable interpolation (:'var' / :"var") safely quotes identifiers.
func recreateDatabase(ctx context.Context, port, user, dbName, password string) error {
	slog.Info("dropping and recreating database", "database", dbName, "port", port)
	sql := strings.Join([]string{
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = :'target_db' AND pid <> pg_backend_pid();`,
		`DROP DATABASE IF EXISTS :"target_db";`,
		`CREATE DATABASE :"target_db";`,
	}, "\n")

	cmd := exec.CommandContext(ctx, "psql",
		"-X",
		"-h", "127.0.0.1",
		"-p", port,
		"-U", user,
		"-v", "ON_ERROR_STOP=1",
		"-v", "target_db="+dbName,
		"-d", "postgres",
	)
	cmd.Env = envWithPGPassword(password)
	cmd.Stdin = strings.NewReader(sql)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("psql drop/create database: %w", err)
	}
	return nil
}

func envWithPGPassword(password string) []string {
	env := os.Environ()
	filtered := env[:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PGPASSWORD=") {
			filtered = append(filtered, kv)
		}
	}
	return append(filtered, "PGPASSWORD="+password)
}
