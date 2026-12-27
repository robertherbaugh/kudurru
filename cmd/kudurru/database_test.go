package main

import (
	"bytes"
	"strings"
	"testing"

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
