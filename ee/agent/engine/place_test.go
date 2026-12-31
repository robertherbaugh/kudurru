package engine_test

import (
	"fmt"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

var tokenOnce = agenttest.TokenOptions{}

// TestSignInPage: a hotel. The network's DNS stays in use, the user is told once, and
// protection returns within seconds of the sign-in.
func TestSignInPage(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		s := w.web(netip.AddrPortFrom(portalAddr, 80), page("302 Found", "", "Location: http://192.0.2.80/login"))
		w.net.Set(serverAddr, fake.Drop)
		w.machine.SetNetwork(network("hotel"))
		st := w.until(10*time.Second, ipc.StatePortal)
		if st.Reason != deviceproto.ReasonCaptivePortal || st.Alert == nil {
			t.Fatalf("status = %+v", st)
		}
		w.expect("a.example", "network")
		time.Sleep(time.Minute)
		if n := s.count(); n > 15 {
			t.Fatalf("%d checks in a minute", n)
		}
		s.set(page("200 OK", checkAnswers))
		w.net.Set(serverAddr, fake.Up)
		w.until(10*time.Second, ipc.StateProtected)
		w.expect("b.example", "server")
	})
}

// TestSignInPageOfClosedGroup: the network's DNS only for portalBypass, only 3 times per
// network and day, and every window is a gap.
func TestSignInPageOfClosedGroup(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		w.start()
		w.enroll()
		w.web(netip.AddrPortFrom(portalAddr, 80), page("200 OK", "<html>please sign in</html>"))
		w.net.Set(serverAddr, fake.Drop)
		w.machine.SetNetwork(network("hotel"))
		open := time.Duration(0)
		for i := range 3 {
			s := w.until(10*time.Second, ipc.StatePortal)
			if left := time.Until(s.Until); left > 5*time.Minute || left < 4*time.Minute {
				t.Fatalf("window %d is open for %v", i+1, left)
			}
			w.expect("a.example", "network")
			began := time.Now()
			w.until(6*time.Minute, ipc.StateBlocked)
			open += time.Since(began)
			w.expect("b.example", "SERVFAIL")
			_, err := w.user(ipc.Request{Op: ipc.OpPortal})
			if i < 2 {
				w.must(err)
			} else if codeOf(err) != ipc.CodeForbidden {
				t.Fatalf("a fourth window: %v", err)
			}
		}
		if open > 16*time.Minute {
			t.Fatalf("the group was open for %v", open)
		}
		// Leaving and coming back, or a restart, gives no new windows.
		w.machine.SetNetwork(network("cafe"))
		time.Sleep(10 * time.Second)
		w.machine.SetNetwork(network("hotel"))
		time.Sleep(10 * time.Second)
		w.expect("c.example", "SERVFAIL")
		w.restart()
		time.Sleep(10 * time.Second)
		w.expect("d.example", "SERVFAIL")

		w.net.Set(serverAddr, fake.Up)
		w.until(time.Minute, ipc.StateProtected)
		w.eventually(time.Minute, "a gap", func() bool { _, gaps := w.tampered(); return hasGap(gaps, deviceproto.ReasonCaptivePortal) })
	})
}

// TestNoPageNoPortal: the check is genuine, so the server is simply away. A wrong clock
// is noticed by its date.
func TestNoPageNoPortal(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.web(netip.AddrPortFrom(portalAddr, 80), page("200 OK", checkAnswers, "Date: "+time.Now().Add(72*time.Hour).UTC().Format(http.TimeFormat)))
		w.net.Set(serverAddr, fake.Drop)
		w.machine.SetNetwork(network("cafe"))
		w.until(10*time.Second, ipc.StateDegraded)
		time.Sleep(5 * time.Second)
		r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
		w.must(err)
		if !hasFinding(r.Findings, platform.FindingClock) || !hasFinding(r.Findings, platform.FindingEndpoint) {
			t.Fatalf("findings = %+v", r.Findings)
		}
	})
}

// TestCachedCheckPage: the check of macOS comes from Apple's cache with a Date days old
// and an Age that makes up for it. The clock is right.
func TestCachedCheckPage(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		const age = 6 * 24 * time.Hour
		w.web(netip.AddrPortFrom(portalAddr, 80), page("200 OK", checkAnswers,
			"Date: "+time.Now().Add(-age).UTC().Format(http.TimeFormat), fmt.Sprintf("Age: %d", int(age.Seconds()))))
		w.net.Set(serverAddr, fake.Drop)
		w.machine.SetNetwork(network("cafe"))
		w.until(10*time.Second, ipc.StateDegraded)
		time.Sleep(5 * time.Second)
		r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
		w.must(err)
		if hasFinding(r.Findings, platform.FindingClock) || !hasFinding(r.Findings, platform.FindingEndpoint) {
			t.Fatalf("findings = %+v", r.Findings)
		}
	})
}

// office starts a host that proves a trusted network, and returns its pin.
func (w *world) office(addr string) (*agenttest.Server, func()) {
	host := agenttest.New("https://" + addr + "/dns-query")
	l, err := w.net.Listen(at(addr))
	w.must(err)
	return host, host.Serve(l)
}

// TestTrustedNetwork: the host inside presents the key. No request is sent to it, the
// proof ends with the network, and another key proves nothing.
func TestTrustedNetwork(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		host, stop := w.office("192.0.2.50:443")
		defer stop()
		w.must(w.router.Set("proof.office.example. 60 IN A 192.0.2.50"))
		another := w.server.Pins()[0]
		w.policy(func(p *deviceproto.Policy) {
			p.TrustedNetworks = []deviceproto.TrustedNetwork{
				{Name: "other", URL: "https://proof.office.example/", SPKI: another},
				{Name: "office", URL: "https://proof.office.example/", SPKI: host.Pins()[0]},
			}
		})
		w.start()
		w.request(w.server.Link(w.server.Token(tokenOnce)))
		s := w.until(10*time.Second, ipc.StateTrusted)
		if s.Message != "This network (office) protects you." {
			t.Fatalf("message = %q", s.Message)
		}
		w.expect("a.example", "network")
		if n := len(host.Requests()); n != 0 {
			t.Fatalf("%d requests to the host", n)
		}
		w.eventually(time.Minute, "a report", func() bool {
			r, _ := w.lastStatus()
			return r.Protection == deviceproto.ProtectionTrustedNetwork
		})

		// The proof is gone at another place, where the name has another address or none.
		w.net.Set(netip.MustParseAddr("192.0.2.50"), fake.Refuse)
		w.machine.SetNetwork(network("cafe"))
		w.until(10*time.Second, ipc.StateProtected)
		w.expect("b.example", "server")

		// The host stops while the machine stays: that shows within 15 minutes.
		w.net.Set(netip.MustParseAddr("192.0.2.50"), fake.Up)
		w.home()
		w.until(10*time.Second, ipc.StateTrusted)
		w.net.Set(netip.MustParseAddr("192.0.2.50"), fake.Refuse)
		w.until(16*time.Minute, ipc.StateProtected)
	})
}

// TestTrustedOverVPN: the VPN resolves and reaches the host of the office. That proves
// nothing about the hotel, which the machine is really in.
func TestTrustedOverVPN(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		host, stop := w.office("10.8.0.50:443")
		defer stop()
		vpn, err := w.net.ServeDNS(at("10.8.0.1:53"), "proof.office.example. 60 IN A 10.8.0.50")
		w.must(err)
		defer func() { w.must(vpn.Close()) }()
		w.policy(func(p *deviceproto.Policy) {
			p.TrustedNetworks = []deviceproto.TrustedNetwork{{Name: "office", URL: "https://proof.office.example/", SPKI: host.Pins()[0]}}
		})
		n := network("hotel")
		n.Links = append(n.Links, platform.Link{Index: 9, Name: "tun0", Kind: platform.LinkVPN, Resolvers: []netip.AddrPort{at("10.8.0.1:53")}, Suffixes: []string{"office.example"}})
		w.machine.SetNetwork(n)
		w.start()
		w.enroll()
		time.Sleep(20 * time.Minute)
		w.until(time.Second, ipc.StateProtected)
	})
}
