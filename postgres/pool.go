package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"cloud.google.com/go/cloudsqlconn"
	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver for database/sql
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/visdomtech/orcacommon/utils"
)

// cloudDialer abstracts a Cloud SQL connector for dependency injection.
type cloudDialer interface {
	Dial(ctx context.Context, instance string, opts ...cloudsqlconn.DialOption) (net.Conn, error)
	Close() error
}

// newCloudDialer creates a Cloud SQL dialer. Replaced in tests.
var newCloudDialer = func(ctx context.Context) (cloudDialer, error) {
	return cloudsqlconn.NewDialer(ctx, cloudsqlconn.WithLazyRefresh())
}

// poolRegistry is the process-wide registry of keyed database pools.
var poolRegistry poolRegistryType

// poolRegistryType tracks keyed database pools and their acquired resources.
type poolRegistryType struct {
	mu      sync.RWMutex
	entries map[string]*registryEntry
}

// registryEntry holds one keyed pool and the resources acquired during its
// creation (Cloud SQL dialers, test containers, etc.). The done channel is
// closed once the initial creation attempt (open pool + run migrations) finishes,
// allowing concurrent callers to wait rather than race.
type registryEntry struct {
	mu        sync.Mutex
	pool      *pgxpool.Pool
	resources []acquiredResource
	done      chan struct{} // closed when initial creation completes (success or failure)
}

// acquiredResource is a named cleanup callback attached to a registry entry.
type acquiredResource struct {
	name    string
	release func(context.Context) error
}

func (r *poolRegistryType) entryFor(key string) *registryEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.entries[key]
}

func (r *poolRegistryType) newEntry(key string) *registryEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[string]*registryEntry)
	}
	e := &registryEntry{done: make(chan struct{})}
	r.entries[key] = e
	return e
}

func (r *poolRegistryType) remove(key string) *registryEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[key]
	delete(r.entries, key)
	return e
}

// attachAcquired records a resource under an existing entry, standing in for
// the Cloud SQL dialer or TestContainer that Connect() would have provisioned.
func (r *poolRegistryType) attachAcquired(e *registryEntry, name string, release func(context.Context) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.resources = append(e.resources, acquiredResource{name: name, release: release})
}

// releaseAll invokes every resource's release callback in reverse acquisition
// order (most recent first). All callbacks run even if one fails.
func (e *registryEntry) releaseAll(ctx context.Context) {
	e.mu.Lock()
	resources := make([]acquiredResource, len(e.resources))
	copy(resources, e.resources)
	e.resources = nil
	e.mu.Unlock()
	for i := len(resources) - 1; i >= 0; i-- {
		if err := resources[i].release(ctx); err != nil {
			slog.Warn("failed to release acquired resource", "resource", resources[i].name, "error", err)
		}
	}
}

var (
	// embeddedInstances tracks running embedded Postgres processes along with
	// the data path and PID needed for graceful shutdown.
	embeddedInstances = make(map[string]embeddedInstance)
	embeddedPGLock    sync.Mutex

	// stopTimeout is the maximum time allowed for Postgres shutdown
	// before force-killing the process. Exported as a var for test overrides.
	stopTimeout = 15 * time.Second

	// startTimeout is the maximum time allowed for embedded Postgres to
	// start, including a first-run binary or supervisor download and initdb.
	startTimeout = 2 * time.Minute
)

type embeddedInstance struct {
	server       *embeddedpostgres.EmbeddedPostgres // library handle for started instances; nil for reused instances
	pid          int                                // Postgres process PID; 0 means no process to stop
	dataPath     string                             // Postgres data directory (for PID file verification and cleanup)
	ownsDataPath bool                               // true when Connect auto-created the data directory (cleaned up on stop)
	runtimePath  string                             // parent scratch directory for v2 session work dirs (removed when empty on stop)
}

// OpenPool returns the process-wide singleton pgxpool connection.
// The caller supplies the DBConfig (typically from AppConfig.DBConfig).
// The pool is created on the first call and reused on subsequent calls.
// Callers release it with ClosePoolWithKey or ClosePools during shutdown.
func OpenPool(ctx context.Context, dbcfg DBConfig, migrator *Migrator) (*pgxpool.Pool, error) {
	return OpenPoolWithKey(ctx, dbcfg, migrator, "__shared__")
}

// OpenPoolWithKey returns a keyed pgxpool connection. If the pool is not found,
// it is created with the given key and saved in the registry. The cached pool
// will be returned directly on subsequent calls with the same key.
//
// Migrations are executed on every call, including when returning a cached
// pool. Since Atlas migrations are idempotent (checking for pending migrations
// first), this is safe and ensures the schema is always up to date.
func OpenPoolWithKey(ctx context.Context, dbcfg DBConfig, migrator *Migrator, key string) (*pgxpool.Pool, error) {
	pool, err := resolvePool(ctx, dbcfg, key)
	if err != nil {
		return nil, err
	}
	if err := runMigrations(ctx, pool, migrator, key, dbcfg.MigrationSchema, dbcfg.RebaselineLastMigration); err != nil {
		return nil, err
	}
	return pool, nil
}

// resolvePool returns a keyed pgxpool connection from the registry, creating
// one if necessary. It handles pool caching, concurrent creation coordination,
// and Cloud SQL / standard connection provisioning. It does NOT run migrations;
// the caller (OpenPoolWithKey) is responsible for that.
func resolvePool(ctx context.Context, dbcfg DBConfig, key string) (*pgxpool.Pool, error) {
	if key == "" {
		return nil, errors.New("non-empty key is required")
	}

	// Fast path: return cached pool.
	if e := poolRegistry.entryFor(key); e != nil {
		e.mu.Lock()
		pool := e.pool
		e.mu.Unlock()
		if pool != nil {
			return pool, nil
		}
		// Pool is nil: creation may be in progress or failed. Wait for it.
		<-e.done
		e.mu.Lock()
		pool = e.pool
		e.mu.Unlock()
		if pool != nil {
			return pool, nil
		}
		// Creation failed; fall through to slow path.
	}

	// Slow path: create pool.
	// Use the entry's done channel to coordinate with concurrent Open/Close
	// callers. The creating goroutine closes done when finished (success or
	// failure), so others can wait rather than race.
	poolRegistry.mu.Lock()
	e := poolRegistry.entries[key]
	if e != nil {
		e.mu.Lock()
		pool := e.pool
		done := e.done
		e.mu.Unlock()
		if pool != nil {
			poolRegistry.mu.Unlock()
			return pool, nil
		}
		if done != nil {
			poolRegistry.mu.Unlock()
			// Another goroutine is creating; wait then re-enter fast path.
			<-done
			e.mu.Lock()
			pool = e.pool
			e.mu.Unlock()
			if pool != nil {
				return pool, nil
			}
			// Creation failed; fall through to create a new entry.
			poolRegistry.mu.Lock()
		}
	}
	// Create (or replace) the entry with a fresh done channel.
	if poolRegistry.entries == nil {
		poolRegistry.entries = make(map[string]*registryEntry)
	}
	e = &registryEntry{done: make(chan struct{})}
	poolRegistry.entries[key] = e
	poolRegistry.mu.Unlock()

	// Ensure done is closed on every exit path so waiters unblock.
	var pool *pgxpool.Pool
	var err error
	defer close(e.done)

	if dbcfg.CloudSQLInstance != "" {
		pool, err = openCloudSQL(ctx, dbcfg, e)
	} else {
		pool, err = Connect(ctx, dbcfg.ResolveURL(), key)
	}
	if err != nil {
		e.releaseAll(ctx)
		poolRegistry.remove(key)
		return nil, err
	}

	// Store the pool so concurrent waiters can use it.
	e.mu.Lock()
	e.pool = pool
	e.mu.Unlock()
	return pool, nil
}

// ClosePoolWithKey releases one keyed database pool created by OpenPoolWithKey.
// It closes the cached pgxpool, releases acquired resources (Cloud SQL dialers,
// test containers) in reverse acquisition order, and stops the embedded Postgres
// instance registered under the same key. The pool is closed before resources
// are released and before the embedded instance is stopped, matching
// ClosePools ordering. An empty key returns an error. An unknown key is a silent
// no-op and returns nil. After a successful close, OpenPoolWithKey with the
// same key creates a fresh pool.
//
// Cleanup is best-effort: every release and stop step runs even if an earlier
// one fails, and those failures are logged rather than returned, so the
// returned error only reports an invalid (empty) key. ctx is forwarded to the
// acquired-resource release callbacks; pgxpool.Close and the embedded stop
// wait (bounded by stopTimeout) are not ctx-bounded.
//
// Callers serialize Open/Close transitions per key and stop pool users before
// closing: a close must not race the first creation for the same key. A pool
// opened only after the close removed its entry is a separate generation and is
// not stopped by this call.
//
// Closing the "__shared__" pool (OpenPool) is allowed but drops the
// process-wide singleton; no ClosePool() wrapper is provided.
func ClosePoolWithKey(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("non-empty key is required")
	}

	entry := poolRegistry.remove(key)

	embeddedPGLock.Lock()
	inst, hadInstance := embeddedInstances[key]
	delete(embeddedInstances, key)
	embeddedPGLock.Unlock()

	if entry == nil && !hadInstance {
		slog.Debug("no database pool or embedded Postgres registered for key", "key", key)
		return nil
	}

	// Close pool first so release callbacks observe puddle.ErrClosedPool.
	if entry != nil {
		// Wait for in-flight creation to finish so we don't miss a pool
		// that hasn't been stored yet.
		if entry.done != nil {
			<-entry.done
		}
		entry.mu.Lock()
		pool := entry.pool
		entry.pool = nil
		entry.mu.Unlock()
		if pool != nil {
			pool.Close()
		}
		entry.releaseAll(ctx)
	}

	// Stop embedded Postgres after pool and resources are released.
	if hadInstance {
		stopWithForceKill(key, inst)
	}

	slog.Info("closed keyed database pool", "key", key, "hadPool", entry != nil, "stoppedEmbeddedPostgres", hadInstance)
	return nil
}

// ClosePools closes every pool and embedded Postgres instance currently
// registered. It is idempotent and attempts every registered key. Per-key
// cleanup failures are logged by ClosePoolWithKey rather than aborting the
// sweep; the returned error joins usage errors reported by individual closes
// (for example an empty key), not the logged release/stop failures.
//
// Applications should call this after HTTP servers, background workers, and
// other pool users have stopped. The postgres package does not install signal
// handlers and does not coordinate concurrent pool creation. Creation that
// starts after ClosePools snapshots the registry, or is still in flight while
// the sweep runs, is not coordinated by a package-wide shutdown flag; quiesce
// creators and serialize Open/Close transitions per key so application
// shutdown ordering is the synchronization boundary.
func ClosePools(ctx context.Context) error {
	keys := make(map[string]struct{})

	poolRegistry.mu.RLock()
	for key := range poolRegistry.entries {
		keys[key] = struct{}{}
	}
	poolRegistry.mu.RUnlock()

	embeddedPGLock.Lock()
	for key := range embeddedInstances {
		keys[key] = struct{}{}
	}
	embeddedPGLock.Unlock()

	var errs []error
	for key := range keys {
		if err := ClosePoolWithKey(ctx, key); err != nil {
			errs = append(errs, fmt.Errorf("close database pool %q: %w", key, err))
		}
	}
	return errors.Join(errs...)
}

// stopWithForceKill stops an embedded Postgres instance with a timeout and
// SIGKILL force-kill fallback. It is used by ClosePoolWithKey, Connect()
// replacement, and Connect() error-cleanup to ensure Postgres never blocks
// cleanup indefinitely.
//
// Library-started instances (server != nil) close through server.Close() first.
// Close stops Postgres through the supervisor and releases the data-dir lock
// and binary cache lease. Reused instances get SIGINT through
// signalPostgresFastShutdown, which verifies the process is Postgres. The
// process then gets stopTimeout to exit. If it survives, the function sends
// SIGKILL. After a confirmed stop, the function removes owned directories
// (runtime path and auto-created data path).
func stopWithForceKill(key string, inst embeddedInstance) {
	start := time.Now()
	slog.Info("stopping embedded Postgres", "key", key)
	if inst.server != nil {
		if closeErr := inst.server.Close(); closeErr != nil {
			slog.Warn("embedded Postgres close reported an error", "key", key, "error", closeErr)
		}
	} else {
		signalPostgresFastShutdown(key, inst.dataPath)
	}

	// Wait for the process to exit with a deadline.
	deadline := time.After(stopTimeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	processConfirmedDead := false
	for !processConfirmedDead {
		select {
		case <-deadline:
			slog.Warn("graceful stop timed out, will attempt force-kill", "key", key, "timeout", stopTimeout)
			goto forceKill
		case <-ticker.C:
			if inst.pid > 0 && !utils.IsProcessAlive(inst.pid) {
				slog.Info("embedded Postgres stopped", "key", key, "elapsed", time.Since(start).String())
				processConfirmedDead = true
			}
			// Attempt non-blocking waitpid to reap zombie processes.
			// Signal(0) returns nil for zombies (exited but not reaped),
			// so IsProcessAlive may report them as alive. ReapIfExited
			// reaps the zombie if we are the parent process (no-op on Windows).
			if !processConfirmedDead && inst.pid > 0 {
				if utils.ReapIfExited(inst.pid) {
					slog.Info("embedded Postgres stopped (reaped zombie)", "key", key, "elapsed", time.Since(start).String())
					processConfirmedDead = true
				}
			}
			// Also check PID file as fallback (e.g., reused instances).
			if !processConfirmedDead && inst.dataPath != "" {
				_, alive, _, _ := utils.CheckPIDFile(inst.dataPath)
				if !alive {
					processConfirmedDead = true
				}
			}
			// If no PID and no data path, nothing to wait for.
			if inst.pid <= 0 && inst.dataPath == "" {
				processConfirmedDead = true
			}
		}
	}

forceKill:
	if !processConfirmedDead && inst.pid > 0 {
		slog.Warn("embedded Postgres still alive, sending SIGKILL", "key", key, "pid", inst.pid)
		if killErr := utils.KillEmbeddedPG(inst.pid); killErr != nil {
			if errors.Is(killErr, utils.ErrNotPostgresProcess) {
				slog.Warn("PID is not a Postgres process, removing stale PID file only", "key", key, "pid", inst.pid)
			} else {
				slog.Error("failed to force-kill embedded Postgres", "key", key, "pid", inst.pid, "error", killErr)
			}
		} else {
			slog.Info("force-killed embedded Postgres", "key", key, "pid", inst.pid)
		}
	}

	// Final liveness check: only remove files/directories if the process is
	// actually dead. A non-Postgres process at the same PID means we must
	// not touch the directories it may still be using.
	if inst.pid > 0 && utils.IsProcessAlive(inst.pid) {
		slog.Warn("process still alive after stop attempt, skipping directory cleanup", "key", key, "pid", inst.pid)
		return
	}

	// Clean up PID file.
	if inst.dataPath != "" {
		pidFile := filepath.Join(inst.dataPath, "postmaster.pid")
		removeStalePIDFile(key, pidFile)
	}

	// Clean up directories we created. v2 already removes a started instance's
	// session child on Close, so remove only an empty parent to leave concurrent
	// sessions sharing this key's work directory untouched.
	if inst.runtimePath != "" {
		if inst.server != nil {
			if err := os.Remove(inst.runtimePath); err != nil && !os.IsNotExist(err) {
				slog.Debug("embedded runtime parent not removed", "key", key, "path", inst.runtimePath, "error", err)
			}
		} else if err := os.RemoveAll(inst.runtimePath); err != nil {
			slog.Warn("could not remove runtime directory", "key", key, "path", inst.runtimePath, "error", err)
		}
	}
	if inst.ownsDataPath && inst.dataPath != "" {
		if err := os.RemoveAll(inst.dataPath); err != nil {
			slog.Warn("could not remove auto-created data directory", "key", key, "path", inst.dataPath, "error", err)
		}
	}
	slog.Info("stopWithForceKill complete", "key", key, "elapsed", time.Since(start).String())
}

// removeStalePIDFile removes a postmaster.pid file after the process is
// confirmed dead. Logs a warning if removal fails.
func removeStalePIDFile(key string, pidFile string) {
	if err := os.Remove(pidFile); err != nil && !os.IsNotExist(err) {
		slog.Warn("could not remove stale postmaster.pid", "key", key, "path", pidFile, "error", err)
	}
}

// signalPostgresFastShutdown reads the PID from the postmaster.pid file and
// sends SIGINT directly to the Postgres process. SIGINT is Postgres' fast
// shutdown signal (equivalent to pg_ctl stop -m fast): the server rejects new
// connections, aborts in-progress transactions, and disconnects existing
// backends before a clean checkpoint.
//
// SIGTERM would instead request a smart shutdown, which waits for every client
// to disconnect. That hangs for the full stopTimeout when several pool keys
// share one embedded instance and their pools are closed (and stopped)
// sequentially, or when a dev server still holds connections; the timeout then
// escalates to SIGKILL and forces crash recovery on the next start. Fast
// shutdown avoids both without going through the pg_ctl subprocess, which can
// hang. It is called before the wait loop so shutdown is already in progress.
//
// On Windows (or when the data path is empty), this is a no-op.
func signalPostgresFastShutdown(key string, dataPath string) {
	if dataPath == "" {
		slog.Warn("no data path defined for postgres", "key", key)
		return
	}
	exists, alive, pid, err := utils.CheckPIDFile(dataPath)
	if err != nil {
		slog.Warn("could not read postmaster.pid for shutdown signal", "key", key, "error", err)
		return
	}
	if !exists {
		// Another key sharing this data directory already stopped the postmaster.
		slog.Debug("postmaster.pid absent, instance already stopped", "key", key)
		return
	}
	if !alive || pid <= 0 {
		slog.Warn("postmaster.pid references dead process, skipping shutdown signal", "key", key, "pid", pid)
		return
	}
	// Verify the process is actually Postgres before signaling it,
	// guarding against PID reuse after the original process has exited.
	if !utils.IsPostgresProcess(pid) {
		slog.Warn("PID is not a Postgres process, skipping shutdown signal", "key", key, "pid", pid)
		return
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		slog.Warn("could not find Postgres process for shutdown signal", "key", key, "pid", pid, "error", err)
		return
	}
	if err := process.Signal(syscall.SIGINT); err != nil {
		slog.Warn("could not send fast-shutdown signal to Postgres", "key", key, "pid", pid, "error", err)
		return
	}
	slog.Info("sent fast shutdown (SIGINT) to embedded Postgres", "key", key, "pid", pid)
}

func openCloudSQL(ctx context.Context, dbcfg DBConfig, entry *registryEntry) (*pgxpool.Pool, error) {
	d, err := newCloudDialer(ctx)
	if err != nil {
		return nil, fmt.Errorf("new Cloud SQL dialer: %w", err)
	}
	poolRegistry.attachAcquired(entry, "cloudsql dialer", func(context.Context) error {
		return d.Close()
	})

	dsn := fmt.Sprintf("user=%s password=%s dbname=%s sslmode=disable",
		dbcfg.User, dbcfg.Password, dbcfg.Name)
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	poolCfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return d.Dial(ctx, dbcfg.CloudSQLInstance)
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("new pool: %w", err)
	}
	return pool, nil
}

// embeddedRuntimePath returns the parent work directory for an embedded Postgres
// instance identified by key. embedded-postgres v2 creates a uniquely named
// session child under this parent and removes only that child on close. It never
// deletes the caller-supplied parent and keeps binaries in its own cache.
func embeddedRuntimePath(key string) string {
	return filepath.Join(os.TempDir(), "orcacommon-embedded-pg", key)
}

// embeddedPGVersion is the Postgres distribution version whose binaries are
// provisioned. v2 rejects a data directory whose PG_VERSION major differs from
// this version and never upgrades an existing data directory automatically.
const embeddedPGVersion = embeddedpostgres.V18

// embeddedProbeTimeout bounds the plpgsql capability probe run after a pool to
// an embedded Postgres instance is opened.
const embeddedProbeTimeout = 5 * time.Second

// embeddedStartLock serializes embedded provisioning per data path inside this
// process: the reuse probe and StartContext() must not interleave, or two callers
// both conclude "not running" and race two provisionings onto one directory.
// Cross-process data-dir and binary-cache exclusion is handled by v2 file locks.
var embeddedStartLock = struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}{locks: map[string]*sync.Mutex{}}

// lockEmbeddedStart blocks until dataPath is exclusively held and returns the
// release function. Lock order is data-path lock, then embeddedPGLock.
func lockEmbeddedStart(dataPath string) (unlock func()) {
	embeddedStartLock.mu.Lock()
	mu, ok := embeddedStartLock.locks[dataPath]
	if !ok {
		mu = &sync.Mutex{}
		embeddedStartLock.locks[dataPath] = mu
	}
	embeddedStartLock.mu.Unlock()

	mu.Lock()
	return mu.Unlock
}

// stopEmbeddedAfterFailure stops the embedded instance registered under key, or
// the instance described by fallback when nothing is registered yet. It is used
// when a provisioned server cannot serve this pool.
func stopEmbeddedAfterFailure(key string, fallback embeddedInstance) {
	embeddedPGLock.Lock()
	inst, registered := embeddedInstances[key]
	delete(embeddedInstances, key)
	embeddedPGLock.Unlock()

	if !registered {
		inst = fallback
	}
	stopWithForceKill(key, inst)
}

// noticeLegacyBinaries reports a reused postmaster that still runs from the
// legacy per-key runtime directory. Older v1 builds wiped that directory on
// start and removed its libraries. Only a restart moves such an instance to
// the v2 shared binaries cache, so Connect logs this at Info.
func noticeLegacyBinaries(key string, pid int, dataPath string) {
	if pid <= 0 {
		return
	}
	exe := processExecutable(pid)
	if exe == "" {
		return
	}
	// The process reports its real path, so resolve the runtime directory before
	// comparing: on macOS os.TempDir() reports /var/... while a process reports
	// /private/var/.... A missing directory means this key never used the pre-fix
	// layout.
	legacyDir, err := filepath.EvalSymlinks(embeddedRuntimePath(key))
	if err != nil {
		return
	}
	if !strings.HasPrefix(exe, legacyDir+string(os.PathSeparator)) {
		return
	}

	slog.Info("reused embedded Postgres still runs from the legacy runtime directory. Restart it to use the shared binaries cache",
		"key", key, "pid", pid, "dataPath", dataPath, "executable", exe)
}

// redirectServerLog points v2's session log path (postgres.log in the private
// WorkDir) at a persistent file under the data path. v2's Logger writer receives
// only a redacted tail at close, so linking the path lets the supervisor write
// live server output directly to logFilePath without an open handle in Go. It
// runs in BeforeStart, after v2 checks whether the data directory is empty. It
// uses an absolute target because callers can pass a relative data path.
func redirectServerLog(logFilePath string) embeddedpostgres.Hook {
	return func(_ context.Context, info embeddedpostgres.InstanceInfo) (func(context.Context) error, error) {
		absLogPath, err := filepath.Abs(logFilePath)
		if err != nil {
			return nil, fmt.Errorf("resolve server log path: %w", err)
		}
		f, err := os.OpenFile(absLogPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, fmt.Errorf("open persistent server log: %w", err)
		}
		if err := f.Close(); err != nil {
			return nil, fmt.Errorf("close persistent server log: %w", err)
		}
		src := filepath.Join(info.WorkDir, "postgres.log")
		if err := os.Remove(src); err != nil {
			return nil, fmt.Errorf("remove session log placeholder: %w", err)
		}
		if err := os.Symlink(absLogPath, src); err != nil {
			return nil, fmt.Errorf("link session log to persistent path: %w", err)
		}
		return nil, nil
	}
}

// processExecutable returns the executable path of pid, or "" when it cannot be
// determined.
func processExecutable(pid int) string {
	if target, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		return target
	}
	// No /proc (macOS): ps reports the executable path in the comm column.
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Connect returns a pgxpool.Pool for the given database URL.
//
// The key parameter identifies this connection for tracking embedded Postgres
// instances released by ClosePoolWithKey or ClosePools. When called via
// OpenPoolWithKey the key is the pool key; direct callers must also supply a
// unique non-empty string. An empty key returns an error.
//
// If dbURL starts with "postgres:embedded:", it spins up an embedded Postgres instance automatically.
// Query parameters after the prefix are parsed as options (e.g. "?datapath=/tmp/pgdata" sets the
// Postgres data directory via Storage.DataDir). Unrecognized parameters are ignored.
// If no datapath is specified, a temporary directory is created and cleaned up on failure.
//
// Reused embedded Postgres instances (detected via an existing postmaster.pid at
// the data path) are registered with their pool key and stopped through
// ClosePoolWithKey or ClosePools (SIGINT fast shutdown → SIGKILL fallback).
//
// An embedded instance is validated before the pool is returned: embedded-postgres
// v2 downloads binaries with SHA-256 verification into its leased cache, and
// plpgsql is probed after connect. An installation that cannot serve plpgsql
// fails here, with the instance stopped, instead of on the first statement
// that needs it.
//
// If dbURL starts with "postgres:tc:", it spins up a Testcontainer automatically.
// The container is released through ClosePoolWithKey or ClosePools when the
// caller is done with the registered pool.
func Connect(ctx context.Context, dbURL string, key string) (*pgxpool.Pool, error) {
	if key == "" {
		return nil, errors.New("non-empty key is required")
	}

	// Captured before dbURL is rewritten to a postgres:// URL below.
	isEmbedded := IsEmbeddedPostgres(dbURL)

	var tcContainer testcontainers.Container
	var effectiveDataPath string
	var embeddedPID int
	var ownsData bool
	var runtimeDir string
	var embeddedServer *embeddedpostgres.EmbeddedPostgres // started instance handle for failure cleanup

	if isEmbedded {
		slog.Info("'postgres:embedded:' detected — provisioning an embedded Postgres")

		// Parse optional query parameters appended after the prefix.
		// e.g. "postgres:embedded:?datapath=/tmp/pgdata"
		opts := parseEmbeddedOptions(dbURL)
		if opts.dbUser == "" {
			opts.dbUser = "test"
		}
		if opts.dbPassword == "" {
			opts.dbPassword = "test"
		}
		if opts.dbName == "" {
			opts.dbName = "test"
		}

		// Resolve the data path before probing so the per-data-path lock has a
		// stable key. The directory itself is created in the start branch, after
		// the runtime directory exists to be cleaned up on failure.
		effectiveDataPath = opts.dataPath
		if effectiveDataPath == "" {
			ownsData = true
			var err error
			effectiveDataPath, err = os.MkdirTemp("", "embedded-pg-*")
			if err != nil {
				return nil, fmt.Errorf("create temp data path: %w", err)
			}
		} else {
			var err error
			effectiveDataPath, err = filepath.Abs(effectiveDataPath)
			if err != nil {
				return nil, fmt.Errorf("resolve data path: %w", err)
			}
		}

		// Hold the data path for the whole probe → start → register section so a
		// concurrent Connect cannot probe "not running" while this call is about
		// to provision onto the same directory.
		unlock := lockEmbeddedStart(effectiveDataPath)
		defer unlock()

		// Check if an embedded Postgres is already running at the data path.
		// If so, reuse it instead of starting a new instance.
		if running, existingPort := utils.ReuseEmbeddedPG(effectiveDataPath); running {
			slog.Info("reusing existing embedded Postgres", "key", key, "dataPath", effectiveDataPath, "port", existingPort)
			// When reusing an existing data directory, the target database may not
			// exist (v2 creates a non-default database only on a fresh data directory).
			if err := ensureDatabaseExists("127.0.0.1", existingPort, opts.dbUser, opts.dbPassword, opts.dbName); err != nil {
				return nil, fmt.Errorf("ensure database %q exists: %w", opts.dbName, err)
			}

			// Read the PID for shutdown management.
			_, _, reusedPID, _ := utils.CheckPIDFile(effectiveDataPath)
			noticeLegacyBinaries(key, reusedPID, effectiveDataPath)

			embeddedPGLock.Lock()
			var old *embeddedInstance
			if prev, ok := embeddedInstances[key]; ok {
				slog.Warn("replacing existing embedded Postgres entry", "key", key)
				old = &prev
			}
			embeddedInstances[key] = embeddedInstance{pid: reusedPID, dataPath: effectiveDataPath}
			embeddedPGLock.Unlock()
			if old != nil {
				stopWithForceKill(key, *old)
			}

			slog.Info("connect to existing embedded postgres", "user", opts.dbUser, "port", existingPort, "dbName", opts.dbName)
			dbURL = fmt.Sprintf("postgres://%s:%s@localhost:%d/%s?sslmode=disable",
				opts.dbUser, opts.dbPassword, existingPort, opts.dbName)
		} else {
			port, err := utils.GetFreePort()
			if err != nil {
				if ownsData {
					_ = os.RemoveAll(effectiveDataPath)
				}
				return nil, fmt.Errorf("get free port: %w", err)
			}

			// WorkDir is a parent scratch directory. v2 creates and removes a
			// unique child inside it for each start and leaves it untouched.
			runtimeDir = embeddedRuntimePath(key)
			if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
				if ownsData {
					_ = os.RemoveAll(effectiveDataPath)
				}
				return nil, fmt.Errorf("create runtime directory: %w", err)
			}

			// cleanup removes the runtime parent when empty and, when Connect
			// created it, the data directory.
			cleanup := func() {
				_ = os.Remove(runtimeDir)
				if ownsData {
					_ = os.RemoveAll(effectiveDataPath)
				}
			}

			// Ensure the data path directory exists before probing writability.
			// When the caller supplies a data path, it may not exist yet
			// (first use). The embedded-postgres library would create it
			// during initdb, but our probe runs before that.
			if !ownsData {
				if mkErr := os.MkdirAll(effectiveDataPath, 0o700); mkErr != nil {
					cleanup()
					return nil, fmt.Errorf("create data path directory: %w", mkErr)
				}
			}

			// Pre-check data path writability to fail fast instead of
			// hanging in initdb when the path is not writable.
			if probeFile, probeErr := os.Create(filepath.Join(effectiveDataPath, ".orcacommon-probe")); probeErr != nil {
				cleanup()
				return nil, fmt.Errorf("unable to init database: data path not writable: %s: %w", effectiveDataPath, probeErr)
			} else {
				_ = probeFile.Close()
				_ = os.Remove(filepath.Join(effectiveDataPath, ".orcacommon-probe"))
			}

			cfg := embeddedpostgres.DefaultConfig().
				Username(opts.dbUser).
				Password(opts.dbPassword).
				Database(opts.dbName).
				Port(uint32(port)).
				Version(embeddedPGVersion).
				StartTimeout(startTimeout).
				StopTimeout(stopTimeout).
				Storage(embeddedpostgres.Storage{WorkDir: runtimeDir, DataDir: effectiveDataPath})

			// Keep live server output in a persistent log under dataPath. v2's
			// Logger only receives a redacted tail at cleanup time. The hook
			// creates the file after v2 checks for an empty data directory.
			// Windows skips symlinks because unprivileged processes cannot create them.
			logFilePath := filepath.Join(effectiveDataPath, "embedded-postgres.log")
			if runtime.GOOS != "windows" {
				cfg = cfg.Hooks(embeddedpostgres.Hooks{BeforeStart: []embeddedpostgres.Hook{redirectServerLog(logFilePath)}})
			}
			slog.Info("starting new embedded postgres with options", "DataPath", effectiveDataPath, "WorkDir", runtimeDir,
				"user", opts.dbUser, "dbName", opts.dbName, "port", port)

			postgres := embeddedpostgres.NewDatabase(cfg)

			// v2 binds instance lifetime to StartContext's ctx after readiness,
			// so detach caller cancellation. StartTimeout bounds startup and v2
			// closes the instance synchronously on a start error.
			if startErr := postgres.StartContext(context.WithoutCancel(ctx)); startErr != nil {
				cleanup()
				return nil, fmt.Errorf("start embedded postgres: %w", startErr)
			}

			// Read the PID from postmaster.pid for shutdown management.
			_, _, pid, pidErr := utils.CheckPIDFile(effectiveDataPath)
			if pidErr != nil || pid <= 0 {
				// Cannot manage shutdown without PID; stop now.
				_ = postgres.Close()
				cleanup()
				return nil, fmt.Errorf("read postmaster.pid after start: %w", pidErr)
			}
			embeddedPID = pid
			embeddedServer = postgres

			embeddedPGLock.Lock()
			var old *embeddedInstance
			if prev, ok := embeddedInstances[key]; ok {
				slog.Warn("replacing existing embedded Postgres entry", "key", key)
				old = &prev
			}
			embeddedInstances[key] = embeddedInstance{server: postgres, pid: pid, dataPath: effectiveDataPath, ownsDataPath: ownsData, runtimePath: runtimeDir}
			embeddedPGLock.Unlock()
			if old != nil {
				stopWithForceKill(key, *old)
			}

			dbURL = fmt.Sprintf("postgres://%s:%s@localhost:%d/%s?sslmode=disable",
				opts.dbUser, opts.dbPassword, port, opts.dbName)
			slog.Info("Embedded Postgres provisioned", "key", key, "port", port)
		}
	}

	if IsTestContainer(dbURL) {
		slog.Info("'postgres:tc:' detected — provisioning a TestContainer")

		left := strings.TrimPrefix(dbURL, "postgres:tc:")
		imageName := "postgres:17.5"
		if strings.HasPrefix(left, ":") {
			tag := strings.SplitN(left, ":", 2)[0]
			imageName = "postgres:" + tag
		}

		const (
			dbUser     = "test"
			dbPassword = "test"
			dbName     = "test"
		)

		req := testcontainers.ContainerRequest{
			Image:        imageName,
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_USER":     dbUser,
				"POSTGRES_PASSWORD": dbPassword,
				"POSTGRES_DB":       dbName,
			},
			WaitingFor: wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2),
		}
		c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: req,
			Started:          true,
		})
		if err != nil {
			return nil, fmt.Errorf("start testcontainer: %w", err)
		}
		tcContainer = c

		host, err := c.Host(ctx)
		if err != nil {
			_ = c.Terminate(context.Background())
			return nil, fmt.Errorf("container host: %w", err)
		}
		port, err := c.MappedPort(ctx, "5432")
		if err != nil {
			_ = c.Terminate(context.Background())
			return nil, fmt.Errorf("container port: %w", err)
		}

		dbURL = fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable",
			dbUser, dbPassword, host, port.Port(), dbName)
		slog.Info("TestContainer provisioned", "key", key, "host", host, "port", port.Port())

		// Register TestContainer for cleanup via the registry.
		if e := poolRegistry.entryFor(key); e != nil {
			poolRegistry.attachAcquired(e, "testcontainer", func(ctx context.Context) error {
				return tcContainer.Terminate(ctx)
			})
		}
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		if embeddedPID > 0 {
			// Use the shared stop-with-force-kill path instead of a bare
			// process kill.
			stopEmbeddedAfterFailure(key, embeddedInstance{server: embeddedServer, pid: embeddedPID, dataPath: effectiveDataPath, ownsDataPath: ownsData, runtimePath: runtimeDir})
		}
		if tcContainer != nil {
			_ = tcContainer.Terminate(context.Background())
		}
		return nil, fmt.Errorf("open pool: %w", err)
	}

	if isEmbedded {
		// A DO block is plpgsql, so it fails when the server cannot load its
		// libraries. This guards reused instances and broken library trees
		// alike.
		//
		// The probe keeps its own deadline: an already-expired caller context must
		// not be reported as a broken installation.
		probeCtx, cancelProbe := context.WithTimeout(context.WithoutCancel(ctx), embeddedProbeTimeout)
		_, probeErr := pool.Exec(probeCtx, `DO $$ BEGIN END $$`)
		cancelProbe()
		if probeErr != nil {
			pool.Close()
			stopEmbeddedAfterFailure(key, embeddedInstance{server: embeddedServer, pid: embeddedPID, dataPath: effectiveDataPath, ownsDataPath: ownsData, runtimePath: runtimeDir})
			return nil, fmt.Errorf("embedded Postgres cannot load plpgsql (instance stopped; check server log under %s): %w", effectiveDataPath, probeErr)
		}
	}

	return pool, nil
}

// embeddedOptions holds options parsed from the query string of a
// "postgres:embedded:" URL.
type embeddedOptions struct {
	dataPath   string
	dbUser     string
	dbPassword string
	dbName     string
}

// ensureDatabaseExists connects to the default "postgres" system database and
// creates targetDB if it does not already exist. This is necessary when reusing
// an existing embedded-postgres data directory, since the library only runs
// creates a non-default database only on a fresh data directory.
//
// Note: PostgreSQL does not allow parameterized database names in DDL, so we
// use quoteIdent to safely escape the identifier.
func ensureDatabaseExists(host string, port int, user, password, targetDB string) error {
	rootConnStr := fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=postgres sslmode=disable",
		host, port, dsnQuote(user), dsnQuote(password),
	)

	db, err := sql.Open("pgx", rootConnStr)
	if err != nil {
		return fmt.Errorf("connect to root postgres db: %w", err)
	}
	defer db.Close()

	var exists bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", targetDB).Scan(&exists); err != nil {
		return fmt.Errorf("query pg_database: %w", err)
	}

	if !exists {
		createSQL := "CREATE DATABASE " + quoteIdent(targetDB)
		if _, err := db.Exec(createSQL); err != nil {
			return fmt.Errorf("create database %q: %w", targetDB, err)
		}
		slog.Info("created database on existing embedded postgres", "database", targetDB)
	}
	return nil
}

// dsnQuote wraps a value in single quotes for use in a PostgreSQL key-value
// connection string, escaping embedded single-quotes and backslashes.
func dsnQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// parseEmbeddedOptions extracts options from query parameters appended to
// a "postgres:embedded:" URL. Unrecognized parameters are ignored.
//
// Supported parameters:
//
//	datapath — Postgres data directory (maps to Storage.DataDir)
func parseEmbeddedOptions(dbURL string) embeddedOptions {
	const prefix = "postgres:embedded:"
	i := strings.Index(dbURL, prefix)
	if i < 0 {
		return embeddedOptions{}
	}
	suffix := dbURL[i+len(prefix):]
	if !strings.HasPrefix(suffix, "?") {
		return embeddedOptions{}
	}
	q, err := url.ParseQuery(strings.TrimPrefix(suffix, "?"))
	if err != nil {
		slog.Warn("failed to parse embedded postgres query params", "error", err)
		return embeddedOptions{}
	}
	return embeddedOptions{
		dataPath:   q.Get("datapath"),
		dbUser:     q.Get("user"),
		dbPassword: q.Get("password"),
		dbName:     q.Get("name"),
	}
}
