package oswin

import (
	"testing"
	"time"
)

// TestCrashLoopIsNoticed: in an open group the agent gives DNS back after 5 crashes within
// 3 minutes (dev-docs/device-agent.md 11.9). It can count them only if Windows starts it
// often enough: with a pause of a minute the rule never holds, and a computer whose agent
// dies again and again has no DNS most of the time. One that hangs lives longest: up to
// 30 seconds, until the watchdog ends it.
func TestCrashLoopIsNoticed(t *testing.T) {
	const crashes, window = 5, 3 * time.Minute // crashesAtMost and crashWindow of package engine
	pause := func(failure int) time.Duration { return restarts[min(failure, len(restarts)-1)] }
	for before := range 30 { // failures of the same day, long ago; Windows counts them too
		for _, lives := range []time.Duration{0, 2 * time.Second, 10 * time.Second, 30 * time.Second} {
			var first, now time.Duration
			for i := range crashes {
				now += lives + pause(before+i)
				if i == 0 {
					first = now
				}
			}
			if now-first > window {
				t.Fatalf("after %d failures of the day, %d starts of an agent that lives %v take %v", before, crashes, lives, now-first)
			}
		}
	}
	for _, d := range restarts {
		if d < time.Second {
			t.Errorf("a pause of %v keeps the processor busy", d)
		}
	}
}
