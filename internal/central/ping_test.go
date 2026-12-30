package central

import (
	"os"
	"testing"
	"time"
)

// A pool whose connections are all in use by this node's own reads is not an
// unreachable database.
func TestPingWithBusyPool(t *testing.T) {
	dsn := os.Getenv("KUDURRU_TEST_POSTGRES_DSN")
	if dsn == "" {
		if os.Getenv("KUDURRU_REQUIRE_POSTGRES") != "" {
			t.Fatal("KUDURRU_TEST_POSTGRES_DSN is empty")
		}
		t.Skip("no PostgreSQL: set KUDURRU_TEST_POSTGRES_DSN (make test-postgres)")
	}
	old := pingTimeout
	pingTimeout = 2 * time.Second
	t.Cleanup(func() { pingTimeout = old })
	db, err := Open(Options{DSN: dsn, MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if err := db.ping(t.Context()); err != nil {
		t.Fatalf("busy pool reported as an unreachable database: %v", err)
	}

	gone, err := Open(Options{DSN: "postgres://u@127.0.0.1:1/x?sslmode=disable", MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gone.Close)
	if err := gone.ping(t.Context()); err == nil {
		t.Fatal("ping of an absent server succeeded")
	}
}
