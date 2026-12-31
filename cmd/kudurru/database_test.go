package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/robertherbaugh/kudurru/internal/central/centraltest"
)

func runDatabaseMigrate(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := newRootWith(&cliOpts{})
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"database", "migrate"}, args...))
	err := root.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

func TestDatabaseMigrateNeedsADatabase(t *testing.T) {
	if _, _, err := runDatabaseMigrate(t); err == nil || !strings.Contains(err.Error(), "database.dsn") {
		t.Fatalf("no database configured: %v", err)
	}
	if _, _, err := runDatabaseMigrate(t, "--timeout", "0s"); err == nil || !strings.Contains(err.Error(), "--timeout") {
		t.Fatalf("zero timeout: %v", err)
	}
}

func TestDatabaseMigrate(t *testing.T) {
	t.Setenv("KUDURRU_DATABASE__DSN", centraltest.DSN(t))
	out, steps, err := runDatabaseMigrate(t)
	if err != nil || !strings.Contains(out, "Changed the tables to schema") || !strings.Contains(steps, "0001_init.sql") {
		t.Fatalf("first run: %q %q %v", out, steps, err)
	}
	out, steps, err = runDatabaseMigrate(t)
	if err != nil || !strings.Contains(out, "are current") || steps != "" {
		t.Fatalf("second run: %q %q %v", out, steps, err)
	}
}

// TestDatabaseMigrateReportsPlaceholders: the command says how many names
// it added for statistics that 0.1.0 stored without one (D458).
func TestDatabaseMigrateReportsPlaceholders(t *testing.T) {
	dsn := centraltest.DSN(t)
	t.Setenv("KUDURRU_DATABASE__DSN", dsn)
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	stmts := []string{`CREATE TABLE kudurru_meta(key text PRIMARY KEY,value text NOT NULL)`}
	for _, file := range []string{"0001_init.sql", "0002_audit.sql", "0003_querylog.sql"} {
		b, err := os.ReadFile("../../internal/central/migrations/" + file) //nolint:gosec // fixed repository migration filenames
		if err != nil {
			t.Fatal(err)
		}
		stmts = append(stmts, string(b))
	}
	stmts = append(stmts, `INSERT INTO kudurru_meta VALUES('schema_version','3'),('compat_version','1');
		INSERT INTO rollup_domain_1d(ts,node,domain,total) VALUES(0,1,1,5),(0,2,2,5)`)
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := runDatabaseMigrate(t)
	if err != nil || !strings.Contains(out, "Changed the tables to schema") || !strings.Contains(out, "under 4 names that start with unknown-") {
		t.Fatalf("%q %v", out, err)
	}
}
