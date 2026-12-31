package e2e

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// The limits of gate DG5, each with the time that the test itself needs.
const (
	firstQuery = 4*time.Second + 200*time.Millisecond // 11.5: no query lasts longer
	laterQuery = 1500*time.Millisecond + 100*time.Millisecond
	backAlone  = 30*time.Second + 5*time.Second // the next try, and its race
	backOnMove = 5 * time.Second
)

// answers asks for new names one after the other and checks who answers and how fast.
func (w *world) answers(what, want string, number int) {
	w.t.Helper()
	slowest := time.Duration(0)
	for i := range number {
		name, limit := unique("outage"), laterQuery
		if i == 0 {
			limit = firstQuery
		}
		got, took := w.ask(name, 10*time.Second)
		if got != want {
			w.t.Errorf("%s, query %d: %q after %s, want %q", what, i+1, got, took, want)
		}
		if took > limit {
			w.t.Errorf("%s, query %d took %s", what, i+1, took.Round(time.Millisecond))
		}
		if i == 0 {
			w.t.Logf("%s: the first name after %s", what, took.Round(time.Millisecond))
		} else {
			slowest = max(slowest, took)
		}
		w.private(name, want)
	}
	if number > 1 {
		w.t.Logf("%s: the slowest later one after %s", what, slowest.Round(time.Millisecond))
	}
}

// back waits until the owner's server answers new names again.
func (w *world) back(limit time.Duration) time.Duration {
	w.t.Helper()
	return w.eventually(limit, "protection is back", func() bool {
		got, _ := w.ask(unique("back"), 5*time.Second)
		return got == viaServer
	})
}

// TestOutage takes the server away in every way, for an open and for a closed group.
func TestOutage(t *testing.T) {
	w := newWorld(t)
	var n *node
	w.step("enrollment", func() {
		n = w.household()
		w.install()
		w.connect(n.link(nil))
	})
	for _, mode := range []string{"open", "closed"} {
		without := viaNetwork
		if mode == "closed" {
			without = ""
		}
		w.step(mode+" group", func() {
			n.edit("laptops", object{"failMode": mode})
			w.told("the agent has the settings", func() bool { return exists(agentState+"/sticky") == (mode == "closed") })
			w.reported(n, "protected", "home")
		})
		for _, kind := range []string{silent, reject, noHost} {
			w.step(mode+": "+kind, func() {
				n.fault(kind)
				w.answers(kind, without, 6)
				n.heal()
				w.t.Logf("back after %s", w.back(backAlone).Round(time.Millisecond))
			})
		}
		w.step(mode+": "+forgot, func() {
			n.fault(forgot)
			w.answers(forgot, viaServer, 4)
			n.heal()
		})
		w.step(mode+": the server is stopped and started", func() {
			n.stop()
			w.answers("stopped", without, 6)
			if mode == "open" {
				w.until(20*time.Second, ipc.StateDegraded)
			} else {
				w.until(20*time.Second, ipc.StateBlocked)
			}
			n.start()
			w.t.Logf("back after %s", w.back(backAlone).Round(time.Millisecond))
		})
		w.step(mode+": the server has no power", func() {
			n.kill()
			w.answers("killed", without, 4)
			n.start()
			w.t.Logf("back after %s", w.back(backAlone).Round(time.Millisecond))
		})
		w.step(mode+": back with the next network", func() {
			n.fault(silent)
			w.answers("gone for longer", without, 1)
			time.Sleep(20 * time.Second) // the pauses between the tries are long now
			n.heal()
			w.move(home, cafe)
			w.t.Logf("back %s after the network changed", w.back(backOnMove).Round(time.Millisecond))
			w.move(cafe, home)
			w.back(backOnMove)
		})
		w.step(mode+": the agent restarts without the server", func() {
			n.fault(silent)
			w.restart()
			w.eventually(15*time.Second, "the agent decides", func() bool {
				s, err := w.status()
				return err == nil && (s.State == ipc.StateDegraded || s.State == ipc.StateBlocked)
			})
			w.answers("after a restart", without, 3)
			n.heal()
			w.t.Logf("back after %s", w.back(backAlone).Round(time.Millisecond))
		})
	}
	w.step("closed: a network that wants a sign-in", func() {
		stop := w.signInPage()
		defer stop()
		n.fault(silent)
		w.move(home, cafe)
		w.until(20*time.Second, ipc.StatePortal)
		name := unique("sign-in")
		if got, _ := w.ask(name, 5*time.Second); got != viaNetwork {
			w.t.Errorf("the sign-in page has the address %q", got)
		}
		n.heal()
		w.t.Logf("back after %s", w.back(backAlone).Round(time.Millisecond))
	})
	w.step("the gaps", func() {
		w.eventually(95*time.Second, "the server knows of the times without protection", func() bool {
			s := n.device().Status
			if s == nil || s.Protection != "protected" {
				return false
			}
			reasons := map[string]int{}
			for _, g := range s.Gaps {
				reasons[g.Reason]++
				if g.To.Before(g.From) {
					w.t.Errorf("a gap from %s to %s", g.From, g.To)
				}
			}
			return reasons["server_unreachable"] > 0 && reasons["captive_portal"] > 0
		})
	})
	w.step("removal", func() {
		w.move(cafe, home)
		w.back(backOnMove)
		w.remove()
	})
}

// signInPage answers every web address of the networks, as a hotel does.
func (w *world) signInPage() (stop func()) {
	w.t.Helper()
	w.in(router, "ip addr add "+viaNetwork+"/32 dev lo")
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(out, "<html>Welcome to the hotel. Please sign in.</html>")
	})}
	w.check(there(router, func() error {
		l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", viaNetwork+":80")
		if err == nil {
			go func() { _ = server.Serve(l) }()
		}
		return err
	}))
	return func() {
		_ = server.Close()
		w.in(router, "ip addr del "+viaNetwork+"/32 dev lo")
	}
}
