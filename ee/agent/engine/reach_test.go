package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestNeverProtectedWithoutTheWord: a server that answers the health name without
// "device" did not look at the credential, so it is not used (5.7).
func TestNeverProtectedWithoutTheWord(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.server.SetMode(agenttest.Off)
		// The connection still works, so the next refresh of the settings notices it.
		s := w.wait(16*time.Minute, "the reason", func(s ipc.Status) bool { return s.Reason == deviceproto.ReasonCredentialIgnored })
		if s.State != ipc.StateDegraded {
			t.Fatalf("status = %+v", s)
		}
		for range 100 {
			time.Sleep(time.Minute)
			if s := w.agent.Status(); s.State == ipc.StateProtected {
				t.Fatal("protected by a server that does not know the device")
			}
		}
		w.expect("a.example", "network")
	})
}

// TestReasons: each way to fail has its word.
func TestReasons(t *testing.T) {
	refuse := func(state string) func(w *world) {
		return func(w *world) { w.server.Update("", func(d *agenttest.Device) { d.State = state }) }
	}
	for _, c := range []struct {
		name  string
		spoil func(w *world)
		want  deviceproto.Reason
		state ipc.State
	}{
		{"away", func(w *world) { w.net.Set(serverAddr, fake.Drop) }, deviceproto.ReasonServerUnreachable, ipc.StateDegraded},
		{"refused", func(w *world) { w.net.Set(serverAddr, fake.Refuse) }, deviceproto.ReasonServerUnreachable, ipc.StateDegraded},
		{"disabled", refuse("disabled"), deviceproto.ReasonDeviceDisabled, ipc.StateDegraded},
		{"pending", refuse("pending"), "", ipc.StatePending},
		{"unknown", func(w *world) { w.server.Revoke(w.server.Devices()[0].ID) }, deviceproto.ReasonDeviceUnknown, ipc.StateDegraded},
		{"draining", func(w *world) { w.server.SetDraining(true); w.stop(); w.serve() }, deviceproto.ReasonServerDraining, ipc.StateDegraded},
		{"another key", func(w *world) { w.server.RotateKey(false); w.stop(); w.serve() }, deviceproto.ReasonPinMismatch, ipc.StateDegraded},
		{"no network", func(w *world) { w.machine.SetNetwork(platform.Network{}) }, deviceproto.ReasonNoNetwork, ipc.StateBlocked},
		{"no DNS", func(w *world) {
			n := network("bare")
			n.Links[0].Resolvers = nil
			w.net.Set(serverAddr, fake.Drop)
			w.machine.SetNetwork(n)
		}, deviceproto.ReasonNoNetworkDNS, ipc.StateBlocked},
	} {
		t.Run(c.name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.start()
				w.enroll()
				c.spoil(w)
				_ = w.who("a.example")
				s := w.until(15*time.Second, c.state)
				if s.Reason != c.want {
					t.Fatalf("reason = %q, want %q\n%s", s.Reason, c.want, w.log.Bytes())
				}
			})
		})
	}
}

// TestKeyRotation: the encryption key of the server changes with an overlap. The agent
// takes the new pins from the settings and stays connected; without the overlap nothing
// is accepted, and there is no way around it.
func TestKeyRotation(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.enroll()
		w.server.RotateKey(true)
		w.stop()
		w.serve()
		w.expect("a.example", "server")
		time.Sleep(20 * time.Minute) // the settings are refreshed
		w.server.RotateKey(true)
		w.stop()
		w.serve()
		w.expect("b.example", "server")
		w.until(10*time.Second, ipc.StateProtected)
	})
}

// TestWrongInstance: another kudurru with the same key answers. Its settings are never
// used, and an enrollment there ends nowhere.
func TestWrongInstance(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		link := w.server.Link(w.server.Token(agenttest.TokenOptions{}))
		w.server.SetInstance("another-server-0001")
		w.start()
		w.request(link)
		s := w.wait(time.Minute, "an explanation", func(s ipc.Status) bool { return strings.Contains(s.EnrollError, "Another server") })
		if !s.Enrolling || w.server.Count("POST /enroll") != 0 {
			t.Fatalf("status = %+v", s)
		}
		w.server.SetInstance(agenttest.Instance)
		w.until(2*time.Minute, ipc.StateProtected)

		w.server.SetInstance("another-server-0001")
		w.policy(func(p *deviceproto.Policy) { p.MaxPauseSeconds = 60 })
		time.Sleep(time.Hour)
		if s := w.agent.Status(); s.PauseMaxMinutes != 60 {
			t.Fatal("the settings of another instance are in use")
		}
	})
}

// TestUnknownFields: every reply of the agent API with a field that this format does not
// have is refused, and the last good settings stay (5.4, 5.9.3).
func TestUnknownFields(t *testing.T) {
	add := func(b []byte) []byte { return append([]byte(`{"command":"reboot",`), b[1:]...) }
	t.Run("config", func(t *testing.T) {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			w.enroll()
			w.server.SetIntercept(agenttest.Mutate("GET /config", add))
			w.policy(func(p *deviceproto.Policy) { p.MaxPauseSeconds = 60 })
			s := w.wait(16*time.Minute, "a word about it", func(s ipc.Status) bool { return s.Reason == deviceproto.ReasonConfigUnsupported })
			if s.State != ipc.StateProtected || s.PauseMaxMinutes != 60 {
				t.Fatalf("status = %+v", s)
			}
			w.server.SetIntercept(nil)
			s = w.wait(31*time.Minute, "the settings", func(s ipc.Status) bool { return s.Reason == "" })
			if s.PauseMaxMinutes != 1 {
				t.Fatalf("status = %+v", s)
			}
		})
	})
	t.Run("enroll", func(t *testing.T) {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			w.server.SetIntercept(agenttest.Mutate("POST /enroll", add))
			w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
			time.Sleep(10 * time.Minute)
			if s := w.agent.Status(); s.State != ipc.StateUnenrolled || !s.Enrolling {
				t.Fatalf("status = %+v", s)
			}
			w.server.SetIntercept(nil)
			w.until(2*time.Minute, ipc.StateProtected)
		})
	})
	t.Run("rotate", func(t *testing.T) {
		inWorld(t, func(_ *testing.T, w *world) {
			w.start()
			w.enroll()
			w.server.SetIntercept(agenttest.Mutate("POST /rotate", add))
			w.server.Update("", func(d *agenttest.Device) { d.Rotate = true })
			w.eventually(20*time.Minute, "a rotation", func() bool { return w.server.Count("POST /rotate") > 0 })
			// The server has changed the credential. The old one works for another day, and
			// then the agent finds out that the new one is in force.
			time.Sleep(72 * time.Hour)
			w.until(time.Minute, ipc.StateProtected)
			w.server.SetIntercept(nil)
			w.expect("a.example", "server")
		})
	})
	// GET /hello is where both sides find a common format, so it may hold more.
	t.Run("hello", func(t *testing.T) {
		inWorld(t, func(_ *testing.T, w *world) {
			w.start()
			w.server.SetIntercept(agenttest.Mutate("GET /hello", add))
			w.enroll()
		})
	})
}

// TestFormats: an agent that is too old, and a server that is.
func TestFormats(t *testing.T) {
	for _, c := range []struct {
		low, high int
		text      string
	}{{2, 3, "Update the agent"}, {0, 0, "Update the server"}} {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			link := w.server.Link(w.server.Token(agenttest.TokenOptions{}))
			if c.high == 0 {
				w.server.SetIntercept(agenttest.Mutate("GET /hello", func(b []byte) []byte {
					return bytes.Replace(b, []byte(`"protocolMin":1,"protocol":1`), []byte(`"protocolMin":0,"protocol":0`), 1)
				}))
			} else {
				w.server.SetFormats(c.low, c.high)
			}
			w.request(link)
			if c.high == 0 {
				time.Sleep(time.Minute) // hello of format 0 is not valid at all
				if s := w.agent.Status(); s.State != ipc.StateUnenrolled {
					t.Fatalf("status = %+v", s)
				}
				return
			}
			w.wait(time.Minute, "an explanation", func(s ipc.Status) bool { return strings.Contains(s.EnrollError, c.text) && s.Enrolling })
		})
	}
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.server.SetFormats(2, 3)
		s := w.wait(16*time.Minute, "a word about it", func(s ipc.Status) bool { return s.Reason == deviceproto.ReasonConfigUnsupported })
		if s.State != ipc.StateProtected || !strings.Contains(s.Message, "update the agent") {
			t.Fatalf("status = %+v", s)
		}
		w.expect("a.example", "server")
	})
}

// TestPublicAddressChanged: the home connection has a new public address. The fresh
// answer of the network's DNS wins against 8 remembered ones that are silent (11.5).
func TestPublicAddressChanged(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.quit()
		st := store.New(w.dir)
		mem, _, err := st.State()
		w.must(err)
		for i := range 8 {
			old := netip.MustParseAddr(fmt.Sprintf("203.0.113.%d", 100+i))
			w.net.Set(old, fake.Drop)
			mem.Good("dns.home.example", old, time.Now())
		}
		w.must(st.SetState(mem))
		w.start()
		began := time.Now()
		w.until(10*time.Second, ipc.StateProtected)
		if took := time.Since(began); took > time.Second {
			t.Fatalf("connected after %v", took)
		}
	})
}

// TestRememberedAddress: the network's DNS is broken; an address that worked before helps.
func TestRememberedAddress(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.enroll()
		w.router.Break(true)
		w.restart()
		w.until(10*time.Second, ipc.StateProtected)
		w.expect("a.example", "server")
	})
}

// TestForgedAddress: the network answers the name of the server with an address of its
// own. The machine there fails the trust check, is forgotten, and gets no credential.
func TestForgedAddress(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		thief := agenttest.New(serverURL)
		l, err := w.net.Listen(at("192.0.2.66:8443"))
		w.must(err)
		defer thief.Serve(l)()
		w.must(w.router.Set("dns.home.example. 60 IN A 192.0.2.66"))
		w.net.Set(serverAddr, fake.Drop)
		w.machine.SetNetwork(network("hotel"))
		s := w.until(10*time.Second, ipc.StateDegraded)
		if s.Reason != deviceproto.ReasonPinMismatch {
			t.Fatalf("reason = %q", s.Reason)
		}
		time.Sleep(time.Hour)
		if n := len(thief.Requests()); n != 0 {
			t.Fatalf("the thief got %d requests", n)
		}
		w.net.Set(serverAddr, fake.Up) // the remembered address is still good
		w.until(time.Minute, ipc.StateProtected)
	})
}

// endpoints for a server with an address at home and one on the Internet.
func (w *world) twoEndpoints() (lan, public deviceproto.Endpoint) {
	return agenttest.Endpoint("home", "https://192.0.2.10:8443/dns-query", deviceproto.ScopeLAN),
		agenttest.Endpoint("away", serverURL, deviceproto.ScopePublic)
}

// TestRace: the endpoint that answers wins, the loser is reported too, and private names
// follow the scope of the winner.
func TestRace(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		lan, public := w.twoEndpoints()
		w.server.SetEndpoints(lan, public)
		l, err := w.net.Listen(at("192.0.2.10:8443"))
		w.must(err)
		defer w.server.Serve(l)()
		w.start()
		w.enroll()
		if s := w.agent.Status(); s.Endpoint != lan.DNS {
			t.Fatalf("endpoint = %q", s.Endpoint)
		}
		w.expect("nas.lan", "server")
		w.expect("printer", "server")

		// Away from home.
		w.net.Set(netip.MustParseAddr("192.0.2.10"), fake.Drop)
		w.machine.SetNetwork(network("cafe"))
		w.wait(10*time.Second, "the public address", func(s ipc.Status) bool { return s.State == ipc.StateProtected && s.Endpoint == public.DNS })
		w.expect("nas2.lan", "network")
		w.expect("a.example", "server")
		w.eventually(time.Minute, "a report with both endpoints", func() bool {
			r, _ := w.lastStatus()
			return r.Endpoint == "away" && len(r.Endpoints) == 2 &&
				slices.ContainsFunc(r.Endpoints, func(e deviceproto.EndpointStatus) bool {
					return e.ID == "home" && !e.OK && e.Reason == deviceproto.EndpointTimeout
				}) &&
				slices.ContainsFunc(r.Endpoints, func(e deviceproto.EndpointStatus) bool { return e.ID == "away" && e.OK })
		})

		// Nothing is reached twice as slowly on a known network: the winner goes first.
		w.net.Set(netip.MustParseAddr("192.0.2.10"), fake.Up)
		w.home()
		w.wait(10*time.Second, "the address at home", func(s ipc.Status) bool { return s.State == ipc.StateProtected && s.Endpoint == lan.DNS })
	})
}

// TestNoIPv6Here: the name has an IPv6 address too, and this network has no IPv6. That says
// nothing about the server; what the other address said does.
func TestNoIPv6Here(t *testing.T) {
	six := netip.MustParseAddr("2001:db8::10")
	for _, c := range []struct {
		name  string
		four  fake.Mode
		found string
	}{
		{"silent", fake.Drop, "did not answer in time"},
		{"refused", fake.Refuse, "nothing listens there"},
		{"no way at all", fake.NoRoute, "did not answer in time"},
	} {
		t.Run(c.name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.start()
				w.enroll()
				w.must(w.router.Set("dns.home.example. 60 IN AAAA "+six.String(), "dns.home.example. 60 IN A "+serverAddr.String()))
				w.net.Set(six, fake.NoRoute)
				w.net.Set(serverAddr, c.four)
				w.net.Sever(serverAddr)
				w.machine.SetNetwork(network("elsewhere"))
				w.until(30*time.Second, ipc.StateDegraded)
				r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
				w.must(err)
				if !slices.ContainsFunc(r.Findings, func(f platform.Finding) bool {
					return f.Code == platform.FindingEndpoint && strings.Contains(f.Message, c.found)
				}) {
					t.Fatalf("findings = %+v", r.Findings)
				}
			})
		})
	}
}

// TestLANOnly: a server that is only at home. One notification for a network, no more.
func TestLANOnly(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		lan, _ := w.twoEndpoints()
		w.server.SetEndpoints(lan)
		l, err := w.net.Listen(at("192.0.2.10:8443"))
		w.must(err)
		defer w.server.Serve(l)()
		w.start()
		w.enroll()
		w.net.Set(netip.MustParseAddr("192.0.2.10"), fake.Drop)
		w.machine.SetNetwork(network("cafe"))
		s := w.until(10*time.Second, ipc.StateDegraded)
		if s.Reason != deviceproto.ReasonLANOnly || s.Alert == nil {
			t.Fatalf("status = %+v", s)
		}
		r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
		w.must(err)
		if i := slices.IndexFunc(r.Findings, func(f platform.Finding) bool { return f.Code == platform.FindingEndpoint }); i < 0 ||
			!strings.Contains(r.Findings[i].Fix, "no address for other networks") {
			t.Fatalf("findings = %+v", r.Findings)
		}
		alert := s.Alert.ID
		time.Sleep(15 * time.Minute)
		n := w.net.Dials(at("192.0.2.10:8443"))
		time.Sleep(time.Hour)
		if tries := w.net.Dials(at("192.0.2.10:8443")) - n; tries > 20 {
			t.Fatalf("%d tries in an hour on a network where the server never was", tries)
		}
		if s := w.agent.Status(); s.Alert.ID != alert {
			t.Fatal("more than one notification")
		}
	})
}

// TestTypingErrorInEndpoints: new endpoints that do not work cut nobody off; the ones
// before them stay in the race until a new one has worked (5.9.3).
func TestTypingErrorInEndpoints(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.server.SetEndpoints(agenttest.Endpoint("typo", "https://203.0.113.99:8443/dns-query", deviceproto.ScopePublic))
		w.expect("a.example", "server") // its answer carries the new tag
		time.Sleep(time.Minute)
		if w.net.Dials(at("203.0.113.99:8443")) == 0 {
			t.Fatal("the new endpoint was not tried")
		}
		for range 3 {
			w.expect("b.example", "server")
			w.restart()
			w.until(10*time.Second, ipc.StateProtected)
		}
		// The owner corrects it, and the old address goes away.
		l, err := w.net.Listen(at("203.0.113.30:8443"))
		w.must(err)
		defer w.server.Serve(l)()
		w.server.SetEndpoints(agenttest.Endpoint("new", "https://203.0.113.30:8443/dns-query", deviceproto.ScopePublic))
		w.wait(20*time.Minute, "the new endpoint", func(s ipc.Status) bool { return strings.Contains(s.Endpoint, "203.0.113.30") })
		w.net.Set(serverAddr, fake.Drop)
		w.expect("c.example", "server")
		w.restart()
		w.until(10*time.Second, ipc.StateProtected)
	})
}

// TestNewSettingsShowQuickly: a policy change empties the cache and is fetched within
// seconds, because the answers carry the tag (5.6).
func TestNewSettingsShowQuickly(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.enroll()
		w.expect("a.example", "server")
		time.Sleep(10 * time.Second)
		w.must(w.server.SetRecords("a.example. 300 IN A 198.51.100.7"))
		w.expect("a.example", "server") // from the cache
		w.policy(func(p *deviceproto.Policy) { p.MaxPauseSeconds = 120 })
		w.expect("b.example", "server")
		w.expect("a.example", "198.51.100.7")
		w.wait(6*time.Second, "the settings", func(s ipc.Status) bool { return s.PauseMaxMinutes == 2 })
	})
}

// TestLostRotation: the reply is lost. The same request is repeated, and nothing breaks
// when the old credential ends.
func TestLostRotation(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.server.SetIntercept(agenttest.Lose("POST /rotate", 1))
		w.server.Update("", func(d *agenttest.Device) { d.Rotate = true })
		w.eventually(30*time.Minute, "two rotations", func() bool { return w.server.Count("POST /rotate") >= 2 })
		time.Sleep(48 * time.Hour)
		w.until(time.Minute, ipc.StateProtected)
		w.expect("a.example", "server")
		if n := w.server.Count("POST /rotate"); n != 2 {
			t.Fatalf("%d requests", n)
		}
	})
}

// TestClosedGroup: without the server no name is answered, old answers excepted, and
// the steering survives a restart, a crash and a reboot.
func TestClosedGroup(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		w.start()
		w.enroll()
		w.expect("old.example", "server")
		w.net.Set(serverAddr, fake.Drop)
		time.Sleep(10 * time.Minute)
		w.expect("new.example", "SERVFAIL")
		w.expect("old.example", "server") // expired, but better than nothing
		w.expect("printer.lan", "SERVFAIL")
		w.expect("time.windows.com", "network") // or the clock could never be right again
		s := w.until(10*time.Second, ipc.StateBlocked)
		if s.Reason != deviceproto.ReasonServerUnreachable {
			t.Fatalf("status = %+v", s)
		}
		w.quit()
		if got := w.machine.Settings()[fake.SettingDNS]; got == "network" {
			t.Fatal("a stop opened the closed group")
		}
		w.machine.Reboot()
		if got := w.machine.Settings()[fake.SettingDNS]; got == "network" {
			t.Fatal("a reboot opened the closed group")
		}
		w.start()
		w.until(10*time.Second, ipc.StateBlocked)
		w.expect("new.example", "SERVFAIL")
		w.net.Set(serverAddr, fake.Up)
		w.until(40*time.Second, ipc.StateProtected)
	})
}

// TestStartingHolds: queries right after a change of the network wait for the first race
// instead of going out unfiltered.
func TestStartingHolds(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.net.Delay(serverAddr, 100*time.Millisecond)
		w.start()
		w.enroll()
		w.machine.SetNetwork(network("cafe"))
		time.Sleep(100 * time.Millisecond)
		began := time.Now()
		w.expect("a.example", "server")
		if took := time.Since(began); took > 1600*time.Millisecond {
			t.Fatalf("the query waited %v", took)
		}
	})
}

// TestNAT64: a network with IPv6 only. The agent learns the prefix, reaches an IPv4
// address of the server through it and makes IPv6 addresses for programs itself.
func TestNAT64(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		router6 := netip.MustParseAddr("2001:db8::1")
		r, err := w.net.ServeDNS(netip.AddrPortFrom(router6, 53), "ipv4only.arpa. 60 IN AAAA 64:ff9b::c000:aa", "*. 60 IN A "+networkSays)
		w.must(err)
		defer func() { w.must(r.Close()) }()
		through := netip.MustParseAddr("64:ff9b::cb00:710a") // 203.0.113.10
		l, err := w.net.Listen(netip.AddrPortFrom(through, 8443))
		w.must(err)
		defer w.server.Serve(l)()
		w.must(r.Set("dns.home.example. 60 IN A " + serverAddr.String()))
		w.net.Set(serverAddr, fake.Refuse)
		w.machine.SetIPv4(false)
		w.machine.SetNetwork(platform.Network{ID: "six", Links: []platform.Link{{
			Index: 3, Name: "wwan0", Default: true, Resolvers: []netip.AddrPort{netip.AddrPortFrom(router6, 53)},
		}}})
		w.eventually(10*time.Second, "a connection through the prefix", func() bool { return w.net.Dials(netip.AddrPortFrom(through, 8443)) > 0 })
		w.until(10*time.Second, ipc.StateProtected)
		m, err := w.machine.Query(context.Background(), "a.example", dns.TypeAAAA)
		w.must(err)
		if len(m.Answer) != 1 || m.Answer[0].(*dns.AAAA).AAAA.String() != "64:ff9b::c633:6401" {
			t.Fatalf("answer = %v", m.Answer)
		}
		// A name that the server blocks stays blocked.
		m, err = w.machine.Query(context.Background(), "blocked.example", dns.TypeAAAA)
		w.must(err)
		if len(m.Answer) != 0 {
			t.Fatalf("answer = %v", m.Answer)
		}
	})
}

// TestNAT64Later: the resolver of a network with IPv6 only is not ready in the moment in
// which the computer joins. The agent asks for the prefix again, or it could not reach an
// IPv4 address until the next change of the network.
func TestNAT64Later(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		router6 := netip.MustParseAddr("2001:db8::1")
		r, err := w.net.ServeDNS(netip.AddrPortFrom(router6, 53), "ipv4only.arpa. 60 IN AAAA 64:ff9b::c000:aa", "*. 60 IN A "+networkSays)
		w.must(err)
		defer func() { w.must(r.Close()) }()
		l, err := w.net.Listen(at("[64:ff9b::cb00:710a]:8443")) // 203.0.113.10
		w.must(err)
		defer w.server.Serve(l)()
		w.must(r.Set("dns.home.example. 60 IN A " + serverAddr.String()))
		r.Break(true)
		w.net.Set(serverAddr, fake.Refuse)
		w.machine.SetIPv4(false)
		w.machine.SetNetwork(platform.Network{ID: "six", Links: []platform.Link{{
			Index: 3, Name: "wwan0", Default: true, Resolvers: []netip.AddrPort{netip.AddrPortFrom(router6, 53)},
		}}})
		w.until(10*time.Second, ipc.StateDegraded)
		r.Break(false)
		w.until(time.Minute, ipc.StateProtected)
		asked := func() (n int) {
			for _, name := range r.Asked() {
				if name == "ipv4only.arpa." {
					n++
				}
			}
			return n
		}
		n := asked()
		time.Sleep(12 * time.Hour)
		if more := asked() - n; more != 0 {
			t.Fatalf("%d more questions about a network that is known", more)
		}
	})
}

// TestWebPKI: the other trust rule needs the roots of the system, the name and the dates.
func TestWebPKI(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		e := agenttest.Endpoint("proxy", serverURL, deviceproto.ScopePublic)
		e.Trust = deviceproto.TrustWebPKI
		w.server.SetEndpoints(e)
		w.server.SetCertificate(time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), "dns.home.example")
		w.start()
		w.enroll()
		w.expect("a.example", "server")
		time.Sleep(48 * time.Hour)
		w.expect("b.example", "network")
		if s := w.until(15*time.Second, ipc.StateDegraded); s.Reason != deviceproto.ReasonBadCertificate {
			t.Fatalf("reason = %q", s.Reason)
		}
		w.server.SetCertificate(time.Now().Add(24*time.Hour), time.Now().Add(48*time.Hour), "dns.home.example")
		w.wait(time.Minute, "a word about the clock", func(s ipc.Status) bool { return s.Reason == deviceproto.ReasonClockWrong })
	})
}

// TestStatusReports: at most one in 30 seconds, one every statusSeconds while DNS is in
// use, and none from an idle machine.
func TestStatusReports(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.server.SetIntervals(900, 60)
		w.start()
		w.enroll()
		time.Sleep(5 * time.Minute)
		n := w.server.Count("POST /status")
		time.Sleep(3 * time.Hour)
		if more := w.server.Count("POST /status") - n; more != 0 {
			t.Fatalf("an idle machine sent %d reports", more)
		}
		for i := range 600 {
			w.expect(fmt.Sprintf("n%d.example", i), "server")
			time.Sleep(time.Second)
		}
		if more := w.server.Count("POST /status") - n; more < 9 || more > 11 {
			t.Fatalf("%d reports in 10 minutes of use, want one a minute", more)
		}
		r, _ := w.lastStatus()
		b, err := json.Marshal(r)
		w.must(err)
		for _, private := range []string{"example", networkSays, "wlan0", "home"} {
			if bytes.Contains(b, []byte(private)) {
				t.Fatalf("the report holds %q: %s", private, b)
			}
		}
	})
}

// TestServerIsOverloaded: HTTP errors and answers that are no DNS never look like a
// device that was removed, and never crash the agent.
func TestServerIsOverloaded(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"502":  func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
		"401":  func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) },
		"HTML": func(w http.ResponseWriter) { _, _ = w.Write([]byte("<html>")) },
		"redirect": func(w http.ResponseWriter) {
			w.Header().Set("Location", "https://example.com/")
			w.WriteHeader(http.StatusFound)
		},
		"no DNS": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/dns-message")
			_, _ = w.Write([]byte("no"))
		},
		"unknown": func(w http.ResponseWriter) { agenttest.FailStatus(w, 401, "something_new", "x") },
		"too large": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(make([]byte, 300<<10))
		},
	} {
		t.Run(name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.start()
				w.enroll()
				w.server.SetIntercept(func(rw http.ResponseWriter, _ *http.Request, _ http.Handler) { answer(rw) })
				w.expect("a.example", "network")
				w.until(10*time.Second, ipc.StateDegraded)
				time.Sleep(2 * time.Hour)
				if s := w.agent.Status(); s.State != ipc.StateDegraded {
					t.Fatalf("status = %+v", s)
				}
				w.server.SetIntercept(nil)
				w.until(time.Minute, ipc.StateProtected)
			})
		})
	}
}

// TestRemovalAfterEndpointChange: an endpoint that worked is not among the settings any
// more, so its last answer says nothing. The removal is believed although that endpoint
// never said a word about it, and a closed group is not blocked for ever.
func TestRemovalAfterEndpointChange(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		lan, public := w.twoEndpoints()
		w.server.SetEndpoints(public, lan)
		l, err := w.net.Listen(at("192.0.2.10:8443"))
		w.must(err)
		defer w.server.Serve(l)()
		w.start()
		w.enroll()
		w.server.SetEndpoints(public)
		time.Sleep(20 * time.Minute) // the settings are refreshed
		w.expect("a.example", "server")
		w.server.Revoke(w.server.Devices()[0].ID)
		w.inUse(20*time.Minute, "the end of the enrollment", func() bool { return w.agent.Status().State == ipc.StateRevoked })
		w.untouched()
		w.expect("b.example", "network")
	})
}

// TestReportOfNewEndpoint: the owner mistypes the address of an endpoint and keeps its
// name. The old address works and hides it from the user, but the server hears that the
// new one does not (5.9.4).
func TestReportOfNewEndpoint(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		_, public := w.twoEndpoints()
		w.server.SetEndpoints(public)
		w.net.Delay(serverAddr, 20*time.Millisecond)
		w.start()
		w.enroll()
		w.server.SetEndpoints(agenttest.Endpoint("away", "https://203.0.113.99:8443/dns-query", deviceproto.ScopePublic))
		w.inUse(20*time.Minute, "the new settings", func() bool { return w.net.Dials(at("203.0.113.99:8443")) > 0 })
		for range 20 {
			_ = w.who("a.example")
			time.Sleep(time.Minute)
		}
		r, _ := w.lastStatus()
		if r.Protection != deviceproto.ProtectionProtected || len(r.Endpoints) != 1 || r.Endpoints[0].OK || r.Endpoints[0].Reason != deviceproto.EndpointRefused {
			t.Fatalf("reported: %+v", r)
		}
		// The removal is still noticed, over the old address.
		w.server.Revoke(w.server.Devices()[0].ID)
		w.inUse(20*time.Minute, "the end of the enrollment", func() bool { return w.agent.Status().State == ipc.StateRevoked })
	})
}

// TestTypingErrorWhileWaking: the settings with the typing error arrive while a race for
// the old endpoints is under way. Its success is no proof of the new endpoints, so the old
// ones stay (5.9.3).
func TestTypingErrorWhileWaking(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.net.Delay(serverAddr, 50*time.Millisecond)
		w.start()
		w.enroll()
		time.Sleep(10 * time.Second)
		w.server.SetEndpoints(agenttest.Endpoint("typo", "https://203.0.113.99:8443/dns-query", deviceproto.ScopePublic))
		w.machine.Wake()
		time.Sleep(20 * time.Second)
		w.stop() // the server is restarted
		w.serve()
		_ = w.who("a.example")
		time.Sleep(10 * time.Second)
		w.expect("b.example", "server")
		w.until(time.Minute, ipc.StateProtected)
	})
}
