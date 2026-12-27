package engine_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/agenttest"
	"github.com/robertherbaugh/kudurru/ee/agent/ipc"
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/fake"
	"github.com/robertherbaugh/kudurru/ee/agent/store"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// request enrolls without waiting.
func (w *world) request(link string) {
	w.t.Helper()
	_, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link})
	w.must(err)
}

// fails waits until an enrollment has ended without a device.
func (w *world) fails(limit time.Duration, text string) {
	w.t.Helper()
	s := w.wait(limit, "a failed enrollment", func(s ipc.Status) bool { return !s.Enrolling && s.EnrollError != "" })
	if !strings.Contains(s.EnrollError, text) || s.State != ipc.StateUnenrolled {
		w.t.Fatalf("state %q, said %q, want %q", s.State, s.EnrollError, text)
	}
}

// TestEnrollmentSaysWhoIsAtFault: a problem of this computer, or an answer that makes no
// sense, is not blamed on the network. Both are tried again.
func TestEnrollmentSaysWhoIsAtFault(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.start()
		w.machine.SetMachineID("")
		w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
		says := func(text string) {
			w.t.Helper()
			w.wait(2*time.Minute, text, func(s ipc.Status) bool { return s.Enrolling && strings.Contains(s.EnrollError, text) })
		}
		says("This computer does not tell its identity")
		w.server.SetIntercept(func(rw http.ResponseWriter, _ *http.Request, _ http.Handler) {
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte("[]"))
		})
		w.machine.SetMachineID("this-machine")
		says("does not understand the answer of the server")
		w.server.SetIntercept(nil)
		w.until(5*time.Minute, ipc.StateProtected)
	})
}

// TestLongComputerName: a name whose first characters end in a hyphen, as the machines of
// some clouds have it.
func TestLongComputerName(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.machine.SetFacts(platform.Facts{Hostname: "Mac12_dp162_3da6cf6c-ec16-4a7b-86b9-b8a3db4ff6cc-4C3D2A3B9A1C", OSVersion: "15.7", BootID: "boot-1"})
		w.start()
		w.enroll()
		w.until(time.Minute, ipc.StateProtected)
	})
}

// TestLostEnrollReply: the server has enrolled the machine and the reply is lost. The
// token is used up for everybody else, but the agent finds out that it was itself.
func TestLostEnrollReply(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.server.SetIntercept(agenttest.Lose("POST /enroll", 1))
		w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
		w.until(time.Minute, ipc.StateProtected)
		if n := len(w.server.Devices()); n != 1 {
			t.Fatalf("%d devices", n)
		}
		if n := w.server.Count("POST /enroll"); n != 2 {
			t.Fatalf("%d requests, want the same one twice", n)
		}
	})
}

// TestLostEnrollReplyThen401: as before, but the server does not recognize the repeated
// request. GET /config with the new credential has the last word (5.9.2).
func TestLostEnrollReplyThen401(t *testing.T) {
	for _, state := range []string{"active", "pending"} {
		t.Run(state, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.start()
				lose, lost := agenttest.Lose("POST /enroll", 1), false
				w.server.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
					if strings.HasSuffix(r.URL.Path, "/enroll") && lost {
						agenttest.Fail(rw, deviceproto.ErrKeyTokenUsed, "used")
						return
					}
					lost = lost || strings.HasSuffix(r.URL.Path, "/enroll")
					lose(rw, r, next)
				})
				w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{Approval: state == "pending"})))
				if state == "pending" {
					w.until(time.Minute, ipc.StatePending)
					w.server.Update("", func(d *agenttest.Device) { d.State = "active" })
				}
				w.until(2*time.Minute, ipc.StateProtected)
				if n := len(w.server.Devices()); n != 1 {
					t.Fatalf("%d devices", n)
				}
			})
		})
	}
}

// TestEnrollOverReboot: the server is away. The attempt goes on by itself, also after a
// restart, with the same credential.
func TestEnrollOverReboot(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.net.Set(serverAddr, fake.Drop)
		w.start()
		w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
		s := w.wait(time.Minute, "an explanation", func(s ipc.Status) bool { return s.EnrollError != "" })
		if !s.Enrolling || s.State != ipc.StateUnenrolled {
			t.Fatalf("status = %+v", s)
		}
		w.expect("a.example", "network")
		w.untouched()
		w.restart()
		time.Sleep(time.Hour)
		w.net.Set(serverAddr, fake.Up)
		w.until(2*time.Minute, ipc.StateProtected)
	})
}

// TestFinalAnswers: the agent gives up with a sentence of its own and tries nothing more.
func TestFinalAnswers(t *testing.T) {
	for _, c := range []struct {
		name    string
		token   agenttest.TokenOptions
		prepare func(w *world)
		text    string
	}{
		{"expired", agenttest.TokenOptions{Expired: true}, nil, "has expired"},
		{"static node", agenttest.TokenOptions{}, func(w *world) { w.server.SetReadOnly(true) }, "ready credential"},
		{"license", agenttest.TokenOptions{}, func(w *world) {
			w.server.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
				if strings.HasSuffix(r.URL.Path, "/enroll") {
					agenttest.Fail(rw, deviceproto.ErrKeyLicenseRequired, deviceproto.LicenseMessage)
					return
				}
				next.ServeHTTP(rw, r)
			})
		}, "cannot enroll another device"},
	} {
		t.Run(c.name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				if c.prepare != nil {
					c.prepare(w)
				}
				w.start()
				w.request(w.server.Link(w.server.Token(c.token)))
				w.fails(time.Minute, c.text)
				n := w.server.Count("POST /enroll")
				time.Sleep(24 * time.Hour)
				if w.server.Count("POST /enroll") != n {
					t.Fatal("the agent went on")
				}
				w.untouched()
			})
		})
	}
	t.Run("unknown token", func(t *testing.T) {
		inWorld(t, func(_ *testing.T, w *world) {
			w.start()
			w.request(w.server.Link("kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8"))
			w.fails(2*time.Minute, "not valid any more")
		})
	})
}

// TestNewLink: a follower does not know a link that its primary made a moment ago. Its
// answer to GET /hello is not the last word; that of the primary to POST /enroll is.
func TestNewLink(t *testing.T) {
	unknown := func(w *world, request string, until time.Duration) {
		at := time.Now().Add(until)
		w.server.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
			if strings.HasSuffix(r.URL.Path, request) && time.Now().Before(at) {
				agenttest.Fail(rw, deviceproto.ErrKeyTokenInvalid, "unknown")
				return
			}
			next.ServeHTTP(rw, r)
		})
	}
	t.Run("follower", func(t *testing.T) {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			unknown(w, "/hello", 10*time.Second)
			w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
			time.Sleep(5 * time.Second)
			if s := w.agent.Status(); !s.Enrolling || !strings.Contains(s.EnrollError, "does not know this link yet") {
				t.Fatalf("after 5 seconds: %+v", s)
			}
			w.until(20*time.Second, ipc.StateProtected)
			if s := w.agent.Status(); s.Enrolling || s.EnrollError != "" {
				t.Fatalf("at the end: %+v", s)
			}
		})
	})
	t.Run("primary", func(t *testing.T) {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			unknown(w, "/enroll", 10*time.Second)
			w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
			w.fails(5*time.Second, "not valid any more")
			if n := w.server.Count("POST /enroll"); n != 1 {
				t.Fatalf("%d requests", n)
			}
		})
	})
	t.Run("old link", func(t *testing.T) {
		inWorld(t, func(t *testing.T, w *world) {
			w.machine.SetNetwork(platform.Network{})
			w.start()
			unknown(w, "/hello", 24*time.Hour)
			w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
			time.Sleep(2 * time.Minute)
			w.home()
			w.fails(time.Minute, "not valid any more")
			if n := w.server.Count("GET /hello"); n != 1 {
				t.Fatalf("%d requests", n)
			}
		})
	})
}

// TestConflict: another device has the credential ID. A new credential is tried once.
func TestConflict(t *testing.T) {
	for _, twice := range []bool{false, true} {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			var bodies [][]byte
			w.server.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
				if strings.HasSuffix(r.URL.Path, "/enroll") {
					b := new(bytes.Buffer)
					_, _ = b.ReadFrom(r.Body)
					bodies = append(bodies, b.Bytes())
					if len(bodies) == 1 || twice {
						agenttest.Fail(rw, deviceproto.ErrKeyCredentialConflict, "exists")
						return
					}
					r.Body = http.NoBody
					r = r.Clone(r.Context())
					r.Body = readCloser{bytes.NewReader(b.Bytes())}
				}
				next.ServeHTTP(rw, r)
			})
			w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
			if twice {
				w.fails(time.Minute, "twice")
			} else {
				w.until(time.Minute, ipc.StateProtected)
			}
			if len(bodies) != 2 || bytes.Equal(bodies[0], bodies[1]) {
				t.Fatalf("%d requests; the second one must have another credential", len(bodies))
			}
		})
	}
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

// TestBrowserSignIn: the status shows address and code; the approval ends the wait.
func TestBrowserSignIn(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.server.SetBrowser(true)
		w.start()
		w.request(w.server.Link(""))
		s := w.until(time.Minute, ipc.StatePending)
		code := w.server.Devices()[0].Code
		if s.SignInURL != "https://dns.home.example/devices/activate" || s.SignInCode != code || !strings.Contains(s.Message, code) {
			t.Fatalf("status = %+v", s)
		}
		w.expect("a.example", "network")
		w.untouched()
		w.restart() // the wait goes on
		w.until(time.Second, ipc.StatePending)
		n := w.server.Count("GET /config")
		time.Sleep(time.Minute)
		if polls := w.server.Count("GET /config") - n; polls < 11 || polls > 13 {
			t.Fatalf("%d polls in a minute, want one every 5 seconds", polls)
		}
		w.server.Update("", func(d *agenttest.Device) { d.State = "active" })
		if s := w.until(20*time.Second, ipc.StateProtected); s.Alert == nil || s.SignInCode != "" {
			t.Fatalf("status = %+v", s)
		}
	})
}

// TestCodeWasUsed: a person has confirmed the code, and an administrator still has to approve
// the machine. The code is over, so it is not shown any more.
func TestCodeWasUsed(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.server.SetBrowser(true)
		w.start()
		w.request(w.server.Link(""))
		if s := w.until(time.Minute, ipc.StatePending); s.SignInCode == "" {
			t.Fatalf("status = %+v", s)
		}
		w.server.Update("", func(d *agenttest.Device) { d.Code = "" })
		s := w.wait(10*time.Second, "no code", func(s ipc.Status) bool { return s.SignInCode == "" })
		if s.State != ipc.StatePending || s.SignInURL != "" || s.Message != "Waiting for approval by an administrator." {
			t.Fatalf("status = %+v", s)
		}
		w.restart()
		if s := w.until(time.Second, ipc.StatePending); s.SignInCode != "" {
			t.Fatalf("after a restart: %+v", s)
		}
		w.server.Update("", func(d *agenttest.Device) { d.State = "active" })
		w.until(2*time.Minute, ipc.StateProtected)
	})
}

// TestSignInAddress: a person is only ever shown an https address (11.10, rule 8).
func TestSignInAddress(t *testing.T) {
	for _, address := range []string{"http://dns.home.example/devices/activate", "file:///etc/passwd", "javascript:alert(1)", "https://user@dns.home.example/"} {
		inWorld(t, func(t *testing.T, w *world) {
			w.start()
			w.server.SetBrowser(true)
			w.server.SetIntercept(agenttest.Mutate("POST /enroll", func(b []byte) []byte {
				return bytes.Replace(b, []byte("https://dns.home.example/devices/activate"), []byte(address), 1)
			}))
			w.request(w.server.Link(""))
			w.wait(time.Minute, "a refused reply", func(s ipc.Status) bool { return s.EnrollError != "" })
			for range 100 {
				if s := w.agent.Status(); s.SignInURL != "" || s.SignInCode != "" || strings.Contains(s.Message, address) {
					t.Fatalf("%s: %+v", address, s)
				}
				time.Sleep(time.Second)
			}
			if w.server.Count("POST /enroll") == 0 {
				t.Fatal("the server was not asked")
			}
		})
	}
}

// TestDeclined: the administrator removes the request.
func TestDeclined(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{Approval: true})))
		w.until(time.Minute, ipc.StatePending)
		time.Sleep(3 * time.Hour)
		if n := w.server.Count("GET /config"); n < 60 || n > 80 {
			t.Fatalf("%d polls in 3 hours, want one a minute for an hour and then one every 10", n)
		}
		w.server.Revoke(w.server.Devices()[0].ID)
		w.fails(15*time.Minute, "declined")
	})
}

// TestNewDevicePending: a follower does not know the request yet that its primary has just
// taken. That is no refusal.
func TestNewDevicePending(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.server.SetBrowser(true)
		at := time.Now().Add(12 * time.Second)
		w.server.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
			if strings.HasSuffix(r.URL.Path, "/config") && time.Now().Before(at) {
				agenttest.Fail(rw, deviceproto.ErrKeyDeviceUnknown, "unknown")
				return
			}
			next.ServeHTTP(rw, r)
		})
		w.request(w.server.Link(""))
		s := w.until(time.Minute, ipc.StatePending)
		time.Sleep(22 * time.Second)
		if n := w.server.Count("GET /config"); n < 4 || n > 5 {
			t.Fatalf("%d polls in 22 seconds, want one every 5, and perhaps one at once", n)
		}
		if s.SignInCode == "" || !w.agent.Status().Enrolling {
			t.Fatalf("%+v", w.agent.Status())
		}
		w.server.Update("", func(d *agenttest.Device) { d.State = "active" })
		w.until(time.Minute, ipc.StateProtected)
	})
}

// TestManagedLink: the link of the policy enrolls the machine without a person, once. A
// machine that was revoked does not come back by itself; a new link brings it back.
func TestManagedLink(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.manage(store.Managed{EnrollmentLink: w.server.Link(w.server.Token(agenttest.TokenOptions{MaxUses: 100}))})
		w.start()
		w.until(time.Minute, ipc.StateProtected)
		w.server.Revoke(w.server.Devices()[0].ID)
		w.until(30*time.Minute, ipc.StateRevoked)
		time.Sleep(24 * time.Hour)
		w.restart()
		time.Sleep(40 * 24 * time.Hour) // the credential is gone by now
		w.machine.PolicyChanged()
		w.until(2*time.Hour, ipc.StateUnenrolled)
		time.Sleep(time.Hour)
		w.restart()
		time.Sleep(time.Hour)
		if n := w.server.Count("POST /enroll"); n != 1 || len(w.server.Devices()) != 0 {
			t.Fatalf("the machine enrolled itself again: %d requests", n)
		}
		w.manage(store.Managed{EnrollmentLink: w.server.Link(w.server.Token(agenttest.TokenOptions{}))})
		w.machine.PolicyChanged()
		w.until(time.Minute, ipc.StateProtected)

		// It never moves an enrolled machine to another server.
		w.manage(store.Managed{EnrollmentLink: "kudurru-agent://enroll#kdl1_eyJpIjoib3RoZXItc2VydmVyIiwiZSI6W3sibiI6ImEiLCJkIjoiaHR0cHM6Ly9leGFtcGxlLmNvbS9kbnMtcXVlcnkiLCJ1Ijoid2VicGtpIiwicyI6InB1YmxpYyJ9XX0"})
		w.machine.PolicyChanged()
		time.Sleep(time.Hour)
		if s := w.agent.Status(); s.State != ipc.StateProtected || s.Enrolling {
			t.Fatalf("status = %+v", s)
		}
	})
}

// TestRevokedStaysAway: the policy got its link while the machine was enrolled with another
// one. When the server removes the machine, that link does not bring it back; only one that
// comes after the removal does (5.9.2).
func TestRevokedStaysAway(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.manage(store.Managed{EnrollmentLink: w.server.Link(w.server.Token(agenttest.TokenOptions{MaxUses: 100}))})
		w.machine.PolicyChanged()
		time.Sleep(time.Minute)
		w.server.Revoke(w.server.Devices()[0].ID)
		w.inUse(30*time.Minute, "the removal", func() bool { return w.agent.Status().State == ipc.StateRevoked || w.server.Count("POST /enroll") > 1 })
		time.Sleep(24 * time.Hour)
		w.restart()
		w.machine.PolicyChanged()
		time.Sleep(time.Hour)
		if n := w.server.Count("POST /enroll"); n != 1 {
			t.Fatalf("the machine enrolled itself again: %d requests", n)
		}
		w.manage(store.Managed{EnrollmentLink: w.server.Link(w.server.Token(agenttest.TokenOptions{}))})
		w.machine.PolicyChanged()
		w.until(time.Minute, ipc.StateProtected)
	})
}

// TestManagedLinkRefused: a final answer uses the link up as well.
func TestManagedLinkRefused(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.manage(store.Managed{EnrollmentLink: w.server.Link(w.server.Token(agenttest.TokenOptions{Expired: true}))})
		w.start()
		w.fails(time.Minute, "expired")
		for range 3 {
			w.restart()
			w.machine.PolicyChanged()
			time.Sleep(time.Hour)
		}
		if n := w.server.Count("POST /enroll"); n != 1 {
			t.Fatalf("%d requests", n)
		}
	})
}

// TestRepair: enrolling again at the same server. A live credential stays; with a refused
// one the link repairs the device, which keeps its ID.
func TestRepair(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		id := w.server.Devices()[0].ID
		again := w.server.Token(agenttest.TokenOptions{Device: id})
		r, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: w.server.Link(again)})
		w.must(err)
		if r.Code != ipc.CodeAlready {
			t.Fatalf("code = %q", r.Code)
		}
		old := w.server.Requests()[len(w.server.Requests())-1].Authorization
		w.server.Update(id, func(d *agenttest.Device) { d.State = "disabled" })
		w.expect("a.example", "network")
		if s := w.until(10*time.Second, ipc.StateDegraded); s.Reason != deviceproto.ReasonDeviceDisabled {
			t.Fatalf("status = %+v", s)
		}
		w.request(w.server.Link(again))
		w.eventually(time.Minute, "a repaired device", func() bool { return w.server.Count("POST /enroll") == 2 })
		w.server.Update(id, func(d *agenttest.Device) { d.State = "active" })
		w.until(time.Minute, ipc.StateProtected)
		if d := w.server.Devices(); len(d) != 1 || d[0].ID != id {
			t.Fatalf("devices = %+v", d)
		}
		if now := w.server.Requests()[len(w.server.Requests())-1].Authorization; now == old {
			t.Fatal("the credential is still the old one")
		}
	})
}

// credential is the credential of the machine, from its files.
func (w *world) credential() string {
	w.t.Helper()
	st := store.New(w.dir)
	st.SetSealer(w.os)
	id, err := st.Identity()
	w.must(err)
	return id.Credential
}

// copycat is a server with the instance of the owner's server and a key of its own. The
// instance is no secret: every link and GET /hello have it.
func (w *world) copycat(address string) *agenttest.Server {
	w.t.Helper()
	other := agenttest.New("https://" + address + "/dns-query")
	other.SetInstance(w.server.Bundle().Instance)
	other.SetNode("copycat")
	l, err := w.net.Listen(at(address))
	w.must(err)
	w.t.Cleanup(other.Serve(l))
	return other
}

// TestSameInstanceOtherKey: a link with the instance of the owner's server and another key
// leads to another server. It gets no credential, and needs --replace, and the removal code
// where the group asks for one.
func TestSameInstanceOtherKey(t *testing.T) {
	for _, protected := range []bool{false, true} {
		inWorld(t, func(t *testing.T, w *world) {
			w.policy(func(p *deviceproto.Policy) { p.Protected = protected })
			w.start()
			w.enroll()
			own := w.credential()
			other := w.copycat("203.0.113.20:8443")
			other.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
				if strings.Contains(r.Header.Get("Authorization"), own) {
					t.Error("the other server got the credential of this machine")
				}
				next.ServeHTTP(rw, r)
			})
			link := other.Link(other.Token(agenttest.TokenOptions{}))
			_, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link})
			if codeOf(err) != ipc.CodeOtherServer || !strings.Contains(err.Error(), "key") {
				t.Fatalf("err = %v", err)
			}
			time.Sleep(time.Hour)
			if n := len(other.Requests()); n != 0 {
				t.Fatalf("the other server got %d requests", n)
			}
			w.expect("a.example", "server")
			code := ""
			if protected {
				if _, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link, Replace: true}); codeOf(err) != ipc.CodeCodeNeeded {
					t.Fatalf("err = %v", err)
				}
				code = w.server.RemovalCode(w.server.Devices()[0].ID)
			}
			_, err = w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link, Replace: true, Code: code})
			w.must(err)
			w.wait(2*time.Minute, "the other server", func(s ipc.Status) bool { return s.Message == "Protected by copycat." })
			w.eventually(10*time.Second, "the goodbye", func() bool { return w.server.Count("DELETE /device") == 1 })
			if left := len(w.server.Devices()) == 0; left == protected { // a protected device stays in the list
				t.Fatalf("devices = %+v", w.server.Devices())
			}
		})
	}
}

// TestLinkWithOneOwnKey: a link can name a key of the owner's server beside one that nobody
// knows, and an address beside those of the settings. Without --replace only what the
// machine trusts already is used, also when the own server cannot be reached or refuses.
func TestLinkWithOneOwnKey(t *testing.T) {
	mixed := func(w *world, other *agenttest.Server) string {
		b, o := w.server.Bundle(), other.Bundle()
		o.Endpoints[0].ID = "other"
		b.Pins, b.Endpoints = append(b.Pins, o.Pins...), append(o.Endpoints, b.Endpoints...)
		b.Token = other.Token(agenttest.TokenOptions{})
		link, err := b.Encode()
		w.must(err)
		return link
	}
	for _, c := range []struct {
		name string
		do   func(w *world)
	}{
		{"works", func(*world) {}},
		{"away", func(w *world) { w.net.Set(serverAddr, fake.Drop) }},
		{"refuses", func(w *world) {
			w.server.Update("", func(d *agenttest.Device) { d.State = "disabled" })
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			inWorld(t, func(t *testing.T, w *world) {
				w.start()
				w.enroll()
				other := w.copycat("203.0.113.20:8443")
				c.do(w)
				if _, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: mixed(w, other)}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(10 * time.Minute)
				if n := len(other.Requests()); n != 0 {
					t.Fatalf("the other server got %d requests", n)
				}
			})
		})
	}
}

// TestRepairAfterNewKey: the key of the owner's server was replaced at once. A link with the
// new key repairs the machine, and --replace says that this is meant.
func TestRepairAfterNewKey(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		id, old := w.server.Devices()[0].ID, w.credential()
		w.server.RotateKey(false)
		w.stop()
		w.serve()
		link := w.server.Link(w.server.Token(agenttest.TokenOptions{Device: id}))
		if _, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link}); codeOf(err) != ipc.CodeOtherServer {
			t.Fatalf("err = %v", err)
		}
		_, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link, Replace: true})
		w.must(err)
		w.eventually(2*time.Minute, "a repaired device", func() bool { return w.credential() != old })
		w.until(time.Minute, ipc.StateProtected)
		w.expect("b.example", "server")
		if d := w.server.Devices(); len(d) != 1 || d[0].ID != id {
			t.Fatalf("devices = %+v", d)
		}
	})
}

// TestReplaceServer: another server needs --replace. The old one stays in use until the
// new one has enrolled the machine, never sees the new credential and is told goodbye.
func TestReplaceServer(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		other := agenttest.New("https://203.0.113.20:8443/dns-query")
		other.SetInstance("another-server-0001")
		other.SetNode("dns9")
		l, err := w.net.Listen(at("203.0.113.20:8443"))
		w.must(err)
		defer other.Serve(l)()
		link := other.Link(other.Token(agenttest.TokenOptions{Approval: true}))

		if _, err := w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link}); codeOf(err) != ipc.CodeOtherServer {
			t.Fatalf("err = %v", err)
		}
		_, err = w.admin(ipc.Request{Op: ipc.OpEnroll, Bundle: link, Replace: true})
		w.must(err)
		w.eventually(time.Minute, "a device that waits", func() bool { return len(other.Devices()) == 1 })
		time.Sleep(10 * time.Minute)
		if s := w.until(time.Second, ipc.StateProtected); s.Message != "Protected by dns1." || !s.Enrolling {
			t.Fatalf("status = %+v", s)
		}
		w.expect("a.example", "server")
		other.Update("", func(d *agenttest.Device) { d.State = "active" })
		w.wait(2*time.Minute, "the new server", func(s ipc.Status) bool { return s.State == ipc.StateProtected && s.Message == "Protected by dns9." })
		w.expect("b.example", "server")
		if !other.Saw("b.example") || len(w.server.Devices()) != 0 || w.server.Count("DELETE /device") != 1 {
			t.Fatal("the machine did not leave the old server")
		}
		secrets := map[string]bool{}
		for _, r := range other.Requests() {
			if strings.Contains(r.Authorization, "kdd_") {
				secrets[r.Authorization] = true
			}
		}
		for _, r := range w.server.Requests() {
			if secrets[r.Authorization] {
				t.Fatal("the old server saw the credential of the new one")
			}
		}
	})
}

// TestReadyCredential: the link of a static node holds the credential, and nothing is
// enrolled.
func TestReadyCredential(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.server.SetReadOnly(true)
		w.start()
		w.request(w.server.CredentialLink("lab"))
		w.until(time.Minute, ipc.StateProtected)
		if n := w.server.Count("POST /enroll"); n != 0 {
			t.Fatalf("%d enrollments", n)
		}
	})
}

// TestTwoWaysToOneName: both endpoints have the same URL, with the address at home and the
// public one. The first address does not answer here, so the second one is tried.
func TestTwoWaysToOneName(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		lan := agenttest.Endpoint("home", serverURL, deviceproto.ScopeLAN)
		lan.Addresses = []string{"192.0.2.10"}
		public := agenttest.Endpoint("away", serverURL, deviceproto.ScopePublic)
		public.Addresses = []string{serverAddr.String()}
		w.server.SetEndpoints(lan, public)
		w.must(w.router.Set("dns.home.example. 60 IN A 192.0.2.10"))
		w.server.SetReadOnly(true)
		w.start()
		w.request(w.server.CredentialLink("lab"))
		w.until(time.Minute, ipc.StateProtected)
	})
}

// TestProxyAnswersToo: a proxy in front of one endpoint knows nothing, and the server
// behind the other one gives the last word. The enrollment ends with that word.
func TestProxyAnswersToo(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		lan, public := w.twoEndpoints()
		w.server.SetEndpoints(lan, public)
		l, err := w.net.Listen(at("192.0.2.10:8443"))
		w.must(err)
		defer w.server.Serve(l)()
		w.server.SetIntercept(func(rw http.ResponseWriter, r *http.Request, next http.Handler) {
			if strings.HasPrefix(r.Host, "192.0.2.10") {
				http.NotFound(rw, r)
				return
			}
			next.ServeHTTP(rw, r)
		})
		w.start()
		w.request(w.server.Link("kde_t4m6zqp2hd7n_QEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFlaW1xdXl8"))
		w.fails(3*time.Minute, "not valid any more")
	})
}

// TestBadLinkCostsNothing: the server enrolls the machine but its DNS does not work. The
// system is not steered, so nobody loses DNS.
func TestBadLinkCostsNothing(t *testing.T) {
	inWorld(t, func(_ *testing.T, w *world) {
		w.server.SetMode(agenttest.Off)
		w.policy(func(p *deviceproto.Policy) { p.FailMode = deviceproto.FailClosed })
		w.start()
		w.request(w.server.Link(w.server.Token(agenttest.TokenOptions{})))
		w.wait(time.Minute, "the reason", func(s ipc.Status) bool { return s.Reason == deviceproto.ReasonCredentialIgnored })
		w.untouched()
		w.expect("a.example", "network")
		w.server.SetMode(agenttest.Only)
		w.until(time.Minute, ipc.StateProtected)
		w.expect("b.example", "server")
	})
}

// TestCopiedDisk: the copy does not use the credential, and only the copy uses the
// managed link once more.
func TestCopiedDisk(t *testing.T) {
	inWorld(t, func(t *testing.T, w *world) {
		w.start()
		w.enroll()
		w.quit()
		n := len(w.server.Requests())
		w.machine.SetMachineID("another-machine")
		w.start()
		w.until(time.Second, ipc.StateUnenrolled)
		time.Sleep(time.Hour)
		if got := len(w.server.Requests()); got != n {
			t.Fatalf("the copy sent %d requests", got-n)
		}
		w.untouched()
		r, err := w.user(ipc.Request{Op: ipc.OpDoctor})
		w.must(err)
		if !hasFinding(r.Findings, "cloned_disk") {
			t.Fatalf("findings = %+v", r.Findings)
		}
	})
	inWorld(t, func(t *testing.T, w *world) {
		w.manage(store.Managed{EnrollmentLink: w.server.Link(w.server.Token(agenttest.TokenOptions{MaxUses: 9}))})
		w.start()
		w.until(time.Minute, ipc.StateProtected)
		w.quit()
		w.machine.SetMachineID("another-machine")
		w.start()
		w.until(time.Minute, ipc.StateProtected)
		if n := len(w.server.Devices()); n != 2 {
			t.Fatalf("%d devices, want one for each machine", n)
		}
	})
}
