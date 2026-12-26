package engine_test

import (
	"fmt"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestSatellite: an aircraft with a round trip of 600 to 800 ms, to the server and to the
// network's own DNS. The machine enrolls there, is protected after a start, a wake and a
// change of the network without ever reading "not protected", and no query waits longer
// than for the first connection.
func TestSatellite(t *testing.T) {
	for _, trip := range []time.Duration{600 * time.Millisecond, 700 * time.Millisecond, 800 * time.Millisecond} {
		for _, mode := range []deviceproto.FailMode{deviceproto.FailOpen, deviceproto.FailClosed} {
			t.Run(fmt.Sprintf("%v %s", trip, mode), func(t *testing.T) {
				inWorld(t, func(t *testing.T, w *world) {
					w.policy(func(p *deviceproto.Policy) { p.FailMode = mode })
					w.net.Delay(serverAddr, trip/2)
					w.net.Delay(routerAddr, trip/2)
					w.start()
					w.enroll()

					names := 0
					connects := func(what string, limit time.Duration, f func()) {
						t.Helper()
						f()
						synctest.Wait()
						for end := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
							synctest.Wait()
							s := w.agent.Status()
							if s.State == ipc.StateDegraded || s.State == ipc.StateBlocked {
								t.Fatalf("after %s the agent says %q\n%s", what, s.Message, w.log.Bytes())
							}
							names++ // a new one, that no cache knows
							if s.State == ipc.StateProtected && w.who(fmt.Sprintf("ready%d.example", names)) == "server" {
								return
							}
							if time.Now().After(end) {
								t.Fatalf("%v after %s the agent is %q\n%s", limit, what, s.State, w.log.Bytes())
							}
						}
					}
					connects("a restart", 6*time.Second, w.restart)
					connects("a wake", 6*time.Second, w.machine.Wake)
					connects("another network", 6*time.Second, func() {
						w.net.Sever(serverAddr)
						w.machine.SetNetwork(network("plane"))
					})

					stop := w.programs(50 * time.Millisecond)
					time.Sleep(10 * time.Minute)
					for _, q := range stop() {
						if q.who != "server" || q.took > trip+10*time.Millisecond {
							t.Fatalf("at %v %q answered after %v\n%s", q.at, q.who, q.took, w.log.Bytes())
						}
					}

					// A connection that dies costs the queries what it costs on a fast line.
					stop = w.programs(50 * time.Millisecond)
					time.Sleep(time.Second)
					w.net.Sever(serverAddr)
					time.Sleep(30 * time.Second)
					all := stop()
					if q := longest(all); q.took > queryLimit {
						t.Fatalf("%q answered after %v", q.who, q.took)
					}
					if q := all[len(all)-1]; q.who != "server" {
						t.Fatalf("30 s after the loss %q answers", q.who)
					}
				})
			})
		}
	}
}

// TestFastAddressWinsAtOnce: patience for one address costs nothing when another one is
// fast. The slow or silent one is first in the settings.
func TestFastAddressWinsAtOnce(t *testing.T) {
	slow := netip.MustParseAddr("192.0.2.10")
	for name, spoil := range map[string]func(w *world){
		"slow":   func(w *world) { w.net.Delay(slow, 400*time.Millisecond) },
		"silent": func(w *world) { w.net.Set(slow, fake.Drop) },
	} {
		t.Run(name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				first, second := w.twoEndpoints()
				l, err := w.net.Listen(at("192.0.2.10:8443"))
				w.must(err)
				defer w.server.Serve(l)()
				w.start()
				w.enroll()
				w.server.SetEndpoints(first, second)
				time.Sleep(20 * time.Minute) // the settings are refreshed
				w.quit()
				spoil(w)
				w.net.Delay(serverAddr, 10*time.Millisecond)
				w.start()
				s := w.until(500*time.Millisecond, ipc.StateProtected)
				if s.Endpoint != second.DNS {
					t.Fatalf("endpoint = %q", s.Endpoint)
				}
			})
		})
	}
}

// TestLeaveOverASlowLine: the server hears of it, although the agent waits only 3 seconds.
func TestLeaveOverASlowLine(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.net.Delay(serverAddr, 350*time.Millisecond)
		w.start()
		w.enroll()
		_, err := w.admin(ipc.Request{Op: ipc.OpLeave})
		w.must(err)
		if n := w.server.Count("DELETE /device"); n != 1 {
			t.Fatalf("the server was told %d times", n)
		}
		w.untouched()
	})
}
