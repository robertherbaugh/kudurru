package central_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/robertherbaugh/kudurru/internal/central"
	"github.com/robertherbaugh/kudurru/internal/central/centraltest"
)

// v010Tables returns a database with the empty tables of 0.1.0 (schema 3).
func v010Tables(t *testing.T) (dsn string, p *pgxpool.Pool) {
	t.Helper()
	dsn = centraltest.DSN(t)
	p = pool(t, dsn)
	ctx := t.Context()
	stmts := []string{`CREATE TABLE kudurru_meta(key text PRIMARY KEY,value text NOT NULL)`}
	for _, file := range []string{"0001_init.sql", "0002_audit.sql", "0003_querylog.sql"} {
		b, err := os.ReadFile("migrations/" + file) //nolint:gosec // fixed repository migration filenames
		if err != nil {
			t.Fatal(err)
		}
		stmts = append(stmts, string(b))
	}
	stmts = append(stmts, `INSERT INTO kudurru_meta VALUES('schema_version','3'),('compat_version','1')`)
	for _, s := range stmts {
		if _, err := p.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	return dsn, p
}

// v010 returns v010Tables and a transaction that holds a lock on the query
// log: a migration then waits inside its first statement, as it does for
// the rows of a large database.
func v010(t *testing.T) (dsn string, blocker pgx.Tx) {
	t.Helper()
	dsn, p := v010Tables(t)
	ctx := t.Context()
	blocker, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blocker.Rollback(context.Background()) })
	if _, err := blocker.Exec(ctx, `LOCK TABLE query IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	return dsn, blocker
}

func waitState(t *testing.T, db *central.DB, what string, ok func(central.State) bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok(db.State()) {
			return
		}
	}
	t.Fatalf("%s: state %+v", what, db.State())
}

func run(t *testing.T, o central.Options) *central.DB {
	t.Helper()
	db, err := central.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = db.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; db.Close() })
	return db
}

// TestSlowMigrationOutlastsReadLimits: neither the statement_timeout of the
// pool nor the limit of the connection check ends a migration, also not on a
// node that waits for the node that migrates (D451).
func TestSlowMigrationOutlastsReadLimits(t *testing.T) {
	const limit = 200 * time.Millisecond
	central.SetConnectTimeout(t, limit)
	dsn, blocker := v010(t)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("statement_timeout", "200")
	u.RawQuery = q.Encode()

	// A long backoff: a failed first attempt cannot succeed later unseen.
	o := central.Options{DSN: u.String(), MaxBackoff: time.Hour}
	first := run(t, o)
	waitState(t, first, "first node migrates", func(s central.State) bool { return s.Migrating })
	second := run(t, o)
	waitState(t, second, "second node waits", func(s central.State) bool { return s.Migrating })

	time.Sleep(4 * limit)
	for name, db := range map[string]*central.DB{"first": first, "second": second} {
		if s := db.State(); !s.Migrating || s.LastError != "" {
			t.Fatalf("%s node gave up: %+v", name, s)
		}
	}
	if err := blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, db := range map[string]*central.DB{"first": first, "second": second} {
		waitState(t, db, name, func(s central.State) bool {
			return s.Ready && !s.Migrating && s.SchemaVersion == central.SchemaVersion
		})
	}
}

// TestMigrateTimeout: an attempt that hangs ends, and leaves the tables as
// they were.
func TestMigrateTimeout(t *testing.T) {
	dsn, blocker := v010(t)
	db := run(t, central.Options{DSN: dsn, MigrateTimeout: 200 * time.Millisecond, MaxBackoff: time.Hour})
	waitState(t, db, "attempt ends", func(s central.State) bool { return s.LastError != "" && !s.Migrating && !s.Ready })
	if s := db.State(); !strings.Contains(s.LastError, "0004_dictionary_retention.sql") {
		t.Fatalf("state %+v", s)
	}
	if err := blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := pool(t, dsn).QueryRow(t.Context(), `SELECT value FROM kudurru_meta WHERE key='schema_version'`).Scan(&schema); err != nil || schema != "3" {
		t.Fatalf("schema %q %v", schema, err)
	}
}
