package devices

import (
	"container/list"
	"net/netip"
	"sync"
	"time"
)

const (
	// activationTries is how many codes a person may try per minute, lookups and
	// confirmations together (dev-docs/device-agent.md 8.1).
	activationTries = 10
	// maxWindows bounds the memory of one limiter. An attacker with more sources
	// than this makes the oldest windows forgotten, never the memory grow.
	maxWindows = 65536
)

// limiter counts events by key in fixed windows. It is safe for concurrent use.
type limiter struct {
	limit  int
	window time.Duration

	mu      sync.Mutex
	entries map[string]*list.Element // of *window
	order   *list.List               // by start, oldest first
}

type window struct {
	key    string
	start  time.Time
	count  int
	before int // count of the window before this one
}

func newLimiter(limit int, every time.Duration) *limiter {
	return &limiter{limit: limit, window: every, entries: map[string]*list.Element{}, order: list.New()}
}

// take counts one event. ok is false when the window already had its limit; the event
// is then not allowed and retry is the time until the next window.
func (l *limiter) take(key string, now time.Time) (retry time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.current(key, now)
	w.count++
	return w.start.Add(l.window).Sub(now), w.count <= l.limit
}

// full reports whether the window already has its limit, without counting.
func (l *limiter) full(key string, now time.Time) (retry time.Duration, full bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return 0, false
	}
	w := e.Value.(*window)
	if !l.within(w, now) || w.count < l.limit {
		return 0, false
	}
	return w.start.Add(l.window).Sub(now), true
}

// first counts one event and reports whether it is the first of its window. missed is
// how many of the window before were not the first.
func (l *limiter) first(key string, now time.Time) (missed int, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.current(key, now)
	w.count++
	return max(w.before-1, 0), w.count == 1
}

// forget undoes everything counted for a key.
func (l *limiter) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.entries[key]; ok {
		l.drop(e)
	}
}

// within is also false after the clock was put back, so that nobody is locked out
// until the old time comes again.
func (l *limiter) within(w *window, now time.Time) bool {
	return !now.Before(w.start) && now.Sub(w.start) < l.window
}

// current returns the window of now. The caller holds mu.
func (l *limiter) current(key string, now time.Time) *window {
	for e := l.order.Front(); e != nil && now.Sub(e.Value.(*window).start) >= 2*l.window; e = l.order.Front() {
		l.drop(e)
	}
	e, ok := l.entries[key]
	if ok && l.within(e.Value.(*window), now) {
		return e.Value.(*window)
	}
	w := &window{key: key, start: now}
	if ok {
		w.before = e.Value.(*window).count
		l.drop(e)
	} else if len(l.entries) >= maxWindows {
		l.drop(l.order.Front())
	}
	l.entries[key] = l.order.PushBack(w)
	return w
}

func (l *limiter) drop(e *list.Element) {
	delete(l.entries, l.order.Remove(e).(*window).key)
}

// source is the key of the limits per source (dev-docs/device-agent.md 5.9): an IPv4
// address or an IPv6 /64, because one household or one attacker has a whole /64.
// Requests without a known address share one key.
func source(addr netip.Addr) string {
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		p, _ := addr.Prefix(64)
		return p.String()
	}
	if !addr.IsValid() {
		return "unknown"
	}
	return addr.String()
}
