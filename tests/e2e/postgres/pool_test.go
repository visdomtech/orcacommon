//go:build e2e

package postgres_e2e

import (
	"context"
	"testing"

	pg "github.com/visdomtech/orcacommon/postgres"
)

func TestSharedPool_TestContainerFixture(t *testing.T) {
	if sharedPool == nil {
		t.Fatal("shared pool was not created by TestMain")
	}
	if err := sharedPool.Ping(context.Background()); err != nil {
		t.Fatalf("ping shared pool: %v", err)
	}
}

func TestConnect_NormalURL(t *testing.T) {
	ctx := context.Background()
	dbName := freshDatabase(t)

	pool, err := pg.Connect(ctx, databaseDSN(t, dbName), testKey(t, "connect"))
	if err != nil {
		t.Fatalf("Connect with plain URL: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func TestOpenPool_Singleton(t *testing.T) {
	ctx := context.Background()
	cfg := pg.DBConfig{DatabaseURLTemplate: "postgres:tc:"}

	pool, err := pg.OpenPool(ctx, cfg, nil)
	if err != nil {
		t.Fatalf("OpenPool on cached fixture: %v", err)
	}
	if pool != sharedPool {
		t.Fatal("expected OpenPool to return the shared fixture pool")
	}
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func TestOpenPool_RunsMigrations(t *testing.T) {
	dbName := freshDatabase(t)
	key := testKey(t, "migrations")
	closeKey(t, key)

	pool := openKeyedPoolOK(t, dbName, key, pg.NewMigrator(loadMigrationsFS(t)), "public", "")
	if err := pool.Ping(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}

	db := openSQLDB(t, dbName)
	if !tableExists(t, db, "public", "atlas_schema_revisions") {
		t.Fatal("expected atlas_schema_revisions table to exist after OpenPool")
	}
}

func TestOpenPoolWithKey_RunsMigrationsOnCachedPool(t *testing.T) {
	dbName := freshDatabase(t)
	key := testKey(t, "cached")
	closeKey(t, key)

	migrator := pg.NewMigrator(loadMigrationsFS(t))
	pool1 := openKeyedPoolOK(t, dbName, key, migrator, "public", "")
	pool2 := openKeyedPoolOK(t, dbName, key, migrator, "public", "")

	if pool1 != pool2 {
		t.Fatal("expected same pool on second call")
	}

	db := openSQLDB(t, dbName)
	if !tableExists(t, db, "public", "atlas_schema_revisions") {
		t.Fatal("expected atlas_schema_revisions table after cached migration run")
	}
}

func TestOpenPoolWithKey_SequentialKeyReuseSameDatabase(t *testing.T) {
	ctx := context.Background()
	dbName := freshDatabase(t)
	key1 := testKey(t, "k1")
	key2 := testKey(t, "k2")
	closeKey(t, key1)
	closeKey(t, key2)

	pool1 := openKeyedPoolOK(t, dbName, key1, nil, "public", "")
	if err := pool1.Ping(ctx); err != nil {
		t.Fatalf("ping k1: %v", err)
	}
	if err := pg.ClosePoolWithKey(ctx, key1); err != nil {
		t.Fatalf("ClosePoolWithKey k1: %v", err)
	}

	pool2 := openKeyedPoolOK(t, dbName, key2, nil, "public", "")
	if err := pool2.Ping(ctx); err != nil {
		t.Fatalf("ping k2: %v", err)
	}
	if err := pg.ClosePoolWithKey(ctx, key2); err != nil {
		t.Fatalf("ClosePoolWithKey k2: %v", err)
	}
}
