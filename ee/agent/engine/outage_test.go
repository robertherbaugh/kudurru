package engine_test

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// asked is one query of a program and what became of it.
type asked struct {
	at   time.Time
	took time.Duration
	who  string
}

// programs asks for a new name every pause, without waiting for the answer, as the
// programs of a computer do, until stop returns every query.
func (w *world) programs(pause time.Duration) (stop func() []asked) {
	var (
		mu   sync.Mutex
		all  []asked
		work sync.WaitGroup
	)
	quit := make(chan struct{})
	end := sync.OnceFunc(func() { close(quit); work.Wait() })
	w.t.Cleanup(end) // also after a test that failed
	work.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-quit:
				return
			case <-time.After(pause):
			}
			work.Go(func() {
				q := asked{at: time.Now()}
				q.who = w.who(fmt.Sprintf("n%d.example", i))
				q.took = time.Since(q.at)
				mu.Lock()
				defer mu.Unlock()
				all = append(all, q)
			})
		}
	})
	return func() []asked {
		end()
		slices.SortFunc(all, func(a, b asked) int { return a.at.Compare(b.at) })
		return all
	}
}

// longest is the query that took longest.
func longest(all []asked) asked {
	return slices.MaxFunc(all, func(a, b asked) int { return int(a.took - b.took) })
}

// queryLimit: no query of a program lasts longer (section 0 and 11.5).
const queryLimit = 4*time.Second + 50*time.Millisecond

// TestOutage: the server goes away and comes back, in every way a network can do that.
// Each loss costs the queries of its first second a short wait and later ones nothing, and
// all the time the name is answered by the network in an open group and by nobody in a
// closed one.
func TestOutage(t *testing.T) {
	for _, closed := range []bool{false, true} {
		for name, mode := range map[string]fake.Mode{"silent": fake.Drop, "refused": fake.Refuse} {
			t.Run(fmt.Sprintf("%s closed=%v", name, closed), func(t *testing.T) {
				inWorld(t, func(t *testing.T, w *world) {
					other := "network"
					if closed {
						other = "SERVFAIL"
						w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
					}
					w.net.Delay(serverAddr, 40*time.Millisecond)
					w.start()
					w.enroll()
					for range 3 {
						stop := w.programs(20 * time.Millisecond) // some are always on their way
						time.Sleep(5 * time.Second)
						lost := time.Now()
						w.net.Set(serverAddr, mode)
						time.Sleep(time.Minute)
						back := time.Now()
						w.net.Set(serverAddr, fake.Up)
						time.Sleep(40 * time.Second)
						for _, q := range stop() {
							since := q.at.Sub(lost)
							switch {
							case since < -100*time.Millisecond && (q.took > 100*time.Millisecond || q.who != "server"):
								t.Fatalf("before the loss: %+v", q)
							case q.took > 2*time.Second:
								t.Fatalf("%v after the loss a query took %v", since, q.took)
							case since > 2*time.Second && q.at.Before(back) && (q.took > time.Millisecond || q.who != other):
								t.Fatalf("%v after the loss a query took %v and was answered by %q", since, q.took, q.who)
							case q.at.Sub(back) > 36*time.Second && q.who != "server":
								t.Fatalf("%v after the return %q answered", q.at.Sub(back), q.who)
							case q.who != "server" && q.who != other:
								t.Fatalf("%v after the loss: %+v", since, q)
							}
						}
					}
				})
			})
		}
	}
}

// TestFailover: the server has two addresses, and the one in use falls silent again and
// again. Every query is answered by the server, over the other address, after a short wait.
func TestFailover(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		lan, public := w.twoEndpoints()
		home := netip.MustParseAddr("192.0.2.10")
		w.server.SetEndpoints(lan, public)
		l, err := w.net.Listen(at("192.0.2.10:8443"))
		w.must(err)
		defer w.server.Serve(l)()
		w.net.Delay(serverAddr, 30*time.Millisecond)
		w.start()
		w.enroll()
		for i := range 8 {
			stop := w.programs(10 * time.Millisecond)
			time.Sleep(2 * time.Second)
			gone, there := home, serverAddr
			if w.agent.Status().Endpoint == public.DNS {
				gone, there = there, gone
			}
			w.net.Set(there, fake.Up)
			w.net.Set(gone, fake.Drop)
			time.Sleep(time.Duration(5+7*i) * time.Second)
			for _, q := range stop() {
				if q.who != "server" || q.took > 2*time.Second {
					t.Fatalf("round %d: %q answered after %v", i+1, q.who, q.took)
				}
			}
			if s := w.agent.Status(); s.State != ipc.StateProtected {
				t.Fatalf("round %d: status = %+v", i+1, s)
			}
		}
	})
}

// TestStorm drives the agent through a long and random mix of losses, slow lines, broken
// resolvers, network changes, sleep, restarts of the server, new settings and refusals while
// programs keep asking. No query lasts longer
// than 4 seconds, a closed group never uses the network's DNS, a dead server is not
// called protection, and in the end everything works and nothing is left running.
func TestStorm(t *testing.T) {
	for seed := uint64(8); seed < 16; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				closed := seed%2 == 1
				if closed {
					w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
				}
				w.start()
				w.enroll()
				time.Sleep(10 * time.Second)
				synctest.Wait()
				before := runtime.NumGoroutine()

				random := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // G404: a test that can be repeated
				stop := w.programs(70 * time.Millisecond)
				var log []string
				down := time.Time{}
				for range 200 {
					what := random.IntN(12)
					log = append(log, fmt.Sprintf("%s: %d", time.Now().Format("04:05.000"), what))
					switch what {
					case 0, 1:
						w.net.Set(serverAddr, fake.Drop)
					case 2:
						w.net.Set(serverAddr, fake.Refuse)
					case 3, 4:
						w.net.Set(serverAddr, fake.Up)
						down = time.Time{}
					case 5:
						w.machine.SetNetwork(network(fmt.Sprintf("n%d", random.IntN(4))))
					case 6:
						w.machine.Wake()
					case 7:
						w.net.Delay(serverAddr, time.Duration(random.IntN(1200))*time.Millisecond)
					case 8:
						w.router.Break(random.IntN(3) == 0)
					case 9: // the server is restarted
						w.stop()
						w.serve()
					case 10: // new settings
						w.policy(func(p *deviceproto.Policy) { p.MaxPauseSeconds = 60 * (1 + random.IntN(60)) })
					case 11:
						state := "active"
						if random.IntN(2) == 0 {
							state = "disabled"
						}
						w.server.Update("", func(d *agenttest.Device) { d.State = state })
					}
					if what <= 2 && down.IsZero() {
						down = time.Now()
					}
					time.Sleep(time.Duration(random.IntN(4000)) * time.Millisecond)
					s := w.agent.Status()
					// 4 s for the query that notices it and 3 s until it is shown.
					if !down.IsZero() && time.Since(down) > 10*time.Second && s.State == ipc.StateProtected {
						t.Fatalf("%v after the loss the agent still says %q\n%v", time.Since(down), s.Message, log)
					}
				}
				w.server.Update("", func(d *agenttest.Device) { d.State = "active" })
				w.net.Set(serverAddr, fake.Up)
				w.net.Delay(serverAddr, 0)
				w.router.Break(false)
				w.home()
				all := stop()
				if q := longest(all); q.took > queryLimit {
					t.Errorf("a query at %s took %v and was answered by %q\n%v", q.at.Format("04:05.000"), q.took, q.who, log)
				}
				if closed && slices.ContainsFunc(all, func(q asked) bool { return q.who == "network" }) {
					t.Error("a closed group used the network's DNS")
				}
				time.Sleep(5 * time.Second) // a state is shown 3 s after the change
				w.until(time.Minute, ipc.StateProtected)
				w.expect("end.example", "server")
				time.Sleep(10 * time.Minute) // the server closes what nobody uses, too
				synctest.Wait()
				if n := runtime.NumGoroutine(); n > before+5 {
					t.Errorf("%d goroutines, and %d before", n, before)
				}
			})
		})
	}
}

// TestFlappingNetwork: the computer changes its network faster than a race ends. Nothing
// proves that the server can be reached, so after 3 seconds the agent does not go on
// saying "protected"; the queries go out by the fail mode by then (11.3).
func TestFlappingNetwork(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.net.Set(serverAddr, fake.Drop)
		stop := w.programs(100 * time.Millisecond)
		began := time.Now()
		for i := range 60 {
			w.machine.SetNetwork(network(fmt.Sprintf("n%d", i%2)))
			for range 9 {
				time.Sleep(100 * time.Millisecond)
				if s := w.agent.Status(); time.Since(began) > 5*time.Second && s.State == ipc.StateProtected {
					t.Fatalf("%v after the loss the agent says %q", time.Since(began), s.Message)
				}
			}
		}
		if q := longest(stop()); q.took > queryLimit {
			t.Errorf("a query took %v", q.took)
		}
		w.net.Set(serverAddr, fake.Up)
		w.until(time.Minute, ipc.StateProtected)
	})
}

// TestOfflineIsQuiet: a machine without its server for a day neither works all the time
// nor collects goroutines.
func TestOfflineIsQuiet(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		before := runtime.NumGoroutine()
		w.net.Set(serverAddr, fake.Drop)
		_ = w.who("a.example")
		time.Sleep(10 * time.Minute)
		n, lines := w.net.Dials(netip.AddrPortFrom(serverAddr, 8443)), len(w.router.Asked())
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		// One race every 30 seconds, one address each, and the other requests of the agent.
		if d := w.net.Dials(netip.AddrPortFrom(serverAddr, 8443)) - n; d > 24*150 {
			t.Errorf("%d connections in a day", d)
		}
		if d := len(w.router.Asked()) - lines; d > 24*600 {
			t.Errorf("%d queries of the agent itself in a day", d)
		}
		if g := runtime.NumGoroutine(); g > before+5 {
			t.Errorf("%d goroutines, and %d before", g, before)
		}
	})
}

// TestProtectedIsProven: another program takes the queries of the system from the first
// moment on. The agent waits for its own probe before it says "protected", to the user and
// to the server (11.10, rule 6).
func TestProtectedIsProven(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.machine.Hijack("SuperVPN")
		check := func() {
			t.Helper()
			for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				synctest.Wait()
				if s := w.agent.Status(); s.State == ipc.StateProtected {
					t.Fatalf("the agent says %q and no query arrives", s.Message)
				}
			}
			w.until(time.Second, ipc.StateBypassed)
			for _, d := range w.server.Devices() {
				for _, s := range d.Statuses {
					if s.Protection == deviceproto.ProtectionProtected {
						t.Fatalf("reported: %+v", s)
					}
				}
			}
		}
		w.start()
		w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
		check()
		w.restart()
		check()
		w.machine.Hijack("")
		w.until(2*time.Minute, ipc.StateProtected)
	})
}
