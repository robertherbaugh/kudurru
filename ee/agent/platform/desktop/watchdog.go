package desktop

import (
	"context"
	"fmt"
	"time"
)

// The watchdog of dev-docs/device-agent.md 12: a service manager starts a process again
// that has ended, but not one that only stopped answering.
const (
	WatchEvery  = 5 * time.Second
	WatchMisses = 3
)

// Watch asks healthy every WatchEvery. It returns the last error after WatchMisses
// failures in a row, and nil when ctx ends. A check that hangs counts as a failure.
func Watch(ctx context.Context, healthy func(context.Context) error) error {
	t := time.NewTicker(WatchEvery)
	defer t.Stop()
	for missed := 0; ; {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		err := check(ctx, healthy)
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil:
			missed = 0
		default:
			if missed++; missed == WatchMisses {
				return fmt.Errorf("the agent failed %d checks in a row: %w", missed, err)
			}
		}
	}
}

func check(ctx context.Context, healthy func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, WatchEvery*4/5)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- healthy(ctx) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
