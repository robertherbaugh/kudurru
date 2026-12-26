package engine

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/stub"
)

// Reply is an answer of the server.
type Reply struct {
	Msg *dns.Msg
	Tag string // the header Kudurru-Config; empty when it is missing
}

// Conn is one proven connection to one endpoint. A future transport (DoH3) is another
// implementation.
type Conn interface {
	// Exchange sends one query. A refusal of the device is a *Denied.
	Exchange(ctx context.Context, wire []byte) (Reply, error)
	// Probe asks for the health name (5.7).
	Probe(ctx context.Context) error
	// RTT is how long the first probe took.
	RTT() time.Duration
	// Close ends the connection at once, with everything that is under way on it.
	Close()
}

// Dialer runs one race and returns a winner that has passed its probe (11.5). A patient
// race gives an address time enough for a satellite link; no query waits for its end.
type Dialer func(ctx context.Context, patient bool) (Conn, error)

// The times of the breaker (11.5).
const (
	hardLimit     = 4 * time.Second // of one query
	softLeast     = 300 * time.Millisecond
	softMost      = time.Second
	probeLeast    = 100 * time.Millisecond
	probeMost     = time.Second
	raceLeast     = time.Second
	raceMost      = 3 * time.Second // that anybody waits for a race
	raceLongest   = 8 * time.Second // of a patient race: the name, 6 s for an address, the starts
	firstRTT      = 100 * time.Millisecond
	retryMax      = 30 * time.Second
	flapWindow    = 5 * time.Minute
	flapOpenings  = 3
	flapSpacing   = 5 * time.Second
	queryAttempts = 3
)

var (
	errTimeout = errors.New("the server did not answer in time")
	errMoved   = errors.New("the network has changed")
)

func clamp(d, low, high time.Duration) time.Duration { return min(max(d, low), high) }

// Health keeps one connection to the server and is the circuit breaker in front of it:
// closed while there is a connection, open otherwise. Queries of programs never probe
// an open breaker, so an outage costs one short wait and then nothing (11.5).
type Health struct {
	dial   Dialer
	change func(c Conn, err error)
	delay  func(failures int, err error) time.Duration

	ctx     context.Context
	stop    context.CancelFunc
	work    sync.WaitGroup
	racing  chan struct{} // a semaphore: one race at a time
	kicked  chan struct{}
	left    chan struct{} // the network of the present race is gone, for Run
	opened  chan struct{} // the breaker opened, for Run
	changes chan struct{} // a semaphore: change is called in order

	mu       sync.Mutex
	cur      Conn
	srtt     time.Duration
	heard    time.Time // when cur answered last
	check    *check
	openings []time.Time
	moved    bool // until the next race ends, a loss is the network's doing
	closed   bool
}

// check is one examination of a connection that all waiting queries share.
type check struct {
	done chan struct{}
	conn Conn // afterwards: the same one, its replacement, or nil
}

// NewHealth returns a breaker that is open. change is called, in order, with each new
// connection, and with nil and the reason after each failed race; queries that waited
// go on only after it returned. delay says how long to wait after so many failures in
// a row; a negative time waits for Kick.
func NewHealth(dial Dialer, change func(Conn, error), delay func(int, error) time.Duration) *Health {
	h := &Health{
		dial: dial, change: change, delay: delay, racing: make(chan struct{}, 1), kicked: make(chan struct{}, 1),
		left: make(chan struct{}, 1), opened: make(chan struct{}, 1), changes: make(chan struct{}, 1), srtt: firstRTT,
	}
	h.ctx, h.stop = context.WithCancel(context.Background())
	return h
}

// Close ends everything and closes the connection.
func (h *Health) Close() {
	h.mu.Lock()
	h.closed = true // no work starts from here on
	h.mu.Unlock()
	h.stop()
	h.work.Wait()
	h.mu.Lock()
	c := h.cur
	h.cur = nil
	h.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Kick races now: after a change of the network, a wake, on a request of the user and
// for settings with other endpoints. The present connection serves until the race ends.
func (h *Health) Kick() { signal(h.kicked) }

// Verify probes the present connection now.
func (h *Health) Verify() {
	h.mu.Lock()
	c := h.cur
	h.mu.Unlock()
	if c != nil {
		h.suspect(c, nil)
	}
}

// Moved says that the network has changed: a race starts, and the present connection has
// one round trip to show that it still works. If it does not, nobody waits for it.
func (h *Health) Moved() {
	defer h.Kick()
	defer signal(h.left)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.moved = true
	h.openings = nil // how good the last network was says nothing about this one
	c := h.cur
	if c == nil || h.closed {
		return
	}
	h.work.Go(func() {
		if h.probe(c) != nil {
			h.replace(c, nil, errMoved)
		}
	})
}

// Drop closes the connection without a question, because its endpoint is not among the
// settings any more or nothing is left to connect to.
func (h *Health) Drop(why error) {
	if c := h.current(); c != nil {
		h.replace(c, nil, why)
	}
}

func (h *Health) current() Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cur
}

func (h *Health) soft() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return clamp(4*h.srtt, softLeast, softMost)
}

func (h *Health) answered(c Conn, took time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cur == c {
		h.srtt += (took - h.srtt) / 8
		h.heard = time.Now()
	}
}

func (h *Health) heardSince(c Conn, at time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cur == c && h.heard.After(at)
}

// Do sends one query. It returns stub.ErrDown when the server is not usable; a query
// never lasts longer than 4 seconds.
func (h *Health) Do(ctx context.Context, wire []byte) (Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, hardLimit)
	defer cancel()
	c := h.current()
	if c == nil {
		return Reply{}, stub.ErrDown
	}
	type result struct {
		conn  Conn
		reply Reply
		err   error
	}
	results := make(chan result, queryAttempts)
	var looked time.Time // since when an answer to anybody shows that c works
	send := func() {
		conn, at := c, time.Now()
		looked = at
		go func() {
			r, err := conn.Exchange(ctx, wire)
			if err == nil {
				h.answered(conn, time.Since(at))
			}
			results <- result{conn, r, err}
		}()
	}
	send()
	attempts, failed := 1, false
	soft := time.NewTimer(h.soft())
	defer soft.Stop()
	var ck *check
	var done chan struct{}
	for {
		select {
		case <-ctx.Done():
			return Reply{}, errTimeout
		case r := <-results:
			if r.err == nil {
				return r.reply, nil
			}
			if ctx.Err() != nil {
				return Reply{}, errTimeout
			}
			if r.conn != c {
				continue // an old connection; the query is on the new one already
			}
			failed = true
			if done == nil {
				ck = h.suspect(c, r.err)
				done = ck.done
			}
		case <-soft.C:
			// A connection that answered others meanwhile is only slow, so far: it can still
			// fall silent before this query is answered.
			at := time.Now()
			if h.heardSince(c, looked) {
				looked = at
				soft.Reset(h.soft())
			} else if done == nil {
				ck = h.suspect(c, nil)
				done = ck.done
			}
		case <-done:
			done = nil
			switch {
			case ck.conn == nil:
				return Reply{}, stub.ErrDown
			case ck.conn == c && !failed:
				looked = time.Now() // slow: it has until the hard limit
				soft.Reset(softMost)
				continue
			case attempts == queryAttempts:
				return Reply{}, errTimeout
			}
			c, failed = ck.conn, false
			attempts++
			send()
			soft.Reset(h.soft())
		}
	}
}

// suspect starts the examination of a connection, or joins the one that runs. err is
// what a query met on it; nil means silence.
func (h *Health) suspect(c Conn, err error) *check {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cur != c || h.closed { // somebody was faster
		ck := &check{done: make(chan struct{}), conn: h.cur}
		close(ck.done)
		return ck
	}
	if h.check != nil {
		return h.check
	}
	ck := &check{done: make(chan struct{})}
	h.check = ck
	h.work.Go(func() {
		conn := h.examine(c, err)
		h.mu.Lock()
		ck.conn = conn
		h.check = nil
		h.mu.Unlock()
		close(ck.done)
	})
	return ck
}

// examine probes a connection and, when it is dead or the server refuses the device
// there, runs one race for a new one.
func (h *Health) examine(c Conn, err error) Conn {
	h.mu.Lock()
	srtt := h.srtt
	h.mu.Unlock()
	if denied := (*Denied)(nil); !errors.As(err, &denied) {
		if err = h.probe(c); err == nil {
			return c
		}
	}
	next, raceErr := h.race(c, clamp(8*srtt, raceLeast, raceMost))
	if raceErr != nil {
		err = raceErr
	}
	return h.replace(c, next, err)
}

func (h *Health) probe(c Conn) error {
	h.mu.Lock()
	limit := clamp(2*h.srtt, probeLeast, probeMost)
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(h.ctx, limit)
	defer cancel()
	at := time.Now()
	err := c.Probe(ctx)
	if err == nil {
		h.answered(c, time.Since(at))
	}
	return err
}

// race is a race that queries wait for, because of a connection that is dead. While it
// waited for another race, somebody may have settled what becomes of the connection.
func (h *Health) race(dead Conn, limit time.Duration) (Conn, error) {
	select {
	case h.racing <- struct{}{}:
		defer func() { <-h.racing }()
	case <-h.ctx.Done():
		return nil, h.ctx.Err()
	}
	if h.current() != dead {
		return nil, errGone
	}
	ctx, cancel := context.WithTimeout(h.ctx, limit)
	defer cancel()
	return h.dial(ctx, false)
}

// patientRace is a race of Run. After raceMost it is only a hope: a query that needs a new
// connection by then starts a race of its own and waits no longer than if this one was not
// there, and another network ends it.
func (h *Health) patientRace() (Conn, error) {
	select {
	case h.racing <- struct{}{}:
	case <-h.ctx.Done():
		return nil, h.ctx.Err()
	}
	select {
	case <-h.left: // the network that this race starts on
	default:
	}
	ctx, cancel := context.WithTimeout(h.ctx, raceLongest)
	defer cancel()
	type result struct {
		conn Conn
		err  error
	}
	ended := make(chan result, 1)
	go func() {
		c, err := h.dial(ctx, true)
		ended <- result{c, err}
	}()
	most := time.NewTimer(raceMost)
	defer most.Stop()
	select {
	case r := <-ended:
		<-h.racing
		return r.conn, r.err
	case <-most.C:
		<-h.racing
	}
	select {
	case r := <-ended:
		return r.conn, r.err
	case <-h.left:
		cancel()
		r := <-ended
		return r.conn, r.err
	}
}

// replace installs next, a proven connection, whatever is there; or, when next is nil,
// takes old away unless another connection is there by now. It tells the engine and
// returns the connection that is present afterwards.
func (h *Health) replace(old, next Conn, err error) Conn {
	select {
	case h.changes <- struct{}{}:
		defer func() { <-h.changes }()
	case <-h.ctx.Done():
		if next != nil {
			next.Close()
		}
		return nil
	}
	h.mu.Lock()
	if next == nil && h.cur != old || h.closed {
		cur := h.cur
		h.mu.Unlock()
		if next != nil {
			next.Close()
		}
		return cur
	}
	gone := h.cur
	h.cur = next
	switch {
	case next != nil:
		h.srtt, h.heard = clamp(next.RTT(), time.Millisecond, softMost), time.Now()
	case gone != nil && !h.moved && !errors.Is(err, errMoved):
		h.openings = append(h.openings, time.Now())
	}
	if gone != nil {
		// Answers that are under way still count.
		h.work.Go(func() {
			wait(h.ctx, hardLimit)
			gone.Close()
		})
	}
	h.mu.Unlock()
	h.change(next, err)
	if next == nil && gone != nil {
		signal(h.opened)
	}
	return next
}

// wait returns false when ctx ended first.
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// pause is a wait that another network ends. It returns false when ctx ended first.
func (h *Health) pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-h.left:
	case <-ctx.Done():
		return false
	}
	return true
}

// flapping reports whether the breaker opened 3 times within 5 minutes on this network.
func (h *Health) flapping() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(h.openings) > 0 && time.Since(h.openings[0]) > flapWindow {
		h.openings = h.openings[1:]
	}
	return len(h.openings) >= flapOpenings
}

// Run races in the background while the breaker is open, and whenever Kick says so,
// until ctx ends.
func (h *Health) Run(ctx context.Context) {
	failures, delay := 0, time.Duration(0)
	for {
		switch h.next(ctx, delay) {
		case nextStop:
			return
		case nextOpened:
			failures, delay = 0, h.delay(1, nil)
			continue
		case nextKicked:
			failures = 0
		case nextTimer:
		}
		old := h.current()
		c, err := h.patientRace()
		if err == nil && old == nil && h.flapping() {
			// Two good races 5 seconds apart, or the user would see it flicker.
			c.Close()
			if !h.pause(ctx, flapSpacing) {
				return
			}
			c, err = h.patientRace()
		}
		switch {
		case ctx.Err() != nil:
			if c != nil {
				c.Close()
			}
			return
		case err == nil:
			h.replace(old, c, nil)
			failures = 0
		case old != nil && h.probe(old) == nil:
			// There is no better way, and the old one works.
		default:
			failures++
			h.replace(old, nil, err)
			delay = h.delay(failures, err)
		}
		h.mu.Lock()
		h.moved = false
		h.mu.Unlock()
	}
}

type next uint8

const (
	nextTimer next = iota
	nextKicked
	nextOpened
	nextStop
)

// next waits for a reason to race. While a connection is there, only Kick is one.
func (h *Health) next(ctx context.Context, delay time.Duration) next {
	var timer <-chan time.Time
	if h.current() == nil && delay >= 0 {
		t := time.NewTimer(delay)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-ctx.Done():
		return nextStop
	case <-h.opened:
		return nextOpened
	case <-h.kicked:
		return nextKicked
	case <-timer:
		return nextTimer
	}
}
