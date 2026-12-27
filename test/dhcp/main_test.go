//go:build linux

package main

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/dhcp"
)

func TestShutdownDuringLeasePoll(t *testing.T) {
	store, err := dhcp.OpenLeases(filepath.Join(t.TempDir(), "dhcp.db"), configs()[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var admitted context.Context
	err = pollLeases(ctx, func(poll context.Context) error {
		admitted = poll
		if deadline, ok := poll.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
			t.Fatal("the in-flight poll needs its own bounded deadline")
		}
		// Shutdown can begin between two stores in the same snapshot.
		stop()
		_, err := store.List(poll)
		return err
	})
	if err != nil {
		t.Fatalf("in-flight lease poll failed during shutdown: %v", err)
	}
	if admitted == nil || !errors.Is(admitted.Err(), context.Canceled) {
		t.Fatal("poll lifetime was not released")
	}
	if err := pollLeases(ctx, func(context.Context) error {
		t.Fatal("new snapshot started after shutdown")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownPreservesLeasePollFailure(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	err := pollLeases(ctx, func(context.Context) error {
		stop()
		return sql.ErrTxDone
	})
	if !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("lost independent transaction failure during shutdown: %v", err)
	}
}
