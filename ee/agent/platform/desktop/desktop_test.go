package desktop

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

func TestEventsAreCollected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := NewEvents()
		start := time.Now()
		for range 100 {
			e.Emit(platform.EventNetwork)
			e.Emit(platform.EventSteering)
			time.Sleep(time.Millisecond)
		}
		for _, want := range []platform.EventKind{platform.EventNetwork, platform.EventSteering} {
			if got := <-e.C(); got.Kind != want {
				t.Fatalf("got %s, want %s", got.Kind, want)
			}
		}
		if took := time.Since(start); took != Calm {
			t.Errorf("the events came after %s", took)
		}
		select {
		case got := <-e.C():
			t.Errorf("one more event: %s", got.Kind)
		case <-time.After(time.Minute):
		}
		e.Close()
	})
}

// TestLateReader: an event that nobody has read yet does not swallow what follows.
func TestLateReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := NewEvents()
		e.Emit(platform.EventNetwork)
		time.Sleep(time.Second) // it waits for its reader
		e.Emit(platform.EventNetwork)
		e.Emit(platform.EventWake)
		for _, want := range []platform.EventKind{platform.EventNetwork, platform.EventNetwork, platform.EventWake} {
			if got := <-e.C(); got.Kind != want {
				t.Fatalf("got %s, want %s", got.Kind, want)
			}
		}
		e.Close()
	})
}

func TestEventsClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, wait := range []time.Duration{0, Calm / 2, time.Second} {
			e := NewEvents()
			e.Emit(platform.EventWake)
			time.Sleep(wait)
			e.Close()
			e.Close()
			if _, open := <-e.C(); open {
				t.Error("the channel is open")
			}
			e.Emit(platform.EventWake) // a callback that comes late
		}
	})
}

func TestWatch(t *testing.T) {
	broken := errors.New("broken")
	synctest.Test(t, func(t *testing.T) {
		n := 0
		// Two failures are forgiven each time, three in a row are not.
		pattern := []error{nil, broken, broken, nil, broken, broken, broken, nil}
		err := Watch(t.Context(), func(context.Context) error { n++; return pattern[n-1] })
		if !errors.Is(err, broken) || n != 7 {
			t.Errorf("%d checks, %v", n, err)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := Watch(t.Context(), func(ctx context.Context) error { <-ctx.Done(); time.Sleep(time.Hour); return nil })
		if err == nil || time.Since(start) > 20*time.Second {
			t.Errorf("an agent that hangs: %v after %s", err, time.Since(start))
		}
		time.Sleep(2 * time.Hour) // the checks end
	})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		if err := Watch(ctx, func(context.Context) error { return nil }); err != nil {
			t.Error(err)
		}
	})
}
