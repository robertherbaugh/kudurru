package querylog

import (
	"net/netip"
	"testing"
	"time"
)

// TestExcludedEventOnlyReachesTheDedupIndex: an event of a client whose
// policy sets queryLog: false reaches no primary sink, live tail, additional
// sink or raw sink, with and without a privacy filter. The dedup index still
// learns it, so that a dnstap listener does not record the same query again,
// and a barrier behind it still runs.
func TestExcludedEventOnlyReachesTheDedupIndex(t *testing.T) {
	hide, err := NewPrivacy(PrivacyOptions{Mode: PrivacyHideDomainsClients})
	if err != nil {
		t.Fatal(err)
	}
	for name, privacy := range map[string]*Privacy{"no privacy filter": nil, "hide_domains_clients": hide} {
		t.Run(name, func(t *testing.T) {
			f := newFanFixture(t, nil, privacy)
			raw := f.sink("raw", &fanSink{raw: true})
			route := f.route(privacy, nil, spec("out"), spec("raw"))
			defer route.Release()
			index := NewDedupIndex(0, 0)
			f.async.SetDedup(index)

			hidden := ev("192.168.1.99", "excluded.example.")
			hidden.ClientPort, hidden.QType, hidden.QClass, hidden.Excluded = 4444, 1, 1, true
			at := hidden.Time
			if !route.Enqueue(hidden) {
				t.Fatal("the excluded event was not accepted")
			}
			passed := make(chan struct{})
			f.async.AfterQueued(func() { close(passed) })
			select {
			case <-passed:
			case <-time.After(5 * time.Second):
				t.Fatal("the excluded event stalled an AfterQueued barrier")
			}
			// The queue is FIFO: once the next event is everywhere, the
			// excluded one would have been too.
			route.Enqueue(ev("192.168.1.77", "logged.example."))
			waitFor(t, "every sink", func() bool {
				_, n := f.primary.count()
				return n >= 1 && len(raw.names()) >= 1 && len(f.get("out").names()) >= 1
			})
			if _, n := f.primary.count(); n != 1 {
				t.Errorf("the primary sink has %d events, want 1", n)
			}
			if got := raw.names(); len(got) != 1 || got[0] != "logged.example." {
				t.Errorf("the raw sink received %v", got)
			}
			if got := f.get("out").names(); len(got) != 1 {
				t.Errorf("the additional sink received %v", got)
			}
			if got := f.tail.Recent(0, 0); len(got) != 1 || got[0].ID != 1 {
				t.Errorf("the live tail holds %d events, want the logged one with the first ID", len(got))
			}
			if !index.Claim(NewDedupKey(netip.MustParseAddr("192.168.1.99"), 4444, 1, 1, "excluded.example."), at, at) {
				t.Error("the dedup index does not know the excluded query")
			}
		})
	}
}

// TestExcludedEventsCountForABarrier: excluded events that were queued
// before AfterQueued, with the collector held in a write, are counted off
// like every other event.
func TestExcludedEventsCountForABarrier(t *testing.T) {
	gate := make(chan struct{})
	primary := &blockingSink{recSink: &recSink{}, block: gate}
	a := NewAsyncWith(AsyncOptions{Sink: primary, BatchSize: 1, QueueSize: 16})
	a.Enqueue(ev("192.0.2.1", "held."))
	waitFor(t, "collector to enter the write", func() bool { return len(a.queue) == 0 })
	for range 3 {
		hidden := ev("192.0.2.2", "excluded.")
		hidden.Excluded = true
		a.Enqueue(hidden)
	}
	passed := make(chan struct{})
	a.AfterQueued(func() { close(passed) })
	close(gate)
	select {
	case <-passed:
	case <-time.After(5 * time.Second):
		t.Fatal("excluded events stalled the barrier")
	}
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, n := primary.count(); n != 1 {
		t.Fatalf("%d events written, want 1", n)
	}
}
