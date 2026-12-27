// Package desktop holds what the adapters have in common: changes of the system as events,
// for all three, and the watchdog of the service on Windows and macOS. It has no build tags.
package desktop

import (
	"slices"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/platform"
)

// Calm is how long changes of one kind are collected into one event
// (platform.OS.Events).
const Calm = 250 * time.Millisecond

// Events collects what the system reports and delivers it in order. A reader that is late
// misses no kind: what happens while an event waits for him follows as one more event.
type Events struct {
	out  chan platform.Event
	wake chan struct{}
	done chan struct{}
	end  sync.Once
	gone chan struct{} // closed when out is

	mu      sync.Mutex
	pending []platform.EventKind
}

// NewEvents starts the delivery; Close ends it.
func NewEvents() *Events {
	e := &Events{out: make(chan platform.Event), wake: make(chan struct{}, 1), done: make(chan struct{}), gone: make(chan struct{})}
	go e.deliver()
	return e
}

// C is what platform.OS.Events returns.
func (e *Events) C() <-chan platform.Event { return e.out }

// Emit reports a change. It never waits, so a callback of the system may call it.
func (e *Events) Emit(k platform.EventKind) {
	e.mu.Lock()
	if !slices.Contains(e.pending, k) {
		e.pending = append(e.pending, k)
	}
	e.mu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Close closes the channel of C and returns when that is done. Later calls of Emit do
// nothing.
func (e *Events) Close() {
	e.end.Do(func() { close(e.done) })
	<-e.gone
}

func (e *Events) deliver() {
	defer close(e.gone)
	defer close(e.out)
	calm := time.NewTimer(0)
	defer calm.Stop()
	for {
		select {
		case <-e.wake:
		case <-e.done:
			return
		}
		calm.Reset(Calm)
		select {
		case <-calm.C:
		case <-e.done:
			return
		}
		e.mu.Lock()
		kinds := e.pending
		e.pending = nil
		e.mu.Unlock()
		for _, k := range kinds {
			select {
			case e.out <- platform.Event{Kind: k}:
			case <-e.done:
				return
			}
		}
	}
}
