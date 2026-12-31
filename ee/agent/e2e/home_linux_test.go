package e2e

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
)

// directly asks a DNS server over the network, past the system's settings.
func (w *world) directly(server, name string) (rcode int, addr string) {
	w.t.Helper()
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), dns.TypeA)
	r, _, err := (&dns.Client{Timeout: 3 * time.Second}).Exchange(q, server+":53")
	if err != nil {
		w.t.Fatal(err)
	}
	for _, rr := range r.Answer {
		if a, ok := rr.(*dns.A); ok {
			addr = a.A.String()
		}
	}
	return r.Rcode, addr
}

// policy checks which group's policy applies to the laptop: the names below the domain that
// it blocks have no address, those of the other groups have one. No cache knows the names.
func (w *world) policy(blocked string) {
	w.t.Helper()
	for _, domain := range []string{blockedForLaptops, blockedAtHome, blockedForKids} {
		name, want := strings.TrimSuffix(unique("policy"), "example.com")+domain, viaServer
		if domain == blocked {
			want = ""
		}
		if got, _ := w.ask(name, 5*time.Second); got != want {
			w.t.Errorf("%s has the address %q, want %q (the policy that blocks %s)", name, got, want, blocked)
		}
	}
}

// TestHome is the life of a laptop as in 2.1 of the specification: added with a link, at
// home, in a café, moved to another group, disabled, revoked, and at last without the agent.
func TestHome(t *testing.T) {
	w := newWorld(t)
	var n *node
	var link string
	w.step("the server", func() {
		n = w.newNode("kdr-dns1", "192.168.50.10")
		n.start()
		if s := n.setup(); s.Listener.State != "off" || s.Enrollment.Reason != "no_license" {
			w.t.Errorf("a new server: %+v", s)
		}
		n.refused(http.MethodPost, "/devices/tokens", object{}, http.StatusConflict, "conflict")
		n.prepare(w.license(5, 1, longLicense))
		link = n.link(nil)
		if n.setup().Outside.LastSeen != nil {
			w.t.Error("a device from outside before there is one")
		}
	})
	w.step("installation", func() {
		w.install()
		w.through(viaNetwork)
	})
	w.step("enrollment at home", func() {
		w.connect(link)
		d := n.device()
		if s, err := w.status(); err != nil || s.Server != n.name || s.Device != d.Name || !strings.Contains(s.Endpoint, n.addr) {
			w.t.Errorf("the agent says %+v %v", s, err)
		}
		if d.State != "active" || d.Group != "default/laptops" || d.ID != w.credential().DeviceID {
			w.t.Errorf("the server says %+v", d)
		}
		w.reported(n, "protected", "home")
	})
	w.step("its own policy at home", func() {
		// The address is a member of another group, as a plain query of the same laptop shows.
		if rcode, _ := w.directly(n.addr, blockedAtHome); rcode != dns.RcodeNameError {
			w.t.Errorf("without the agent %s has rcode %d", blockedAtHome, rcode)
		}
		if _, addr := w.directly(n.addr, blockedForLaptops); addr != viaServer {
			w.t.Errorf("without the agent %s is %q", blockedForLaptops, addr)
		}
		w.policy(blockedForLaptops)
	})
	w.step("the café", func() {
		w.names[cafe].all()
		w.move(home, cafe)
		at := time.Now()
		w.through(viaServer)
		w.t.Logf("the first name through the server %s after the change of the network", time.Since(at).Round(time.Millisecond))
		w.until(10*time.Second, ipc.StateProtected)
		w.reported(n, "protected", "away")
		w.policy(blockedForLaptops)
		if asked := w.names[cafe].all(); len(asked) == 0 || slices.ContainsFunc(asked, func(name string) bool { return name != serverName+"." }) {
			w.t.Errorf("the café was asked for %v", asked)
		}
		w.eventually(10*time.Second, "the server knows that it was reached from outside", func() bool {
			s := n.setup()
			return s.Outside.LastSeen != nil && s.Outside.Endpoint == "away"
		})
		if a := n.device().Status.Address; a != cafeIP {
			w.t.Errorf("the server saw %s", a)
		}
	})
	w.step("home again", func() {
		w.move(cafe, home)
		w.through(viaServer)
		w.until(10*time.Second, ipc.StateProtected)
		w.reported(n, "protected", "home")
	})
	w.step("one row in the query log", func() {
		name := unique("logged")
		w.ask(name, 5*time.Second)
		want := "device:" + n.device().Name
		w.eventually(30*time.Second, "the query is logged as "+want, func() bool {
			code, data := n.call(http.MethodGet, "/queries?limit=5&search="+url.QueryEscape(name), nil)
			if code != http.StatusOK {
				w.t.Fatalf("%d %s", code, data)
			}
			return strings.Contains(string(data), want) && strings.Contains(string(data), name)
		})
	})
	w.step("another group", func() {
		open := n.peers()
		cached := strings.TrimSuffix(unique("cached"), "example.com") + blockedForKids
		if got, _ := w.ask(cached, 5*time.Second); got != viaServer {
			w.t.Errorf("%s has the address %q", cached, got)
		}
		n.patch(object{"group": "default/kids"})
		w.policy(blockedForKids) // the first queries after the change
		took := w.eventually(65*time.Second, "an answer that was in a cache follows", func() bool {
			got, _ := w.ask(cached, 5*time.Second)
			return got == ""
		})
		w.t.Logf("a cached answer was used for another %s", took.Round(time.Millisecond))
		if now := n.peers(); len(open) == 0 || !slices.Equal(open, now) {
			w.t.Errorf("the connections %v became %v", open, now)
		}
		n.patch(object{"group": "default/laptops"})
		w.policy(blockedForLaptops)
	})
	w.step("disabled", func() {
		n.patch(object{"state": "disabled"})
		name := unique("disabled")
		if got, took := w.ask(name, 5*time.Second); got != viaNetwork {
			w.t.Errorf("after %s: %q", took, got)
		}
		w.private(name, viaNetwork)
		w.until(20*time.Second, ipc.StateDegraded)
		if s, _ := w.status(); s.Reason != "device_disabled" {
			w.t.Errorf("%+v", s)
		}
		n.patch(object{"state": "active"})
		took := w.until(35*time.Second, ipc.StateProtected)
		w.t.Logf("protected %s after it was enabled again", took.Round(time.Millisecond))
		w.through(viaServer)
	})
	w.step("no secret anywhere", func() {
		file := w.work + "/bundle"
		w.must("", agentProgram, "doctor", "--bundle", file)
		w.noSecrets(nil)
	})
	w.step("revoked", func() {
		n.revoke(n.device().ID)
		name := unique("revoked")
		if got, took := w.ask(name, 5*time.Second); got != viaNetwork {
			w.t.Errorf("after %s: %q", took, got)
		}
		w.private(name, viaNetwork)
		took := w.until(5*time.Minute+20*time.Second, ipc.StateRevoked)
		w.t.Logf("the agent believes it after %s", took.Round(time.Second))
		if took < 4*time.Minute {
			w.t.Error("a follower that is behind would do the same to a device")
		}
		w.through(viaNetwork)
	})
	w.step("added again", func() {
		w.connect(n.link(nil))
		w.reported(n, "protected", "home")
	})
	w.step("removal", func() {
		w.remove()
		w.eventually(10*time.Second, "the server forgets the device", func() bool { return len(n.devices()) == 0 })
	})
}

// reported waits until the server shows a report of the agent. The server takes one every 30
// seconds, and the agent waits a minute after one that it did not take.
func (w *world) reported(n *node, protection, endpoint string) {
	w.t.Helper()
	var last any
	defer func() {
		if w.t.Failed() {
			w.t.Logf("the last report: %+v", last)
		}
	}()
	w.eventually(95*time.Second, "the report "+protection+" "+endpoint, func() bool {
		s := n.device().Status
		last = s
		return s != nil && s.Protection == protection && s.Endpoint == endpoint && s.AgentVersion != ""
	})
}
