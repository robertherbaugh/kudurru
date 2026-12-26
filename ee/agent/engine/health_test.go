package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/stub"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// line is a server that a test makes fast, slow or silent.
type line struct {
	mu     sync.Mutex
	answer time.Duration // how long an answer takes; negative: never
	probe  time.Duration
	refuse error
	dead   bool            // no race succeeds
	hang   bool            // and none fails before its time is over
	ended  []time.Duration // how long the patient races took
	races  []time.Time
	probes int
	asked  int
}

func (l *line) set(f func(*line)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(l)
}

func (l *line) get() (line2 struct {
	races         []time.Time
	probes, asked int
}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line2.races, line2.probes, line2.asked = append([]time.Time(nil), l.races...), l.probes, l.asked
	return line2
}

// patience is how long the patient races took.
func (l *line) patience() []time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]time.Duration(nil), l.ended...)
}

func (l *line) dial(ctx context.Context, patient bool) (Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	at := time.Now()
	l.races = append(l.races, at)
	if l.hang {
		l.mu.Unlock()
		<-ctx.Done()
		l.mu.Lock()
		if patient {
			l.ended = append(l.ended, time.Since(at))
		}
		return nil, ctx.Err()
	}
	if l.dead {
		return nil, errors.New("nobody there")
	}
	return &lineConn{l: l, closed: make(chan struct{})}, nil
}

type lineConn struct {
	l      *line
	once   sync.Once
	closed chan struct{}
	silent atomic.Bool // nothing comes over this one any more
}

func (c *lineConn) wait(ctx context.Context, d time.Duration) error {
	select {
	case <-c.closed:
		return errGone
	default:
	}
	if c.silent.Load() {
		d = -1
	}
	if d == 0 {
		return ctx.Err()
	}
	t := time.NewTimer(max(d, 0))
	defer t.Stop()
	done := t.C
	if d < 0 {
		done = nil
	}
	select {
	case <-done:
		return nil
	case <-c.closed:
		return errGone
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *lineConn) Exchange(ctx context.Context, _ []byte) (Reply, error) {
	c.l.mu.Lock()
	d, refuse := c.l.answer, c.l.refuse
	c.l.asked++
	c.l.mu.Unlock()
	if refuse != nil {
		return Reply{}, refuse
	}
	return Reply{Msg: new(dns.Msg)}, c.wait(ctx, d)
}

func (c *lineConn) Probe(ctx context.Context) error {
	c.l.mu.Lock()
	d := c.l.probe
	c.l.probes++
	c.l.mu.Unlock()
	return c.wait(ctx, d)
}
func (c *lineConn) RTT() time.Duration { return 20 * time.Millisecond }
func (c *lineConn) Close()             { c.once.Do(func() { close(c.closed) }) }

// inHealth runs f with a breaker that is connected.
func inHealth(t *testing.T, f func(t *testing.T, h *Health, l *line, changes *[]error)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		l := new(line)
		var changes []error
		h := NewHealth(l.dial, func(c Conn, err error) {
			if c != nil {
				err = nil
			}
			changes = append(changes, err)
		}, func(failures int, _ error) time.Duration { return min(time.Second<<(failures-1), retryMax) })
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); h.Run(ctx) }()
		defer func() {
			cancel()
			<-done
			h.Close()
		}()
		h.Kick()
		synctest.Wait()
		if h.current() == nil {
			t.Fatal("not connected")
		}
		f(t, h, l, &changes)
	})
}

func do(h *Health) (time.Duration, error) {
	at := time.Now()
	_, err := h.Do(context.Background(), nil)
	return time.Since(at), err
}

// TestLossIsShort: the server falls silent. The queries that wait share one check and one
// race, all of them learn it after well under a second, and later ones do not wait at all.
func TestLossIsShort(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		l.set(func(l *line) { l.answer, l.probe, l.dead = -1, -1, true })
		before := l.get()
		var all sync.WaitGroup
		for range 50 {
			all.Go(func() {
				took, err := do(h)
				if !errors.Is(err, stub.ErrDown) {
					t.Errorf("err = %v", err)
				}
				if took > 500*time.Millisecond {
					t.Errorf("a query waited %v", took)
				}
			})
		}
		all.Wait()
		after := l.get()
		if n := after.probes - before.probes; n != 1 {
			t.Errorf("%d probes", n)
		}
		if n := len(after.races) - len(before.races); n != 1 {
			t.Errorf("%d races", n)
		}
		if took, err := do(h); took != 0 || !errors.Is(err, stub.ErrDown) {
			t.Errorf("a query behind the open breaker took %v, %v", took, err)
		}
	})
}

// TestPatientRaceHoldsNobodyUp: a race in the background may take 8 seconds, for a satellite
// link. A query whose connection falls silent at any moment of it waits exactly as long as
// it did when no race took longer than 3 seconds: for the silence, the probe, what is left
// of those 3 seconds, and one race of its own.
func TestPatientRaceHoldsNobodyUp(t *testing.T) {
	for into := time.Duration(0); into < 9*time.Second; into += 250 * time.Millisecond {
		t.Run(into.String(), func(t *testing.T) {
			inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
				l.set(func(l *line) { l.hang = true })
				h.Kick() // better endpoints, perhaps
				time.Sleep(into)
				l.set(func(l *line) { l.answer, l.probe = -1, -1 })
				took, err := do(h)
				if !errors.Is(err, stub.ErrDown) && !errors.Is(err, errTimeout) {
					t.Errorf("err = %v", err)
				}
				silence := softLeast + probeLeast
				want := min(hardLimit, silence+max(0, raceMost-into-silence)+raceLeast)
				if took > want {
					t.Errorf("%v into the race a query waited %v, want at most %v", into, took, want)
				}
			})
		})
	}
}

// TestPatientRaceEnds: the race goes on for 8 seconds, and another network ends it, so that
// the next one starts there after 3 seconds at the latest.
func TestPatientRaceEnds(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		l.set(func(l *line) { l.hang, l.probe, l.races = true, -1, nil })
		h.Moved()
		time.Sleep(20 * time.Second)
		if e := l.patience(); len(e) < 2 || e[0] != raceLongest || e[1] != raceLongest {
			t.Fatalf("the races took %v", e)
		}
		for _, into := range []time.Duration{time.Second, 5 * time.Second} {
			h.Kick()
			for n := len(l.get().races); len(l.get().races) == n; {
				time.Sleep(time.Millisecond)
				synctest.Wait()
			}
			time.Sleep(into)
			n, at := len(l.get().races), time.Now()
			h.Moved()
			for len(l.get().races) == n {
				time.Sleep(time.Millisecond)
				synctest.Wait()
			}
			if waited, most := time.Since(at), max(0, raceMost-into)+2*time.Millisecond; waited > most {
				t.Errorf("%v into a race the next one began %v after the change of the network", into, waited)
			}
		}
	})
}

// TestReplacedConnection: only the connection is dead. One race replaces it, and the
// query is answered.
func TestReplacedConnection(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		old := h.current().(*lineConn)
		old.Close()
		l.set(func(l *line) { l.answer = 10 * time.Millisecond })
		took, err := do(h)
		if err != nil || took > 500*time.Millisecond {
			t.Fatalf("took %v, %v", took, err)
		}
		if h.current() == Conn(old) || h.current() == nil {
			t.Fatal("the dead connection is still in use")
		}
	})
}

// TestSlowIsNotDead: an answer that takes 2 seconds comes, over the same connection.
func TestSlowIsNotDead(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		c := h.current()
		l.set(func(l *line) { l.answer, l.probe = 2*time.Second, 5*time.Millisecond })
		took, err := do(h)
		if err != nil || took != 2*time.Second {
			t.Fatalf("took %v, %v", took, err)
		}
		if h.current() != c {
			t.Fatal("a slow connection was replaced")
		}
	})
}

// TestLateSilence: a query is on its way, others are answered after it, and then the
// connection falls silent. The first one moves to the new connection as the later ones do
// and does not wait for the hard limit, also when a check has already called the old
// connection slow.
func TestLateSilence(t *testing.T) {
	for _, checked := range []bool{false, true} {
		t.Run(fmt.Sprintf("checked=%v", checked), func(t *testing.T) {
			inHealth(t, func(t *testing.T, h *Health, _ *line, _ *[]error) {
				old := h.current().(*lineConn)
				old.silent.Store(true) // the answer never comes
				var first time.Duration
				var err error
				var done sync.WaitGroup
				done.Go(func() { first, err = do(h) })
				time.Sleep(softLeast / 2)
				old.silent.Store(false)
				if checked {
					time.Sleep(softLeast)
				} else if _, err := do(h); err != nil {
					t.Fatal(err)
				}
				old.silent.Store(true)
				time.Sleep(softLeast)
				if _, err := do(h); err != nil {
					t.Fatal(err)
				}
				done.Wait()
				if err != nil || first > 2*time.Second {
					t.Errorf("the first query took %v, %v", first, err)
				}
				if h.current() == Conn(old) {
					t.Error("the silent connection is still in use")
				}
			})
		})
	}
}

// TestHardLimit: no query lasts longer than 4 seconds.
func TestHardLimit(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		l.set(func(l *line) { l.answer, l.probe = time.Hour, 5*time.Millisecond })
		if took, err := do(h); took != hardLimit || !errors.Is(err, errTimeout) {
			t.Fatalf("took %v, %v", took, err)
		}
	})
}

// TestRefusalOpens: a server that refuses the device is not asked again and again.
func TestRefusalOpens(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, changes *[]error) {
		l.set(func(l *line) { l.refuse, l.dead = &Denied{deviceproto.RefusalDisabled}, true })
		before := l.get()
		if _, err := do(h); !errors.Is(err, stub.ErrDown) {
			t.Fatalf("err = %v", err)
		}
		if after := l.get(); after.probes != before.probes || after.asked != before.asked+1 {
			t.Fatalf("%d probes and %d queries more", after.probes-before.probes, after.asked-before.asked)
		}
		if last := (*changes)[len(*changes)-1]; last == nil {
			t.Fatal("the engine does not know the reason")
		}
	})
}

// TestRetries: 1, 2, 4 … 30 s in the background, and at once when somebody asks.
func TestRetries(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		l.set(func(l *line) { l.answer, l.probe, l.dead, l.races = -1, -1, true, nil })
		_, _ = do(h)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		races := l.get().races
		var got []time.Duration
		for i := range races[1:] {
			got = append(got, races[i+1].Sub(races[i]))
		}
		want := []time.Duration{1, 1, 2, 4, 8, 16, 30, 30, 30, 30}
		for i, w := range want {
			if i >= len(got) || got[i] != w*time.Second {
				t.Fatalf("the races are %v apart, want %v seconds", got, want)
			}
		}
		l.set(func(l *line) { l.answer, l.probe, l.dead = 0, 0, false })
		at := time.Now()
		h.Kick()
		synctest.Wait()
		if h.current() == nil || time.Since(at) != 0 {
			t.Fatal("a request of the user does not connect at once")
		}
	})
}

// TestFlapping: after 3 openings within 5 minutes one good race is not enough.
func TestFlapping(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		lose := func() time.Duration {
			l.set(func(l *line) { l.answer, l.probe, l.dead = -1, -1, true })
			_, _ = do(h)
			l.set(func(l *line) { l.answer, l.probe, l.dead = 0, 0, false })
			at := time.Now()
			for h.current() == nil {
				time.Sleep(10 * time.Millisecond)
				synctest.Wait()
			}
			return time.Since(at)
		}
		for i, want := range []time.Duration{time.Second, time.Second, time.Second + flapSpacing} {
			if got := lose(); got < want || got > want+50*time.Millisecond {
				t.Fatalf("loss %d: usable again after %v, want %v", i+1, got, want)
			}
		}
		time.Sleep(flapWindow)
		if got := lose(); got > time.Second+50*time.Millisecond {
			t.Fatalf("after a quiet time: usable again after %v", got)
		}
	})
}

// TestFlappingEndsWithTheNetwork: a bad network does not make the next one wait, also when
// it comes between the two races.
func TestFlappingEndsWithTheNetwork(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, _ *[]error) {
		lose := func() {
			l.set(func(l *line) { l.answer, l.probe, l.dead = -1, -1, true })
			_, _ = do(h)
			l.set(func(l *line) { l.answer, l.probe, l.dead = 0, 0, false })
		}
		for range flapOpenings {
			for h.current() == nil {
				time.Sleep(10 * time.Millisecond)
				synctest.Wait()
			}
			lose()
		}
		time.Sleep(time.Second + flapSpacing/2)
		synctest.Wait()
		if h.current() != nil {
			t.Fatal("one good race was enough on a bad network")
		}
		h.Moved()
		synctest.Wait()
		if h.current() == nil {
			t.Fatal("the next network waits for a second race")
		}
		lose()
		at := time.Now()
		for h.current() == nil {
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
		}
		if got := time.Since(at); got > time.Second+50*time.Millisecond {
			t.Fatalf("usable again after %v: the openings of the network before still count", got)
		}
	})
}

// TestMoved: another network. The old connection has one round trip to answer; if it
// does not, nobody waits for it, and it does not count as an opening.
func TestMoved(t *testing.T) {
	inHealth(t, func(t *testing.T, h *Health, l *line, changes *[]error) {
		h.Moved()
		synctest.Wait()
		if h.current() == nil {
			t.Fatal("a connection that works was given up")
		}
		l.set(func(l *line) { l.probe, l.dead = -1, true })
		*changes = nil
		h.Moved()
		time.Sleep(probeLeast)
		synctest.Wait()
		if h.current() != nil {
			t.Fatal("the old connection is still in use")
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if len(h.openings) != 0 || len(*changes) == 0 {
			t.Fatalf("%d openings, changes = %v", len(h.openings), *changes)
		}
	})
}
